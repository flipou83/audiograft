//go:build cgo

package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"syscall"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/mux"
)

// The lines a dub does not translate: a Russian speaks Russian in the French version too. The discs have a small subtitle
// track with those lines only, "forced": players show it by themselves with the sound of the same language.

// PlanSigns are such subtitles, lent by a version that already lends its sound.
type PlanSigns struct {
	Path    string  `json:"path"`
	IDs     []int   `json:"ids"`
	Langs   string  `json:"langs"`
	DelayMS float64 `json:"delay_ms"`
	Scale   *[2]int `json:"scale,omitempty"`
}

func (c *Ctx) signsOn() bool { return config.At(c.Config(), "signs.on") != false }

// lendSigns finds, in the versions that lend their sound (so they are proved to be in time), the lines the new file does not have.
func (c *Ctx) lendSigns(key, basePath, curPath string, mine *PlanSubs, donors []PlanDonor) (out []PlanSigns) {
	if !c.signsOn() {
		return nil
	}
	want, there := subtitleLanguages(c.Config()), map[string]bool{}
	base, err := mux.Subtitles(basePath)
	if err != nil {
		return nil
	}
	if mine != nil {
		cur, _ := mux.Subtitles(curPath)
		for _, s := range cur {
			if slices.Contains(mine.IDs, s.ID) {
				base = append(base, s)
			}
		}
	}
	for _, s := range base {
		if s.Forced {
			there[s.Lang] = true
		}
	}
	for _, d := range donors {
		if d.ID == "existing" || !d.Sync.OK {
			continue
		}
		l, err := mux.Subtitles(d.Path)
		if err != nil {
			continue
		}
		p := PlanSigns{Path: d.Path, DelayMS: d.Sync.DelayMS, Scale: d.Sync.Scale}
		var names []string
		for _, s := range l {
			if s.Forced && want[s.Lang] && !there[s.Lang] {
				there[s.Lang] = true
				p.IDs, names = append(p.IDs, s.ID), append(names, s.Lang)
			}
		}
		if len(p.IDs) > 0 {
			p.Langs = strings.Join(names, ", ")
			c.Logf(key, "Subtitles of the lines in another language taken from '%s': %s", short(donorName(d.Path), 60), p.Langs)
			out = append(out, p)
		}
	}
	return out
}

func donorName(path string) string { return path[strings.LastIndex(path, "/")+1:] }

// unsaid are the numbers of the subtitles of a file, among these (nil = all), that should be marked and are not.
func unsaid(path string, among []int) (out []int) {
	l, _ := mux.Subtitles(path)
	for _, s := range l {
		if s.Unsaid && (among == nil || slices.Contains(among, s.ID)) {
			out = append(out, s.ID)
		}
	}
	return out
}

// signs adds them to the new file, and marks those that are already there.
func (a *assembly) signs(spec *mux.Spec) {
	if !a.c.signsOn() {
		return
	}
	var kept []int
	if spec.Clean != nil && len(spec.Clean.KeepSubs) > 0 {
		kept = spec.Clean.KeepSubs
	}
	if spec.Clean == nil || spec.Clean.DropSubs == 0 || kept != nil {
		spec.Forced = unsaid(a.basePath, kept)
	}
	for i, d := range spec.Subs {
		spec.Subs[i].Forced = unsaid(d.Path, d.IDs)
	}
	for _, p := range a.plan.Signs {
		if exists(p.Path) {
			spec.Subs = append(spec.Subs, mux.SubDonor{Path: p.Path, IDs: p.IDs, DelayMs: p.DelayMS, Scale: p.Scale, Forced: p.IDs})
		}
	}
}

// signsArgs: when only the sound of a version is kept, these few lines go with it.
func (c *Ctx) signsArgs(path string) []string {
	none := []string{"--no-subtitles"}
	if !c.signsOn() {
		return none
	}
	l, err := mux.Subtitles(path)
	if err != nil {
		return none
	}
	want := subtitleLanguages(c.Config())
	var ids, marks []string
	for _, s := range l {
		if s.Forced && want[s.Lang] {
			ids = append(ids, fmt.Sprint(s.ID))
			marks = append(marks, "--forced-display-flag", fmt.Sprintf("%d:1", s.ID))
		}
	}
	if len(ids) == 0 {
		return none
	}
	return append([]string{"--subtitle-tracks", strings.Join(ids, ",")}, marks...)
}

type signsNote struct {
	File string  `json:"file"`
	At   float64 `json:"at"`
	Has  string  `json:"has"` // the languages of the lines it holds
}

