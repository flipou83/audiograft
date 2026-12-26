//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/penalties"
	"github.com/flipou83/audiograft/internal/planner"
	"github.com/flipou83/audiograft/internal/releases"
)

// The map of the library: which version could improve which file, worked out ahead for every file. Asking the sites for
// thousands of titles would get their accounts closed: only the indexers that run at home are asked (Spottarr,
// bitmagnet...), which cost nothing and have no limit. The names are judged by the planner, nothing is downloaded and
// nothing is decided: when its turn comes, a file is searched again with all the indexers.
//
// The map serves twice: it tells the person what can be hoped for, and the files that can surely be improved go first.

const (
	atlasPrefix = "atlas|"
	atlasAge    = 30 * 86400 // looked at again after that
	atlasPause  = 1500 * time.Millisecond
)

// AtlasRow is what is known of one file.
type AtlasRow struct {
	At    float64 `json:"at"`
	Seen  int     `json:"seen"`  // versions of this film at home
	Gain  float64 `json:"gain"`  // what the best combination would add to its score
	Text  string  `json:"text"`  // in words
	From  string  `json:"from"`  // the version, and where it is
	Other bool    `json:"other"` // only with what is not downloaded here (torrents when only Usenet is wanted, or the reverse)
}

func (c *Ctx) atlasGet(key string) (r AtlasRow, ok bool) {
	ok = c.DB.KVGet(atlasPrefix+key, &r)
	return r, ok
}

// homeIndexers are those that run at home.
func (c *Ctx) homeIndexers() (*clients.Indexers, []clients.Indexer, error) {
	x := c.indexers()
	l, err := x.List()
	if err != nil {
		return nil, nil, err
	}
	return x, slices.DeleteFunc(l, func(i clients.Indexer) bool { return !i.Local }), nil
}

// atHomeFor asks them for one film or episode, and keeps what Radarr/Sonarr recognises.
func (c *Ctx) atHomeFor(x *clients.Indexers, l []clients.Indexer, it Item) (out []Rel, err error) {
	var mu sync.Mutex
	var wg sync.WaitGroup
	tv := it.App == "sonarr"
	for _, i := range l {
		if tv && !i.TV || !tv && !i.Movies {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, e := x.Ask(i.ID, SearchQuery(it.Title), tv, 300, 40*time.Second)
			mu.Lock()
			defer mu.Unlock()
			if e != nil {
				err = e
				return
			}
			for _, r := range res {
				out = append(out, relFromProwlarr(r))
			}
		}()
	}
	wg.Wait()
	a := c.Arr(it.App)
	kept := out[:0]
	for _, r := range out {
		if len(newsKeysIn(r.Title)) == 0 { // no year, no episode: not worth asking Radarr
			continue
		}
		p := c.parseRel(it.App, r.Title)
		if p == nil || p.raw == nil || !a.IsSameItem(p.raw, it.Arr()) || tv && len(p.raw.EpisodeIDs) > 1 {
			continue
		}
		r.CFScore, r.CustomFormats, r.Languages = p.score, p.formats, p.languages
		kept = append(kept, r)
	}
	if len(kept) > 0 {
		err = nil // one of them is away, the others know this film
	}
	return kept, err
}

