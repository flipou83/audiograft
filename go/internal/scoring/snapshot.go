// Package scoring keeps a local copy of the Radarr/Sonarr scoring system (custom formats + quality profiles) and
// works out, from a release name, the score Radarr/Sonarr would give it. The file format is the same as the Python
// version's scoring.json, so switching from one to the other keeps the copy.
package scoring

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/flipou83/audiograft/internal/arr"
)

// A copy is trusted when it matched Radarr/Sonarr on 95 % of at least 10 releases.
const (
	AgreeMin = 0.95
	CheckMin = 10
)

// Spec is one rule of a custom format.
type Spec struct {
	Name     string         `json:"name"`
	Impl     string         `json:"impl"`
	Negate   bool           `json:"negate"`
	Required bool           `json:"required"`
	Fields   map[string]any `json:"fields"`
}

// Format is a custom format with its rules.
type Format struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	Specs []Spec `json:"specs"`
}

// Profile is a quality profile: score per custom-format id (as text, like the Python file).
type Profile struct {
	ID     int            `json:"id"`
	Name   string         `json:"name"`
	Min    int            `json:"min"`
	Cutoff int            `json:"cutoff"`
	Scores map[string]int `json:"scores"`
}

// Example is one release where the local score differed from Radarr/Sonarr's.
type Example struct {
	Title string `json:"title"`
	Local int    `json:"local"`
	Arr   int    `json:"arr"`
}

// Accuracy is the result of comparing the copy with the scores Radarr/Sonarr gave to real releases.
type Accuracy struct {
	Checked  int       `json:"checked"`
	Agree    int       `json:"agree"`
	At       float64   `json:"at"`
	Examples []Example `json:"examples"`
}

// Snapshot is the copy of one application.
type Snapshot struct {
	Fetched   float64           `json:"fetched"`
	Formats   []Format          `json:"formats"`
	Profiles  []Profile         `json:"profiles"`
	Languages map[string]string `json:"languages"`
	Hash      string            `json:"hash"`
	Accuracy  *Accuracy         `json:"accuracy"`
}

// Change is one line of the change log.
type Change struct {
	TS   float64 `json:"ts"`
	App  string  `json:"app"`
	Text string  `json:"text"`
}

// Data is the whole file.
type Data struct {
	Radarr  *Snapshot `json:"radarr,omitempty"`
	Sonarr  *Snapshot `json:"sonarr,omitempty"`
	Changes []Change  `json:"changes,omitempty"`
}

// Snap returns the snapshot of an app ("radarr"/"sonarr"), or nil.
func (d *Data) Snap(app string) *Snapshot {
	if app == "radarr" {
		return d.Radarr
	}
	return d.Sonarr
}

func (d *Data) set(app string, s *Snapshot) {
	if app == "radarr" {
		d.Radarr = s
	} else {
		d.Sonarr = s
	}
}

// Store is the file holding the copy. Safe for concurrent use.
type Store struct {
	Path string
	mu   sync.Mutex

	// The last file read, with its date and size. Scoring asks for the copy thousands of times while choosing a
	// version: the file is only read and decoded again when it changed.
	cached *Data
	mtime  time.Time
	size   int64
}

// Load gives the copy (an empty Data when missing or unreadable). The result is shared: read it, never change it
// (changes go through Update).
func (s *Store) Load() *Data {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := os.Stat(s.Path)
	if err != nil {
		s.cached = nil
		return &Data{}
	}
	if s.cached == nil || !st.ModTime().Equal(s.mtime) || st.Size() != s.size {
		s.cached, s.mtime, s.size = s.load(), st.ModTime(), st.Size()
	}
	return s.cached
}

func (s *Store) load() *Data {
	d := &Data{}
	if b, err := os.ReadFile(s.Path); err == nil {
		_ = json.Unmarshal(b, d)
	}
	return d
}