// signsOne marks these subtitles in a film that is already there and does not say what they are: one bit changes in the file.
func (w *Worker) signsOne(it Item, noted string) bool {
	c := w.c
	id := careID(it.Size, it.MTime)
	var n signsNote
	if _ = json.Unmarshal([]byte(noted), &n); n.File == id {
		return false
	}
	path := c.Local(it.Path)
	fi, err := os.Stat(path)
	if err != nil || careID(fi.Size(), float64(fi.ModTime().Unix())) != id {
		return false
	}
	l, err := mux.Subtitles(path)
	if err != nil {
		return false
	}
	want := subtitleLanguages(c.Config())
	var has []string
	var numbers []int
	for _, s := range l {
		if s.Forced && !slices.Contains(has, s.Lang) {
			has = append(has, s.Lang)
		}
		if s.Unsaid && want[s.Lang] && s.Number > 0 {
			numbers = append(numbers, s.Number)
		}
	}
	note := func(file string) {
		c.DB.KVSet("signs:"+it.Key, signsNote{File: file, At: Now(), Has: strings.Join(has, ", ")})
	}
	if len(numbers) == 0 {
		note(id)
		return false
	}
	return w.editHeader(it, path, "signs", func() error { return media.MarkForced(path, numbers) }, func(file string, err error) {
		note(file)
		if errors.Is(err, errShared) {
			return
		}
		if err != nil {
			c.Warn(it.Key, "The subtitles could not be marked: %v", err)
			return
		}
		c.DB.AddHistory(it.Key, "signs", strings.Join(has, ", "))
		c.Logf(it.Key, "The subtitles of the lines in another language are now shown by themselves: %s", strings.Join(has, ", "))
	})
}

// errShared: a torrent still shares this very file, writing in it would break the torrent.
var errShared = errors.New("shared by a torrent")

// editHeader changes one line of a film that is in place, without writing it again, and makes sure that nothing else moved.
// done is told the new identity of the file. false = nothing was touched.
func (w *Worker) editHeader(it Item, path, what string, edit func() error, done func(file string, err error)) bool {
	c := w.c
	fi, err := os.Stat(path)
	if err != nil {
		return false
	}
	id := careID(fi.Size(), float64(fi.ModTime().Unix()))
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 {
		done(id, errShared)
		return false
	}
	was, err := media.Probe(path, media.Options{})
	if err != nil {
		return false
	}
	if on, err := c.watched(it, path, true); on || err != nil {
		return false
	}
	if _, taken := c.films.LoadOrStore(path, it.Key); taken {
		return false
	}
	defer c.films.Delete(path)
	if cur := c.DB.GetItem(it.Key); cur == nil || busyStatus(cur.Status) || cur.Size != it.Size {
		return false
	}
	w.setCare(&CareNow{Key: it.Key, Title: it.Title, What: what})
	known := c.DB.CareGet(id)
	err = edit()
	now, e := media.Probe(path, media.Options{})
	fi, e2 := os.Stat(path)
	if e != nil || e2 != nil {
		c.Warn(it.Key, "The file could not be read again after its subtitles were marked: it is checked in full")
		return true
	}
	if err == nil && (now.NChapters != was.NChapters || now.NSub != was.NSub || now.NAttach != was.NAttach || len(now.Audio) != len(was.Audio) || math.Abs(now.Duration-was.Duration) > 1) {
		err = fmt.Errorf("something else changed (%d chapters, %d sound tracks, %d subtitles)", now.NChapters, len(now.Audio), now.NSub)
		known.State = "" // read again from start to end
	}
	c.DB.UpdateItem(it.Key, F{"size": fi.Size(), "mtime": float64(fi.ModTime().UnixNano()) / 1e9})
	known.ID, known.Key, known.Title = careID(fi.Size(), float64(fi.ModTime().Unix())), it.Key, it.Title
	c.DB.CareSet(known)
	c.fileMarked(it.Key, id, known.ID, it.Size, fi.Size())
	done(known.ID, err)
	return true
}

// fileMarked: only a table of the file was written; what was measured in it stays true.
func (c *Ctx) fileMarked(key, old, nw string, was, is int64) {
	_ = c.DB.x("UPDATE changes SET size_after=? WHERE item_key=? AND size_after=?", is, key, was) // it is still the one built here
	for _, p := range []string{"dubs:", "signs:", "chapters:"} {
		var n map[string]any
		if c.DB.KVGet(p+key, &n) && n["file"] == old {
			n["file"] = nw
			c.DB.KVSet(p+key, n)
		}
	}
}