// mapOne works out what these versions could bring to a file, by their names alone.
func (c *Ctx) mapOne(it Item, rels []Rel) (row AtlasRow) {
	row = AtlasRow{At: Now(), Seen: len(rels)}
	var cur struct {
		Duration float64            `json:"duration"`
		Video    *media.Video       `json:"video"`
		Audio    []media.AudioTrack `json:"audio"`
	}
	if len(rels) == 0 || json.Unmarshal([]byte(it.Current), &cur) != nil || cur.Video == nil {
		return row
	}
	cfg := c.Config()
	P := c.EffectivePrefs(it)
	orig := or(it.OrigLang, "und")
	mi := &media.Info{Path: it.Path, Duration: cur.Duration, Size: it.Size, Audio: cur.Audio, Video: cur.Video}
	curSrc := SourceFromMedia("existing", "existing", strings.TrimSuffix(filepath.Base(it.Path), filepath.Ext(it.Path)), mi) // (the name of the file says its cut)
	ps, scores := penaltySettings(cfg), c.formatScores(c.Arr(it.App), it.App, it.ProfileID)
	upscales := config.At(cfg, "search.exclude_upscale") == false
	usable := map[string]bool{}
	for _, p := range UsableProtocols(cfg, c.Arr(it.App), it) {
		usable[p] = true
	}
	rescue := rescues(cfg)
	if rescue { // Usenet first, then the torrents
		usable["torrent"] = false
	}
	for _, all := range []bool{false, true} { // first with what can be downloaded, then with everything
		var cands []*Cand
		for _, r := range rels {
			if !all && !usable[r.Protocol] || planner.IsFullDisc(r.Title) || !upscales && penalties.LooksUpscaled(r.Title) {
				continue
			}
			view := releases.ParseTitle(r.Title, r.Languages, orig, r.CustomFormats)
			cf := r.CFScore
			v := vidOfGuess(view.Video)
			if len(planner.BannedReasons(P.Video, v)) > 0 {
				continue
			}
			src := &planner.Source{ID: r.GUID, Kind: "release", Title: r.Title, Video: v, Tracks: announcedVFQ(r.Title, 0, view.Audio), SizeGB: float64(r.Size) / GB, CFScore: &cf}
			score := float64(cf)
			src.VideoBlocked = penalties.VideoBlockReasons(ps, penalties.Release{Title: r.Title, CustomFormats: r.CustomFormats, Score: &score}, view, scores)
			if e := estimateKbps(r.Size, cur.Duration, view.Audio); e != nil {
				src.EstKBPS = *e
			}
			cands = append(cands, &Cand{S: src, Raw: r})
		}
		if len(cands) == 0 {
			continue
		}
		plan, _ := planner.Plan(P, orig, curSrc, sourcesOf(cands), c.planOpts(it, cfg, nil, 0, c.RemuxCaps(it.Key, curSrc, P, cfg), nil, nil))
		if plan == nil {
			continue
		}
		av := AvailableSummary(curSrc, plan, cands, len(rels))
		row.Gain, row.Text, row.Other = plan.ScoreNew-plan.ScoreCur, short(av.Text, 300), all && !rescue
		if b := findCand(cands, plan.VideoSource); b != nil {
			row.From = short(b.Raw.Title, 160) + " (" + b.Raw.Indexer + ")"
		} else if len(plan.FinalAudio) > 0 {
			row.From = "its sound, taken from another version"
		}
		return row
	}
	return row
}

// atlasBonus puts first the files that can surely be improved.
func atlasBonus(v string) float64 {
	var r AtlasRow
	if v == "" || json.Unmarshal([]byte(v), &r) != nil || r.Text == "" || r.Other {
		return 0
	}
	return 1.5
}

// Atlas sums it up, for the page and the journal.
type Atlas struct {
	Files  int            `json:"files"`
	Mapped int            `json:"mapped"`
	Better int            `json:"better"` // can be improved with what is downloaded here
	Other  int            `json:"other"`  // only with the other kind of download
	None   int            `json:"none"`   // versions seen, nothing better
	Blank  int            `json:"blank"`  // nothing at home
	Home   []string       `json:"home"`
	Best   []AtlasBest    `json:"best"`
	Kinds  map[string]int `json:"kinds"`
}

// AtlasBest is one of the files that would gain the most.
type AtlasBest struct {
	Title string  `json:"title"`
	Text  string  `json:"better"` // translated by the page itself
	From  string  `json:"from"`
	Gain  float64 `json:"gain"`
	Other bool    `json:"other"`
}