func (s *Store) save(d *Data) error {
	b, err := json.Marshal(d)
	if err != nil {
		return err
	}
	tmp := s.Path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	s.cached = nil // read again at the next Load
	return os.Rename(tmp, s.Path)
}

// Update lets fn change the data under the lock and saves the result.
func (s *Store) Update(fn func(d *Data)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.load()
	fn(d)
	return s.save(d)
}

func fingerprint(sn *Snapshot) string {
	b, _ := json.Marshal(struct {
		F []Format  `json:"f"`
		P []Profile `json:"p"`
	}{sn.Formats, sn.Profiles}) // encoding/json sorts map keys: stable
	h := sha1.Sum(b)
	return hex.EncodeToString(h[:])[:12]
}

// Build turns what Radarr/Sonarr answered into a snapshot.
func Build(cfs []arr.CustomFormat, profs []arr.QualityProfile, langs map[string]string) *Snapshot {
	sn := &Snapshot{Fetched: float64(time.Now().UnixNano()) / 1e9, Languages: langs, Formats: []Format{}, Profiles: []Profile{}}
	for _, c := range cfs {
		f := Format{ID: c.ID, Name: c.Name, Specs: []Spec{}}
		for _, s := range c.Specifications {
			fields := map[string]any{}
			for _, x := range s.Fields {
				fields[x.Name] = x.Value
			}
			f.Specs = append(f.Specs, Spec{Name: s.Name, Impl: s.Implementation, Negate: s.Negate, Required: s.Required, Fields: fields})
		}
		sn.Formats = append(sn.Formats, f)
	}
	for _, p := range profs {
		pr := Profile{ID: p.ID, Name: p.Name, Min: p.MinFormatScore, Cutoff: p.CutoffFormatScore, Scores: map[string]int{}}
		for _, it := range p.FormatItems {
			pr.Scores[strconv.Itoa(it.Format)] = it.Score
		}
		sn.Profiles = append(sn.Profiles, pr)
	}
	sn.Hash = fingerprint(sn)
	return sn
}

func name(app string) string {
	if app == "" {
		return app
	}
	return string(app[0]-32) + app[1:]
}

// Diff says what changed between two snapshots of one app, in plain sentences.
func Diff(old, nw *Snapshot, app string) []string {
	N := name(app)
	if old == nil {
		return []string{fmt.Sprintf("%s: first import (%d custom formats, %d profiles)", N, len(nw.Formats), len(nw.Profiles))}
	}
	var out []string
	of, nf := map[int]Format{}, map[int]Format{}
	for _, f := range old.Formats {
		of[f.ID] = f
	}
	for _, f := range nw.Formats {
		nf[f.ID] = f
	}
	for _, f := range nw.Formats {
		o, ok := of[f.ID]
		switch {
		case !ok:
			out = append(out, fmt.Sprintf("%s: new custom format '%s'", N, f.Name))
		case o.Name != f.Name:
			out = append(out, fmt.Sprintf("%s: custom format '%s' renamed '%s'", N, o.Name, f.Name))
		case !sameJSON(o.Specs, f.Specs):
			out = append(out, fmt.Sprintf("%s: the rules of custom format '%s' changed", N, f.Name))
		}
	}
	for _, f := range old.Formats {
		if _, ok := nf[f.ID]; !ok {
			out = append(out, fmt.Sprintf("%s: custom format '%s' deleted", N, f.Name))
		}
	}
	op, np := map[int]Profile{}, map[int]Profile{}
	for _, p := range old.Profiles {
		op[p.ID] = p
	}
	for _, p := range nw.Profiles {
		np[p.ID] = p
	}
	for _, p := range nw.Profiles {
		o, ok := op[p.ID]
		if !ok {
			out = append(out, fmt.Sprintf("%s: new profile '%s'", N, p.Name))
			continue
		}
		ids := make([]string, 0, len(p.Scores))
		for k := range p.Scores {
			ids = append(ids, k)
		}
		sort.Strings(ids)
		for _, k := range ids {
			if was := o.Scores[k]; p.Scores[k] != was {
				nm := k
				if id, err := strconv.Atoi(k); err == nil {
					if f, ok := nf[id]; ok {
						nm = f.Name
					}
				}
				out = append(out, fmt.Sprintf("%s: profile '%s': '%s' %d -> %d", N, p.Name, nm, was, p.Scores[k]))
			}
		}
		if p.Min != o.Min || p.Cutoff != o.Cutoff {
			out = append(out, fmt.Sprintf("%s: profile '%s': minimum/cutoff score %d/%d -> %d/%d", N, p.Name, o.Min, o.Cutoff, p.Min, p.Cutoff))
		}
	}
	for _, p := range old.Profiles {
		if _, ok := np[p.ID]; !ok {
			out = append(out, fmt.Sprintf("%s: profile '%s' deleted", N, p.Name))
		}
	}
	return out
}

func sameJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// Import reads the custom formats and profiles of one Radarr/Sonarr, keeps them, and returns what changed.
func (s *Store) Import(app string, c *arr.Client) ([]string, error) {
	cfs, err := c.CustomFormats()
	if err != nil {
		return nil, err
	}
	profs, err := c.QualityProfiles()
	if err != nil {
		return nil, err
	}
	langs, err := c.Languages()
	if err != nil {
		langs = map[string]string{} // older versions: language rules are then "unknown"
	}
	sn := Build(cfs, profs, langs)
	var changes []string
	err = s.Update(func(d *Data) {
		old := d.Snap(app)
		if old == nil || old.Hash != sn.Hash {
			if old != nil && sameJSON(old.Formats, sn.Formats) && sameJSON(old.Profiles, sn.Profiles) {
				// only the hash differs (the file was written by the other implementation): nothing really changed
			} else {
				changes = Diff(old, sn, app)
			}
		}
		if old != nil {
			sn.Accuracy = old.Accuracy
		}
		d.set(app, sn)
		if len(changes) > 0 {
			now := float64(time.Now().UnixNano()) / 1e9
			added := make([]Change, 0, len(changes))
			for _, c := range changes {
				added = append(added, Change{TS: now, App: app, Text: c})
			}
			d.Changes = append(added, d.Changes...)
			if len(d.Changes) > 200 {
				d.Changes = d.Changes[:200]
			}
		}
	})
	return changes, err
}

// FormatScoresOf is {custom format name: score} of one profile from the copy (nil when there is none).
func (s *Store) FormatScoresOf(app string, profileID int) map[string]int {
	return FormatScores(s.Load().Snap(app), profileID)
}

// FormatScores is {custom format name: score} of one profile of a snapshot; zero scores are left out.
func FormatScores(sn *Snapshot, profileID int) map[string]int {
	if sn == nil {
		return nil
	}
	names := map[string]string{}
	for _, f := range sn.Formats {
		names[strconv.Itoa(f.ID)] = f.Name
	}
	for _, p := range sn.Profiles {
		if p.ID != profileID {
			continue
		}
		out := map[string]int{}
		for k, v := range p.Scores {
			if v != 0 {
				if n, ok := names[k]; ok {
					out[n] = v
				}
			}
		}
		return out
	}
	return nil
}

// Trusted is true when the copy matched Radarr/Sonarr on at least 95 % of the releases it was checked on.
func Trusted(sn *Snapshot) bool {
	if sn == nil || sn.Accuracy == nil {
		return false
	}
	a := sn.Accuracy
	return a.Checked >= CheckMin && float64(a.Agree)/float64(max(1, a.Checked)) >= AgreeMin
}

func sortStrings(s []string) { sort.Strings(s) }

func itoa(n int) string { return strconv.Itoa(n) }

func sortPenalties(p []Penalty) {
	sort.Slice(p, func(i, j int) bool {
		if p[i].Score != p[j].Score {
			return p[i].Score < p[j].Score
		}
		return p[i].Name < p[j].Name
	})
}