// AtlasState reads the whole map.
func (c *Ctx) AtlasState() (s Atlas) {
	c.DB.KVGet("atlas_home", &s.Home)
	s.Kinds = map[string]int{}
	rows := c.DB.KVPrefix(atlasPrefix)
	for _, it := range c.DB.ListItems() {
		s.Files++
		var r AtlasRow
		if v, ok := rows[atlasPrefix+it.Key]; !ok || json.Unmarshal([]byte(v), &r) != nil {
			continue
		}
		s.Mapped++
		switch {
		case r.Text != "" && r.Other:
			s.Other++
		case r.Text != "":
			s.Better++
		case r.Seen > 0:
			s.None++
		default:
			s.Blank++
		}
		if r.Text != "" {
			for _, k := range []string{"resolution", "HDR", "codec", "language", "lossless"} {
				if strings.Contains(r.Text, k) {
					s.Kinds[k]++
				}
			}
			s.Best = append(s.Best, AtlasBest{it.Title, r.Text, r.From, r.Gain, r.Other})
		}
	}
	sort.SliceStable(s.Best, func(i, j int) bool {
		if s.Best[i].Other != s.Best[j].Other {
			return !s.Best[i].Other
		}
		return s.Best[i].Gain > s.Best[j].Gain
	})
	s.Best = s.Best[:min(len(s.Best), 100)]
	return s
}

func (w *Worker) atlasLoop() {
	c := w.c
	for wait := 15 * time.Minute; ; wait = time.Hour {
		select {
		case <-w.stop:
			return
		case <-time.After(wait):
		}
		if config.At(c.Config(), "atlas.on") == false || !UsesProwlarr(c.Config()) || w.Draining() || w.scanPending() {
			continue
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					c.Warn("", "map of the library: %v", r)
				}
			}()
			w.atlasRound(atlasPause)
		}()
	}
}

func (w *Worker) atlasRound(pause time.Duration) {
	c := w.c
	x, home, err := c.homeIndexers()
	if err != nil {
		return
	}
	names := []string{}
	for _, i := range home {
		names = append(names, i.Name)
	}
	c.DB.KVSet("atlas_home", names)
	if len(home) == 0 {
		return
	}
	type due struct {
		it Item
		at float64
	}
	var todo []due
	for _, it := range c.DB.ListItems() {
		if it.Current == "" || busyStatus(it.Status) {
			continue
		}
		r, _ := c.atlasGet(it.Key)
		if Now()-r.At > atlasAge {
			todo = append(todo, due{it, r.At})
		}
	}
	sort.SliceStable(todo, func(i, j int) bool { return todo[i].at < todo[j].at })
	bad := 0
	for _, d := range todo {
		if w.stopped() || w.scanPending() || config.At(c.Config(), "atlas.on") == false {
			return
		}
		t0 := time.Now()
		rels, err := c.atHomeFor(x, home, d.it)
		if err != nil {
			if bad++; bad >= 5 { // they do not answer: later
				return
			}
			continue
		}
		bad = 0
		c.DB.KVSet(atlasPrefix+d.it.Key, c.mapOne(d.it, rels))
		select { // never more than a third of the time: the real work goes first
		case <-w.stop:
			return
		case <-time.After(max(pause, 2*time.Since(t0))):
		}
	}
}

// AtlasText is its part of the journal.
func (c *Ctx) AtlasText() string {
	s := c.AtlasState()
	if s.Mapped == 0 {
		return fmt.Sprintf("MAP OF THE LIBRARY: nothing yet (indexers at home: %s)\n", strings.Join(s.Home, ", "))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "MAP OF THE LIBRARY (indexers at home: %s): %d of %d files looked at; %d can be improved, %d only with the other kind of download, %d have nothing better at home, %d are not there at all; what would be gained: %v\n",
		strings.Join(s.Home, ", "), s.Mapped, s.Files, s.Better, s.Other, s.None, s.Blank, s.Kinds)
	for _, x := range s.Best[:min(15, len(s.Best))] {
		fmt.Fprintf(&b, "  %s: %s · %s\n", x.Title, x.Text, x.From)
	}
	return b.String()
}
