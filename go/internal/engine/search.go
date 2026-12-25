//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/flipou83/audiograft/internal/arr"
	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/langs"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/penalties"
	"github.com/flipou83/audiograft/internal/planner"
	"github.com/flipou83/audiograft/internal/releases"
	"github.com/flipou83/audiograft/internal/scoring"
	"github.com/flipou83/audiograft/internal/titles"
)

// MuxExt are the containers mkvmerge reads; the result is always .mkv.
var MuxExt = []string{".mkv", ".mp4", ".m4v", ".mov", ".avi", ".ts", ".m2ts"}

// Cand is a version the planner may use, with what the engine needs to download it.
type Cand struct {
	S      *planner.Source
	Raw    Rel
	Cache  *releases.Cache
	Cached bool
}

func sourcesOf(c []*Cand) []*planner.Source {
	out := make([]*planner.Source, len(c))
	for i, x := range c {
		out[i] = x.S
	}
	return out
}

func findCand(c []*Cand, id string) *Cand {
	for _, x := range c {
		if x.S.ID == id {
			return x
		}
	}
	return nil
}

// vidOf turns what a file really contains into what the planner knows about a video.
func vidOf(v *media.Video) planner.Vid {
	if v == nil {
		return planner.Vid{}
	}
	out := planner.Vid{Codec: v.Codec, Res: v.Res, HDR: v.HDR, Edition: v.Edition, KBPS: v.Kbps, DV: v.DV != nil, HDR10Plus: v.HDR10Plus}
	if v.DV != nil {
		if v.DV.Profile != nil {
			out.DVProfile = *v.DV.Profile
		}
	}
	return out
}

func vidOfGuess(g releases.VideoGuess) planner.Vid {
	k := 0
	if g.Kbps != nil {
		k = *g.Kbps
	}
	// a name that says Dolby Vision is one, so that profile read earlier in the file keeps counting
	return planner.Vid{Codec: g.Codec, Res: g.Res, HDR: g.HDR, Edition: g.Edition, KBPS: k,
		DV: g.HDR == "dv" || g.HDR == "dv_hdr10plus", HDR10Plus: g.HDR == "hdr10plus" || g.HDR == "dv_hdr10plus",
		DVProfile: g.DVProfile, FELBaked: g.FELBaked}
}

// SourceFromMedia is a candidate source (video + tracks) built from a measured file.
func SourceFromMedia(id, kind, title string, mi *media.Info) *planner.Source {
	video := vidOf(mi.Video)
	video.FELBaked = releases.IsFELBaked(title) || nfoSaysBaked(mi.Path)
	return &planner.Source{ID: id, Kind: kind, Title: title, Video: video, Tracks: media.MarkFrench(title, mi.Audio),
		SizeGB: float64(mi.Size) / GB, Duration: mi.Duration}
}

func estimateKbps(size int64, duration float64, tracks []media.AudioTrack) *int {
	if size == 0 || duration == 0 {
		return nil
	}
	audio := 0
	for _, t := range tracks {
		if t.Bitrate != 0 {
			audio += t.Bitrate
		} else {
			audio += media.GuessBps(t.Cls)
		}
	}
	v := max(0, int((float64(size)*8/duration-float64(audio))/1000))
	return &v
}

func hashOf(s string) int {
	h := 0
	for _, c := range s {
		h = (h*31 + int(c)) % 100000000
	}
	return h
}

func viewOf(r Release) releases.View {
	var v releases.View
	if r.Info != "" && json.Unmarshal([]byte(r.Info), &v) == nil {
		return v
	}
	return releases.View{Audio: []media.AudioTrack{}}
}

func relOf(r Release) Rel {
	var raw Rel
	_ = json.Unmarshal([]byte(r.Raw), &raw)
	raw.Protocol, raw.GUID = r.Protocol, r.Guid
	if raw.Size == 0 {
		raw.Size = r.Size
	}
	return raw
}

// ProbeRelease downloads only the first few MB of a torrent and reads its header. Returns the updated view.
func (c *Ctx) ProbeRelease(key string, item Item, row Release, duration float64) (releases.View, error) {
	cfg := c.Config()
	raw := relOf(row)
	tag := fmt.Sprintf("audiograft-probe-%d", hashOf(row.Guid))
	path, h, err := c.ProbeTorrentHeader(raw, item, row.Title, tag, int64(config.Int(cfg, "search.probe_mb"))*1024*1024, 180*time.Second)
	if err != nil {
		return releases.View{}, err
	}
	defer c.DeleteDownloads([]Handle{h}, "version only measured, no longer needed")
	mi, err := media.Probe(path, media.Options{})
	if err != nil {
		return releases.View{}, err
	}
	view := releases.ApplyProbe(viewOf(row), mi, false)
	view.Video.Kbps = estimateKbps(row.Size, duration, mi.Audio)
	return view, nil
}

// ScanReleaseFull downloads one version completely and measures it exactly. The file is kept while this item is being
// worked on (so assembling needs no second download) and the result is stored in the release database.
func (c *Ctx) ScanReleaseFull(key string, item Item, row Release) (releases.View, error) {
	cfg := c.Config()
	raw := relOf(row)
	keep := config.Bool(cfg, "download.keep_versions")
	if err := c.ensureSpace(raw, func() { c.evictCache(key) }, func() { c.Sweep(false, true, false) },
		func(t string) { c.Step(key, t, 0) }, 600*time.Second, 20); err != nil {
		return releases.View{}, err
	}
	start := func() (Handle, error) {
		h, err := c.StartDownload(raw, item, row.Title, fmt.Sprintf("audiograft-scan-%d", hashOf(row.Guid)), "")
		if err != nil && h.ID != "" {
			c.DeleteDownloads([]Handle{h}, "measuring this version failed")
		}
		return h, err
	}
	// after a restart (an update) this version may already be downloading or finished: pick it up, never fetch it twice
	var h Handle
	old := c.Reattach(item, row.Guid)
	if old != nil {
		h = *old
		c.Log(key, fmt.Sprintf("Picking up the download that was already under way: '%s'", short(row.Title, 70)))
	} else {
		var err error
		if h, err = start(); err != nil {
			return releases.View{}, err
		}
	}
	ok, leave := false, false
	defer func() {
		if !(ok && keep) && !leave {
			why := "measuring this version failed"
			if ok {
				why = "version measured and not kept"
			}
			c.DeleteDownloads([]Handle{h}, why)
		}
	}()
	wait := func() (string, error) {
		return c.WaitDone(h, item, func(pct float64, txt string) {
			c.Step(key, fmt.Sprintf("%s (measuring %s)", txt, short(row.Title, 36)), pct)
		}, time.Duration(config.Int(cfg, "download.stall_minutes"))*time.Minute, time.Duration(config.Float(cfg, "download.max_hours")*3600)*time.Second)
	}
	c.holdDownload(key, h)
	p, err := wait()
	if err != nil && old != nil && !AsFetchWait(err) && !AsAway(err) { // the earlier download is no good any more: once more from the start
		c.DeleteDownloads([]Handle{h}, "earlier download unusable: "+err.Error())
		var e error
		if h, e = start(); e != nil {
			return releases.View{}, e
		}
		c.holdDownload(key, h)
		p, err = wait()
	}
	if err != nil {
		if AsAway(err) {
			leave = true // the download goes on without us: it is picked up again later
			return releases.View{}, err
		}
		if AsFetchWait(err) {
			if away := c.prowlarrAway(raw); away != nil {
				return releases.View{}, away
			}
			c.CoolIndexer(row.Indexer)
		}
		return releases.View{}, err
	}
	c.Step(key, "Measuring every track exactly", 0)
	mi, err := media.Probe(p, media.Options{MediaInfo: true, ScanFrames: true, Exact: true})
	if err != nil {
		return releases.View{}, err
	}
	view := releases.ApplyProbe(viewOf(row), mi, true)
	if keep {
		hb, _ := json.Marshal(h)
		view.Cache = &releases.Cache{Path: p, Handle: hb}
	}
	ok = true
	return view, nil
}

// CacheGB is the GB of fully downloaded versions currently kept for one file.
func (c *Ctx) CacheGB(key string) float64 {
	tot := 0.0
	for _, r := range c.DB.ListReleases(key) {
		if r.Info != "" && viewOf(r).Cache != nil {
			tot += float64(r.Size) / GB
		}
	}
	return tot
}

// evictCache makes room: the kept versions of a file go, except those its running work holds.
func (c *Ctx) evictCache(key string) {
	held, keep := c.heldDownloads(), map[string]bool{}
	for _, r := range c.DB.ListReleases(key) {
		if cc := viewOf(r).Cache; cc != nil {
			var h Handle
			if json.Unmarshal(cc.Handle, &h) == nil && held[clientID{h.Client, h.ID}] {
				keep[r.Guid] = true
			}
		}
	}
	c.PurgeCache(key, keep)
}

// PurgeCache deletes kept versions (except the ones named) and forgets where they were.
func (c *Ctx) PurgeCache(key string, keepGUIDs map[string]bool) {
	var handles []Handle
	for _, r := range c.DB.ListReleases(key) {
		if r.Info == "" || keepGUIDs[r.Guid] {
			continue
		}
		v := viewOf(r)
		if v.Cache == nil {
			continue
		}
		var h Handle
		if json.Unmarshal(v.Cache.Handle, &h) == nil {
			handles = append(handles, h)
		}
		v.Cache = nil
		c.DB.SetReleaseInfo(key, r.Guid, v, -1)
	}
	if len(handles) > 0 {
		c.DeleteDownloads(handles, "kept versions cleared (cache purge)")
	}
}

// CapInfo is the limit for one resolution: a share of the VIDEO bit rate of the Remux versions of this title.
type CapInfo struct {
	Cap      float64 // kb/s
	Ref      float64 // kb/s: the video bit rate of the Remux taken as the reference
	N        int
	Measured bool // the reference comes from files really read, not from their size
}

// remuxAudioBps is what the sound of a Remux takes at least: a lossless track and a few others. A release name does not
// say all the tracks, so this much is always removed from an estimate.
const remuxAudioBps = 5_000_000

// RemuxCaps is the optional limit on the video: a share (e.g. 50 %) of the video bit rate of the Remux versions found
// for this title, per resolution. The sound never counts. A Remux that was really read gives its exact video bit rate;
// the others are estimated from their size and the length of the film.
func (c *Ctx) RemuxCaps(key string, cur *planner.Source, P planner.Prefs, cfg config.Map) map[string]CapInfo {
	rc := P.Video.RemuxCap
	if !config.Bool(cfg, "preferences.video.remux_cap.enabled") {
		return map[string]CapInfo{}
	}
	measured, guessed := map[string][]float64{}, map[string][]float64{}
	for _, row := range c.DB.ListReleases(key) {
		if !releases.IsRemux(row.Title) {
			continue
		}
		var raw struct {
			FullSeason bool `json:"fullSeason"`
		}
		_ = json.Unmarshal([]byte(row.Raw), &raw)
		if raw.FullSeason { // a whole-season pack is not the size of one episode
			continue
		}
		res := releases.ParseTitle(row.Title, nil, "", nil).Video.Res
		view := viewOf(row)
		if row.Probed > 0 && view.Video.Exact && view.Video.Kbps != nil && *view.Video.Kbps > 0 {
			measured[res] = append(measured[res], float64(*view.Video.Kbps))
			continue
		}
		if row.Size == 0 || cur.Duration == 0 {
			continue
		}
		audio := 0
		for _, t := range view.Audio {
			if t.Bitrate != 0 {
				audio += t.Bitrate
			} else {
				audio += media.GuessBps(t.Cls)
			}
		}
		if v := (float64(row.Size)*8/cur.Duration - float64(max(audio, remuxAudioBps))) / 1000; v > 0 {
			guessed[res] = append(guessed[res], v)
		}
	}
	if releases.IsRemux(cur.Title) && cur.Video.KBPS > 0 {
		measured[cur.Video.Res] = append(measured[cur.Video.Res], float64(cur.Video.KBPS))
	}
	how := config.Str(cfg, "preferences.video.remux_cap.reference")
	if how == "" {
		how = "largest"
	}
	pct := 50.0
	if rc.Percent != nil {
		pct = *rc.Percent
	}
	out := map[string]CapInfo{}
	add := func(res string, v []float64, exact bool) {
		var ref float64
		switch how {
		case "largest":
			ref = v[0]
			for _, x := range v {
				ref = math.Max(ref, x)
			}
		case "median":
			s := append([]float64(nil), v...)
			sort.Float64s(s)
			if n := len(s); n%2 == 1 {
				ref = s[n/2]
			} else {
				ref = (s[n/2-1] + s[n/2]) / 2
			}
		default:
			for _, x := range v {
				ref += x
			}
			ref /= float64(len(v))
		}
		out[res] = CapInfo{Cap: ref * pct / 100, Ref: ref, N: len(v), Measured: exact}
	}
	for res, v := range guessed {
		add(res, v, false)
	}
	for res, v := range measured { // the real figures win over the estimates
		add(res, v, true)
	}
	return out
}

// UsesProwlarr is true when Audiograft asks the indexers itself: through Prowlarr, or those typed in its own settings
// (settings: source auto/prowlarr). Otherwise Radarr/Sonarr search.
func UsesProwlarr(cfg config.Map) bool {
	src := config.Str(cfg, "search.source")
	if src == "" {
		src = "auto"
	}
	return (hasProwlarr(cfg) || len(DirectIndexers(cfg)) > 0) && (src == "auto" || src == "prowlarr")
}

func hasProwlarr(cfg config.Map) bool {
	return config.Bool(cfg, "prowlarr.enabled") && config.Str(cfg, "prowlarr.url") != "" && config.Str(cfg, "prowlarr.api_key") != ""
}

// FrankensteinScoring: predicting the Radarr/Sonarr score of the combined file needs the new file to carry a
// descriptive name.
func FrankensteinScoring(cfg config.Map) bool {
	opt := config.At(cfg, "preferences.optimize_arr_score")
	optimize := opt == nil || opt == true
	rename := config.At(cfg, "after.rename_to_match")
	return optimize && config.Float(cfg, "preferences.arr_score_weight") != 0 && (rename == nil || rename == true)
}

var (
	reParens = regexp.MustCompile(`[()]`)
	reSpaces = regexp.MustCompile(`\s+`)
	reEpTail = regexp.MustCompile(`\s+S\d+E\d+\s*$`)
)

// SearchQuery is the text sent to the indexers: the title without parentheses.
func SearchQuery(title string) string {
	return strings.TrimSpace(reSpaces.ReplaceAllString(reParens.ReplaceAllString(title, " "), " "))
}

// SeasonQuery is 'Show S02' for an episode 'Show S02E05': one search for the whole season.
func SeasonQuery(it Item) string {
	t := strings.TrimSpace(reEpTail.ReplaceAllString(it.Title, ""))
	s := 0
	if it.Season != nil {
		s = *it.Season
	}
	return fmt.Sprintf("%s S%02d", SearchQuery(t), s)
}

func relFromProwlarr(r clients.Release) Rel {
	rel := Rel{GUID: r.GUID, Title: r.Title, Indexer: r.Indexer, IndexerID: r.IndexerID, Protocol: r.Protocol, Size: r.Size,
		DownloadURL: r.DownloadURL, MagnetURL: r.MagnetURL}
	if r.Seeders != nil {
		rel.Seeders = *r.Seeders
	}
	var extra struct {
		InfoHash string `json:"infoHash"`
	}
	_ = json.Unmarshal(r.Raw, &extra)
	rel.InfoHash = extra.InfoHash
	return rel
}

// askProwlarr asks every indexer separately (several at a time), so a slow one can be skipped. It says how many indexers answered, and the error when Prowlarr itself could not be asked.
func (c *Ctx) askProwlarr(key, q string, tv bool) (out []Rel, answered int, err error) {
	return c.askIndexers(key, q, tv, nil)
}

// askIndexers asks those that pass the choice (nil = all of them).
func (c *Ctx) askIndexers(key, q string, tv bool, pick func(clients.Indexer) bool) (out []Rel, answered int, err error) {
	pr := c.indexers()
	cfg := c.Config()
	tmo := time.Duration(config.Int(cfg, "search.indexer_timeout")) * time.Second
	if tmo <= 0 {
		tmo = 40 * time.Second
	}
	idx, err := pr.List()
	if away := awayOr("Prowlarr", err); AsAway(away) {
		return nil, 0, away
	}
	if err != nil {
		c.Err(key, "Could not list Prowlarr's indexers (%v): asking all of them in one request", err)
		idx = nil
	}
	if len(idx) == 0 {
		if pr.P == nil {
			return nil, 0, nil
		}
		res, err := pr.P.Search(q, tv, 200)
		if err != nil {
			c.Err(key, "  no answer (%s)", short(err.Error(), 90))
			return nil, 0, nil
		}
		out := make([]Rel, len(res))
		for i, r := range res {
			out[i] = relFromProwlarr(r)
		}
		return out, 1, nil
	}
	kind := "" // an indexer may refuse every search by identifier and answer the ordinary ones: counted apart
	if strings.HasPrefix(q, "{") {
		kind = "id"
	}
	idx, aside := c.offTopic(key, idx, tv)
	idx, other := c.oneProtocol(key, idx)
	aside += other
	if pick != nil {
		var some []clients.Indexer
		for _, ix := range idx {
			if pick(ix) {
				some = append(some, ix)
			}
		}
		if idx = some; len(idx) == 0 {
			return nil, 0, nil
		}
	}
	idx = c.usableIndexers(key, kind, idx)
	got := map[string]int{}
	type answer struct {
		ix  clients.Indexer
		res []clients.Release
		err error
	}
	ch := make(chan answer, len(idx))
	sem := make(chan struct{}, 8)
	stop := make(chan struct{})
	defer close(stop) // those still waiting for their turn are not asked any more
	var began sync.Map
	for _, ix := range idx {
		go func(ix clients.Indexer) {
			select {
			case sem <- struct{}{}:
			case <-stop:
				return
			}
			defer func() { <-sem }()
			began.Store(ix.ID, true)
			limit := 200
			if ix.Local {
				limit = 1000
			}
			t0 := time.Now()
			res, err := pr.Ask(ix.ID, q, tv, limit, tmo)
			c.noteAnswer(ix.Name, time.Since(t0), len(res), err != nil)
			ch <- answer{ix, res, err}
		}(ix)
	}
	seen := 0
	pending := map[int]string{}
	for _, ix := range idx {
		pending[ix.ID] = ix.Name
	}
	c.Stage(key, "prowlarr", fmt.Sprintf("1. Prowlarr: asking %d indexers", len(idx)), "run", fmt.Sprintf("0/%d answered", len(idx)), 0)
	deadline := time.After(tmo + 15*time.Second)
	saw := func(ix clients.Indexer, ok bool) {
		if c.health.saw(kind+fmt.Sprint(ix.ID), ok) {
			c.Logf(key, "  %s failed %d times in a row: not asked for an hour", ix.Name, indexerFailsMax)
		}
	}
	empty := 0
loop:
	for seen < len(idx) {
		select {
		case a := <-ch:
			seen++
			delete(pending, a.ix.ID)
			if a.err != nil {
				c.Err(key, "  %s: no answer (%s)", a.ix.Name, short(a.err.Error(), 90))
				if away := awayOr("Prowlarr", a.err); !AsAway(away) {
					saw(a.ix, false)
				}
			} else {
				answered++
				saw(a.ix, true)
				got[yieldName(a.ix, tv)] = len(a.res)
				for _, r := range a.res {
					out = append(out, relFromProwlarr(r))
				}
				if len(a.res) == 0 { // one line for all of them: there are often forty
					empty++
				} else {
					c.Logf(key, "  %s: %d results", a.ix.Name, len(a.res))
				}
			}
			c.Stage(key, "prowlarr", "", "run", fmt.Sprintf("%d/%d indexers answered · %d results so far", seen, len(idx), len(out)),
				float64(100*seen/len(idx)))
		case <-deadline:
			break loop
		}
	}
	if empty > 0 {
		c.Logf(key, "  %d indexers found nothing", empty)
	}
	if len(pending) > 0 {
		var names []string
		for _, ix := range idx {
			if n, late := pending[ix.ID]; late {
				names = append(names, n)
				if _, asked := began.Load(ix.ID); asked {
					saw(ix, false)
				}
			}
		}
		c.Err(key, "Skipped (too slow or failing): %s", joinSorted(names))
	}
	c.saveSpeeds()
	if kind == "" { // (many cannot be asked by identifier: that says nothing of what they have)
		c.yielded(got)
	}
	if answered > 0 {
		answered += aside // left out on purpose: this is not a breakdown
	}
	return out, answered, nil
}

const seasonTTL = 2 * 3600

func (c *Ctx) searchFound(key string, item Item, q string, tv bool) []Rel {
	t0 := time.Now()
	c.Logf(key, "Asking Prowlarr (all indexers) for: %s", q)
	found, answered, err := c.askProwlarr(key, q, tv)
	if err == nil && !c.health.enough(answered) {
		err = &Away{"Prowlarr", fmt.Sprintf("only %d indexers gave an answer", answered)}
	}
	if err != nil { // this search says nothing about the film: it must not be taken for "nothing better"
		c.searchStopped(key, err)
	}
	el := time.Since(t0).Seconds()
	c.Stage(key, "prowlarr", "", "done", fmt.Sprintf("%d results in %.1f s", len(found), el), -1)
	c.Logf(key, "Prowlarr returned %d results in %.1f s", len(found), el)
	if cap := config.Int(c.Config(), "search.prowlarr_max_results"); cap > 0 && len(found) > cap {
		c.Logf(key, "Only the first %d of %d results are read (setting 'Results read per search')", cap, len(found))
		found = found[:cap]
	}
	return found
}

func (c *Ctx) seasonResults(key string, item Item) []Rel {
	sid := 0
	if item.Season != nil {
		sid = *item.Season
	}
	sk := fmt.Sprintf("%d:%d:%s", item.SeriesID, sid, c.protoKey(item)) // (the torrents and Usenet do not have the same answer)
	c.mu.Lock()
	lk := c.seasonLock[sk]
	if lk == nil {
		lk = &sync.Mutex{}
		c.seasonLock[sk] = lk
	}
	c.mu.Unlock()
	lk.Lock() // two episodes of one season never search at once
	defer lk.Unlock()
	if hit, ok := c.seasonC.Get(sk); ok && Now()-hit.t < seasonTTL {
		c.Logf(key, "Season search already done %d min ago: reusing its %d results", int((Now()-hit.t)/60), len(hit.r))
		c.Stage(key, "prowlarr", "1. Prowlarr: season search already done", "done", fmt.Sprintf("%d results reused", len(hit.r)), -1)
		return hit.r
	}
	found := c.searchFound(key, item, SeasonQuery(item), true)
	if !c.isStopped(key) { // an incomplete answer is not kept for the other episodes
		c.seasonC.Set(sk, seasonHit{Now(), found})
	}
	return found
}

// ProwlarrReleases searches through Prowlarr, then asks Radarr/Sonarr to read every result: keeps only those that are
// THIS movie or episode, with their custom-format score and languages. TV: ONE search covers the whole season.
func (c *Ctx) ProwlarrReleases(key string, item Item) []Rel {
	cfg := c.Config()
	whole := item.App == "sonarr" && item.Season != nil
	if v := config.At(cfg, "search.season_search"); v != nil && v != true {
		whole = false
	}
	var found []Rel
	if whole {
		found = c.seasonResults(key, item)
	}
	out := c.matchResults(key, item, found, whole)
	if whole && len(out) == 0 && !c.isStopped(key) {
		c.Log(key, "Nothing for this episode in the season search: searching this episode alone")
		out = c.matchResults(key, item, nil, false)
	}
	return out
}

func (c *Ctx) matchResults(key string, item Item, found []Rel, have bool) []Rel {
	name := capital(item.App)
	if !have {
		found = c.searchFound(key, item, SearchQuery(item.Title), item.App == "sonarr")
	}
	t1, total := time.Now(), len(found)
	c.Stage(key, "read", fmt.Sprintf("2. %s: reading each result (score, language)", name), "run", fmt.Sprintf("0/%d", total), 0)
	a := c.Arr(item.App)
	type res struct {
		i int
		p *parsedRel
	}
	// three readers share the list; "stop" ends them when this function leaves, so that a slow Radarr/Sonarr is not
	// asked about hundreds of names nobody waits for any more
	ch := make(chan res, total)
	jobs := make(chan int, total)
	stop := make(chan struct{})
	defer close(stop)
	for i := range found {
		jobs <- i
	}
	close(jobs)
	for w := 0; w < 3; w++ {
		go func() {
			for i := range jobs {
				select {
				case <-stop:
					return
				default:
				}
				ch <- res{i, c.parseRel(item.App, found[i].Title)}
			}
		}()
	}
	infos := map[int]*parsedRel{}
	done := 0
	limit := time.After(time.Duration(max(90, total)) * time.Second)
wait:
	for done < total {
		select {
		case r := <-ch:
			infos[r.i] = r.p
			done++
			if done%5 == 0 || done == total {
				c.Stage(key, "read", "", "run", fmt.Sprintf("%d/%d results read", done, total), float64(100*done/max(1, total)))
			}
		case <-limit:
			c.Err(key, "%s was too slow to read all results: kept the %d it had read", name, done)
			break wait
		}
	}
	state := "done"
	if done != total {
		state = "fail"
	}
	c.Stage(key, "read", "", state, fmt.Sprintf("%d/%d read in %.1f s", done, total, time.Since(t1).Seconds()), -1)
	c.Logf(key, "%s read %d/%d results in %.1f s", name, done, total, time.Since(t1).Seconds())
	if total > 0 && !slices.ContainsFunc(slices.Collect(maps.Values(infos)), func(p *parsedRel) bool { return p != nil }) && !c.ping(name) {
		c.searchStopped(key, &Away{name, "it read none of the release names"})
	}
	var out []Rel
	for i, r := range found {
		p := infos[i]
		if p == nil || p.raw == nil || !a.IsSameItem(p.raw, item.Arr()) {
			continue
		}
		r.Prowlarr = r.IndexerID == nil || *r.IndexerID >= 0 // (a direct indexer has a negative number) r is a copy: the list the readers look at is never changed
		r.CFScore = p.score
		r.CustomFormats = p.formats
		r.Languages = p.languages
		r.Rejections = nil
		r.FullSeason = item.App == "sonarr" && len(p.raw.EpisodeIDs) > 1
		out = append(out, r)
	}
	what := "episode"
	if item.App == "radarr" {
		what = "movie"
	}
	c.Stage(key, "match", "3. Keeping the ones that are this "+what, "done", fmt.Sprintf("%d of %d", len(out), total), -1)
	c.Logf(key, "%d of them are this %s (according to %s)", len(out), what, name)
	return out
}

type parsedRel struct {
	raw       *arr.ParseResult
	score     int
	formats   []string
	languages []string
}

// IsSame helpers: arr.ParseResult is used directly.
func (c *Ctx) parseRel(app, title string) *parsedRel {
	p := c.Parse(app, title)
	if p == nil {
		return nil
	}
	sc := 0
	if p.Score != nil {
		sc = *p.Score
	}
	return &parsedRel{raw: p, score: sc, formats: p.Formats, languages: p.Languages}
}

// localScore is the score a made-up file name would get, worked out from the local copy of the profile (nil: ask
// Radarr/Sonarr). Only when allowed, trusted and fully decided.
func (c *Ctx) localScore(app string, profileID int, title string) *int {
	cfg := c.Config()
	if v := config.At(cfg, "scoring.use_local"); v != nil && v != true {
		return nil
	}
	if c.Scoring == nil || profileID == 0 {
		return nil
	}
	sn := c.Scoring.Load().Snap(app)
	if !scoring.Trusted(sn) {
		return nil
	}
	s, ok := scoring.LocalScore(sn, app, profileID, scoring.Release{Title: title})
	if !ok {
		return nil
	}
	return &s.Score
}

type named struct {
	score *int
	title string
}

// BestName is the file name that Radarr/Sonarr rate highest: it names the 1, 2 or 3 best kinds of audio kept in the
// file (naming a track that costs points is optional, naming one that earns points is not).
func (c *Ctx) BestName(item Item, baseTitle string, tracks []media.AudioTrack) (*int, string) {
	tr := make([]titles.Track, len(tracks))
	for i, t := range tracks {
		tr[i] = titles.Track{Cls: t.Cls, Channels: t.Channels, Bitrate: t.Bitrate}
	}
	var best *named
	for _, kinds := range []int{3, 2, 1} {
		title := titles.ComposeTitle(baseTitle, tr, kinds)
		if mine := c.localScore(item.App, item.ProfileID, title); mine != nil {
			if best == nil || best.score == nil || *mine > *best.score {
				best = &named{mine, title}
			}
			continue
		}
		var sc *int
		if p := c.Parse(item.App, title); p != nil && p.Score != nil {
			sc = p.Score
		}
		if best == nil || (sc != nil && (best.score == nil || *sc > *best.score)) {
			best = &named{sc, title}
		}
	}
	return best.score, best.title
}

// MakeScorer is scorer(source, tracks) -> (predicted Radarr/Sonarr score | nil, release-style name of the combined file).
func (c *Ctx) MakeScorer(item Item) planner.Scorer {
	return func(src *planner.Source, tracks []media.AudioTrack) (*int, string) {
		return c.BestName(item, src.Title, tracks)
	}
}

// WithHeartbeat runs fn (one long blocking call) while the item's step shows the elapsed time and a moving bar.
func (c *Ctx) WithHeartbeat(key, label string, fn func() []Rel, expect int) []Rel {
	stop := make(chan struct{})
	done := make(chan struct{})
	t0 := time.Now()
	go func() {
		defer close(done)
		defer func() { _ = recover() }() // a Cancel raised here must not crash the program
		tk := time.NewTicker(2 * time.Second)
		defer tk.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tk.C:
				el := int(time.Since(t0).Seconds())
				c.Step(key, fmt.Sprintf("%s (%d s)", label, el), float64(min(95, 100*el/expect)))
			}
		}
	}()
	defer func() {
		close(stop)
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
	}()
	return fn()
}

// relFromArr converts a Radarr/Sonarr interactive-search result.
func relFromArr(m map[string]any) Rel {
	s := func(k string) string { v, _ := m[k].(string); return v }
	n := func(k string) float64 { v, _ := m[k].(float64); return v }
	names := func(k string) []string {
		var out []string
		l, _ := m[k].([]any)
		for _, x := range l {
			switch v := x.(type) {
			case map[string]any:
				if nm, _ := v["name"].(string); nm != "" {
					out = append(out, nm)
				}
			case string:
				out = append(out, v)
			}
		}
		return out
	}
	r := Rel{GUID: s("guid"), Title: s("title"), Indexer: s("indexer"), Protocol: strings.ToLower(s("protocol")), Size: int64(n("size")),
		Seeders: int(n("seeders")), CFScore: int(n("customFormatScore")), DownloadURL: s("downloadUrl"), MagnetURL: s("magnetUrl"),
		InfoHash: s("infoHash"), Languages: names("languages"), CustomFormats: names("customFormats"), FullSeason: m["fullSeason"] == true}
	if v, ok := m["indexerId"].(float64); ok {
		i := int(v)
		r.IndexerID = &i
	}
	for _, x := range func() []any { l, _ := m["rejections"].([]any); return l }() {
		if t, ok := x.(string); ok {
			r.Rejections = append(r.Rejections, t)
		}
	}
	return r
}

// CandidatesFor asks Radarr/Sonarr (or Prowlarr), stores everything in the release database and returns planner sources.
func (c *Ctx) CandidatesFor(key string, item Item, cur *media.Info, orig string, failed, real map[string]bool, P planner.Prefs, namesOnly bool) ([]*Cand, error) {
	cfg := c.Config()
	a := c.Arr(item.App)
	var rels []Rel
	if r, ok := c.RelCache.Get(key); ok {
		rels = r // already searched a moment ago (name check)
	} else if UsesProwlarr(cfg) {
		c.Step(key, "Searching through Prowlarr", 0)
		c.takeStopped(key)
		rels = c.ProwlarrReleases(key, item)
		if e := c.takeStopped(key); e != nil {
			return nil, e
		}
		rels = c.WithLanguageTiers(key, item, rels, NeededLanguages(P, cur, orig), orig)
		if e := c.takeStopped(key); e != nil {
			need := NeededLanguages(P, cur, orig)
			if !slices.ContainsFunc(rels, func(r Rel) bool { return HasNeededLanguage(r, orig, need) }) {
				return nil, e // the language was not really looked for: this says nothing about the film
			}
		}
	} else {
		label := "Asking indexers through " + capital(item.App)
		c.Step(key, label, 0)
		rels = c.WithHeartbeat(key, label, func() []Rel {
			raw, err := a.Releases(item.Arr())
			if err != nil {
				c.Err(key, "%s did not answer the search: %v", capital(item.App), err)
				if c.ping(capital(item.App)) { // it is there, this one search failed: this file waits, the others go on
					c.searchStopped(key, skipf("%s: no answer for the search of this file (%s)", capital(item.App), short(err.Error(), 160)))
				} else {
					c.searchStopped(key, &Away{capital(item.App), short(err.Error(), 160)})
				}
				return nil
			}
			out := make([]Rel, len(raw))
			for i, m := range raw {
				out[i] = relFromArr(m)
			}
			return out
		}, 120)
		if e := c.takeStopped(key); e != nil {
			return nil, e
		}
	}
	c.RelCache.Set(key, rels)
	order := c.protocols(item)
	if len(order) == 0 {
		return nil, skipf("enable SABnzbd and/or qBittorrent in the settings first")
	}
	allowed := map[string]bool{}
	for _, p := range order {
		allowed[p] = true
	}
	pref := order[0]
	c.Log(key, "Download order: "+strings.Join(order, " > "))
	var minScore *int
	if config.Bool(cfg, "search.respect_profile_min_score") && item.ProfileID != 0 {
		v := a.MinFormatScore(item.ProfileID)
		minScore = &v
	}
	if FrankensteinScoring(cfg) {
		minScore = nil // a low-scoring version may still become a good file once its audio is replaced
	}
	c.Logf(key, "%d releases found by the indexers", len(rels))
	var fmtScores map[string]int
	if v := config.At(cfg, "search.avoid_penalized_video"); v == nil || v == true {
		fmtScores = c.formatScores(a, item.App, item.ProfileID)
	}
	for _, r := range rels {
		c.DB.SaveRelease(key, r)
	}
	rows := map[string]Release{}
	for _, r := range c.DB.ListReleases(key) {
		rows[r.Guid] = r
	}
	type kept struct {
		r    Rel
		row  Release
		view releases.View
	}
	var keep []kept
	need := NeededLanguages(P, cur, orig)
	minSeeders := config.Int(cfg, "search.min_seeders")
	for _, r := range rels {
		g := r.GUID
		if r.Protocol == "torrent" && !allowed["torrent"] && c.TorrentsAway() && slices.Contains(UsableProtocols(cfg, a, item), "torrent") {
			c.lookAgainIn(key, 86400) // only because qBittorrent is away
		}
		if failed[g] || real[g] || !allowed[r.Protocol] || (r.DownloadURL == "" && r.MagnetURL == "") {
			continue
		}
		if planner.IsFullDisc(r.Title) {
			continue // the folders of a disc, 60 GB and more: SABnzbd refuses them, or no single file holds the film
		}
		if c.IndexerBlocked(r) {
			c.lookAgainIn(key, 2*3600)
			continue // this indexer made SABnzbd wait a moment ago, or Prowlarr has put it aside: its versions would only sit in the queue
		}
		if r.Protocol == "usenet" && r.FullSeason {
			continue // an NZB cannot be limited to one episode
		}
		rej := strings.ToLower(strings.Join(r.Rejections, " "))
		if strings.Contains(rej, "blocklist") || strings.Contains(rej, "blacklist") {
			continue
		}
		if r.Protocol == "torrent" && r.Seeders < minSeeders {
			continue
		}
		donor := HasNeededLanguage(r, orig, need) // only its sound is wanted: its picture and score matter less
		if minScore != nil && r.CFScore < *minScore && !donor {
			continue
		}
		if !r.FullSeason {
			if ok, _ := planner.VideoOKForRelease(P, float64(r.Size)/GB); !ok {
				continue
			}
		}
		if config.At(cfg, "search.exclude_upscale") != false && penalties.LooksUpscaled(r.Title) {
			continue // no upscale at all, not even for its sound (switch off with search.exclude_upscale = false)
		}
		row := rows[g]
		var view releases.View
		if row.Info != "" {
			view = viewOf(row)
		} else {
			view = releases.ParseTitle(r.Title, r.Languages, orig, r.CustomFormats)
			c.DB.SetReleaseInfo(key, g, view, -1)
		}
		if len(planner.BannedReasons(P.Video, vidOfGuess(view.Video))) > 0 && !donor {
			continue // uses something on your banned list (unless it is kept only for its language)
		}
		keep = append(keep, kept{r, row, view})
	}
	twins := func() []twinRow {
		rows := make([]twinRow, len(keep))
		for i, k := range keep {
			rows[i] = twinRow{k.r.Title, float64(k.r.Size) / GB, k.row.Probed, k.view}
		}
		return rows
	}
	// what was measured in one copy of a release is known for all its copies: none of them is downloaded to be measured
	share := func() {
		rows := twins()
		for _, i := range shareMeasurements(rows) {
			keep[i].view, keep[i].row.Probed = rows[i].view, 2
			c.DB.SetReleaseInfo(key, keep[i].r.GUID, rows[i].view, 2)
		}
	}
	if !namesOnly {
		share()
	}
	// look inside the most promising ones (first MB only) to replace name-based guesses
	quick := func(k kept) float64 {
		_, sc, _ := planner.Score(P, orig, vidOfGuess(k.view.Video), k.view.Audio, false)
		return sc + float64(k.r.CFScore)/1000
	}
	sort.SliceStable(keep, func(i, j int) bool { return quick(keep[i]) > quick(keep[j]) })
	mode := config.Str(cfg, "search.probe_mode")
	if mode == "" {
		mode = "none"
	}
	if namesOnly {
		mode = "none"
	}
	vp := config.Str(cfg, "search.verify_protocol")
	verifyUsenet := (vp == "usenet" || vp == "") && config.Bool(cfg, "sabnzbd.enabled") && config.Str(cfg, "sabnzbd.url") != "" && config.Str(cfg, "sabnzbd.api_key") != ""
	if mode != "none" {
		limit, level := config.Int(cfg, "search.probe_top_n"), 1
		if mode == "full" {
			limit, level = config.Int(cfg, "search.full_scan_max"), 2
		}
		done := 0
		for i := range keep {
			if done >= limit {
				break
			}
			r, row, view := keep[i].r, keep[i].row, keep[i].view
			if row.Probed >= level || (mode == "header" && r.Protocol != "torrent") {
				continue
			}
			if mode == "full" && r.Protocol != "usenet" {
				continue // torrents are judged by name (they can take days); only Usenet versions are downloaded to check
			}
			if mode == "full" {
				if mx := config.Float(cfg, "download.cache_max_gb"); mx != 0 && c.CacheGB(key) >= mx {
					c.Warn(key, "Kept-versions limit reached (%v GB): not measuring more versions", mx)
					break
				}
			}
			verb := "Looking inside"
			if mode == "full" {
				verb = "Measuring"
			}
			c.Step(key, fmt.Sprintf("%s version %d/%d", verb, done+1, limit), 0)
			var nv releases.View
			var err error
			if mode == "full" {
				nv, err = c.measure(key, item, row)
			} else {
				nv, err = c.ProbeRelease(key, item, row, cur.Duration)
			}
			if AsAway(err) {
				return nil, err
			}
			if err != nil {
				c.Warn(key, "  could not analyse '%s': %v", short(r.Title, 50), err)
				c.DB.SetReleaseInfo(key, r.GUID, view, level)
				if AsNoSpace(err) {
					c.Warn(key, "The download drive is full: the remaining versions are judged by their names")
					break
				}
				done++
				continue
			}
			if mode == "full" {
				if mm := releases.Mismatch(view, nv); len(mm) > 0 {
					nv.Mismatch = mm
					c.Warn(key, "  the name of '%s' does not match its content (%s): the real content is used", short(r.Title, 50), strings.Join(mm, "; "))
				}
			}
			c.DB.SetReleaseInfo(key, r.GUID, nv, level)
			keep[i].view = nv
			var tl []string
			for _, t := range nv.Audio {
				tl = append(tl, t.Lang+" "+t.Cls)
			}
			kb := "?"
			if nv.Video.Kbps != nil {
				kb = fmt.Sprint(*nv.Video.Kbps)
			}
			c.Logf(key, "  %s: %s %s %s %s kb/s, %s", short(r.Title, 70), nv.Video.Codec, nv.Video.Res, nv.Video.HDR, kb, strings.Join(tl, ", "))
			done++
		}
	}
	// Curiosity: a wanted language is missing and no version is known to have it. The versions that might carry it (the name
	// says so, "MULTI", or nothing is known of their sound) are measured for real, one after the other, until the language
	// is found; there is no small limit, because finding the missing language matters more than a few downloads.
	if len(need) > 0 && verifyUsenet && !namesOnly && config.At(cfg, "search.curious_language") != false {
		have := map[string]bool{}
		for _, k := range keep {
			if k.row.Probed >= 2 && k.view.Probed >= 2 {
				for _, t := range k.view.Audio {
					have[langs.Norm(t.Lang)] = true
				}
			}
		}
		missing := func() []string {
			var m []string
			for _, n := range need {
				if !have[n] {
					m = append(m, n)
				}
			}
			return m
		}
		var order []int
		for i := range keep {
			if keep[i].r.Protocol == "usenet" && keep[i].row.Probed < 2 && curiosityClass(keep[i].r, keep[i].view, orig, need) >= 0 {
				order = append(order, i)
			}
		}
		sort.SliceStable(order, func(a, b int) bool {
			x, y := keep[order[a]], keep[order[b]]
			if cx, cy := curiosityClass(x.r, x.view, orig, need), curiosityClass(y.r, y.view, orig, need); cx != cy {
				return cx < cy
			}
			return x.r.Size < y.r.Size
		})
		if len(missing()) > 0 && len(order) > 0 {
			c.Logf(key, "The language %s is missing: %d versions might have it, they will be measured one by one until it is found", strings.Join(missing(), ", "), len(order))
		}
		tried := map[int]int{}
		for n, i := range order {
			if len(missing()) == 0 || n >= curiosityMax {
				break
			}
			class := curiosityClass(keep[i].r, keep[i].view, orig, need)
			if tried[class]++; tried[class] > curiosityPer[class] {
				continue
			}
			if mx := config.Float(cfg, "download.cache_max_gb"); mx != 0 && c.CacheGB(key) >= mx {
				c.Warn(key, "Kept-versions limit reached (%v GB): not measuring more versions", mx)
				break
			}
			r, row, view := keep[i].r, keep[i].row, keep[i].view
			if row.Probed >= 2 {
				continue
			}
			c.Step(key, fmt.Sprintf("Looking for the missing language: measuring version %d/%d", n+1, len(order)), 0)
			nv, err := c.measure(key, item, row)
			if AsAway(err) {
				return nil, err
			}
			if err != nil {
				c.Warn(key, "  could not measure '%s': %v", short(r.Title, 50), err)
				c.DB.SetReleaseInfo(key, r.GUID, view, 2)
				if AsNoSpace(err) {
					c.Warn(key, "The download drive is full: the other versions are judged by their names")
					break
				}
				continue
			}
			if mm := releases.Mismatch(view, nv); len(mm) > 0 {
				nv.Mismatch = mm
				c.Warn(key, "  the name of '%s' does not match its content (%s): the real content is used", short(r.Title, 50), strings.Join(mm, "; "))
			}
			c.DB.SetReleaseInfo(key, r.GUID, nv, 2)
			keep[i].view, keep[i].row.Probed = nv, 2
			share()
			var tl []string
			for _, t := range nv.Audio {
				have[langs.Norm(t.Lang)] = true
				tl = append(tl, t.Lang+" "+t.Cls)
			}
			c.Logf(key, "  %s really has: %s", short(r.Title, 70), strings.Join(tl, ", "))
		}
	}
	// The best sound: versions that could bring something better are measured one by one until the top of the list is there.
	if !namesOnly && cur != nil && huntEnabled(cfg) {
		versions := func() []huntVersion {
			vs := make([]huntVersion, len(keep))
			for i, k := range keep {
				vs[i] = huntVersion{k.r, k.view.Audio, measuredLevel(k.row.Probed, k.view)}
			}
			return vs
		}
		useless := 0
		for n := 1; n <= huntMax && useless < huntUseless; n++ {
			vs := versions()
			order := huntOrder(cur.Audio, vs, P, orig) // again after each one: what was found changes what is missing
			if len(order) == 0 {
				break
			}
			if mx := config.Float(cfg, "download.cache_max_gb"); mx != 0 && c.CacheGB(key) >= mx {
				c.Warn(key, "Kept-versions limit reached (%v GB): not measuring more versions", mx)
				break
			}
			i := order[0]
			r, row, view := keep[i].r, keep[i].row, keep[i].view
			c.Step(key, huntNote(n), 0)
			known, t0 := knownSound(cur.Audio, vs), time.Now()
			nv, err := c.measure(key, item, row)
			if AsAway(err) {
				return nil, err
			}
			c.DB.AddTiming("dl:measure", time.Since(t0).Seconds())
			if err != nil {
				if AsNoSpace(err) {
					c.Warn(key, "The download drive is full: the other versions are judged by their names")
					break
				}
				c.Warn(key, "  could not measure '%s': %v", short(r.Title, 50), err)
				keep[i].row.Probed = 2 // not tried again in this search
				if !AsFetchWait(err) {
					c.DB.SetReleaseInfo(key, r.GUID, view, 2)
				}
				continue
			}
			if mm := releases.Mismatch(view, nv); len(mm) > 0 {
				nv.Mismatch = mm
				c.Warn(key, "  the name of '%s' does not match its content (%s): the real content is used", short(r.Title, 50), strings.Join(mm, "; "))
			}
			c.DB.SetReleaseInfo(key, r.GUID, nv, 2)
			keep[i].view, keep[i].row.Probed = nv, 2
			share()
			var tl []string
			for _, t := range nv.Audio {
				tl = append(tl, t.Lang+" "+t.Cls)
			}
			if useless++; taughtSomething(known, nv.Audio, wantedLanguages(P, orig)) {
				useless = 0
			}
			c.Logf(key, "  %s really has: %s", short(r.Title, 70), strings.Join(tl, ", "))
		}
	}
	var out []*Cand
	var refused []string
	stays := onePerMeasuredRelease(twins())
	// "only add the sound and the languages": the picture is replaced only when it is damaged, or when you ask for it
	ownPicture := config.Bool(cfg, "preferences.video.keep_mine") && !c.Damaged(item) && c.replaceAsked(item) == ""
	for n, k := range keep { // EVERY version found is judged: no cut-off (copies of a measured one count once)
		if !stays[n] {
			continue
		}
		r, view := k.r, k.view
		v := vidOfGuess(view.Video)
		score := float64(r.CFScore)
		ps := penaltySettings(cfg)
		prel := penalties.Release{Title: r.Title, CustomFormats: r.CustomFormats, Score: &score}
		blocked := penalties.VideoBlockReasons(ps, prel, view, fmtScores)
		if ownPicture {
			blocked = append(blocked, "you keep the picture you have")
		}
		dvPending := penalties.DVFallbackPending(ps, prel, fmtScores)
		hdrPending := penalties.HDRPending(ps, prel, view)
		if len(blocked) > 0 {
			refused = append(refused, fmt.Sprintf("%s: %s", short(r.Title, 70), strings.Join(blocked, "; ")))
		}
		cache := view.Cache
		if cache != nil {
			if _, err := os.Stat(cache.Path); err != nil { // someone deleted it: it is only measured, not on disk
				cache = nil
			}
		}
		pen := 0.3
		if r.Protocol == pref {
			pen = 0
		}
		cf := r.CFScore
		if measuredLevel(k.row.Probed, view) < reallyRead && oldCopy(r.Title) {
			view.Audio = []media.AudioTrack{}
		}
		src := &planner.Source{ID: r.GUID, Kind: "release", Title: r.Title, Video: v, Tracks: announcedVFQ(r.Title, k.row.Probed, view.Audio), SizeGB: float64(r.Size) / GB,
			Penalty: pen, Here: cache != nil, VideoBlocked: blocked, CFScore: &cf, DVUnverified: dvPending, HDRUnverified: hdrPending}
		if cur != nil && !r.FullSeason {
			if e := estimateKbps(r.Size, cur.Duration, view.Audio); e != nil {
				src.EstKBPS = *e
			}
		}
		out = append(out, &Cand{S: src, Raw: r, Cache: cache, Cached: cache != nil})
	}
	if len(refused) > 0 {
		c.Logf(key, "%d versions refused as VIDEO (their sound can still be used): penalised by your profile or a fake 4K", len(refused))
		for _, t := range refused[:min(8, len(refused))] {
			c.Log(key, "  "+t)
		}
	}
	return out, nil
}

// announcedVFQ marks the Québec track of a version, and adds the one its name announces beside another language
// ("MULTi VFQ") when the file was not read yet: it is read before it is used, like any guess.
func announcedVFQ(name string, probed int, tracks []media.AudioTrack) []media.AudioTrack {
	out := media.MarkFrench(name, tracks)
	if probed > 0 || !media.NameSaysVFQ(name) {
		return out
	}
	for _, t := range out {
		if t.Lang == "fra" {
			return out
		}
	}
	return append(out, media.AudioTrack{Ordinal: len(out), Index: -1, Codec: "ac3", Cls: "ac3", Channels: 6, Lang: "fra", Title: "VFQ",
		Features: media.FeaturesOf("ac3")})
}

// curiosityMax is only a safety stop for the search of a missing language (it is not meant to be reached).
const curiosityMax = 40

// curiosityPer: how many versions of each class are measured at most. A name that says the language is worth insisting; a
// MULTI much less, and a name that says nothing hardly ever holds a second language.
var curiosityPer = map[int]int{0: curiosityMax, 1: 8, 2: 2}

var reMultiWord = regexp.MustCompile(`(?i)\b(multi|dual)\b`)

// curiosityClass says how likely a version is to carry a missing language: 0 its name says so, 1 it is MULTI, 2 nothing
// is known of its sound; -1 when it is not worth measuring for that.
func curiosityClass(r Rel, view releases.View, orig string, need []string) int {
	switch {
	case planner.IsDiscName(r.Title):
		return -1 // the folders of a disc: refused by SABnzbd or impossible to read as one film
	case HasNeededLanguage(r, orig, need):
		if reMultiWord.MatchString(r.Title) {
			return 1
		}
		return 0
	case len(view.Audio) == 0 && !view.Multi:
		return 2
	}
	return -1
}

func penaltySettings(cfg config.Map) penalties.Settings {
	v := config.At(cfg, "search.avoid_penalized_video")
	f := config.At(cfg, "search.avoid_fake_4k")
	dv := config.At(cfg, "search.check_dv_fallback")
	var zero []string
	if l, ok := config.At(cfg, "after.zero_formats").([]any); ok {
		for _, x := range l {
			if s, ok := x.(string); ok && strings.TrimSpace(s) != "" {
				zero = append(zero, strings.TrimSpace(s))
			}
		}
	}
	return penalties.Settings{Zero: zero, AvoidPenalizedVideo: v == nil || v == true, PenaltyBlockAt: config.Int(cfg, "search.penalty_block_at"),
		AvoidFake4K: f == nil || f == true, DVFallbackCheck: dv == nil || dv == true}
}

// formatScores is {custom format name: score} of a quality profile: from the local copy, else from Radarr/Sonarr.
func (c *Ctx) formatScores(a interface {
	ProfileFormatScores(int) (map[string]int, error)
}, app string, profileID int) map[string]int {
	if profileID == 0 {
		return map[string]int{}
	}
	if c.Scoring != nil {
		if m := c.Scoring.FormatScoresOf(app, profileID); len(m) > 0 {
			return m
		}
	}
	m, err := a.ProfileFormatScores(profileID)
	if err != nil {
		return map[string]int{}
	}
	return m
}

// Gain is one line of "what would be gained".
type Gain struct {
	K string `json:"k"`
	T string `json:"t"`
}

// Seen is one kind of video seen among the versions found.
type Seen struct {
	Codec string `json:"codec"`
	Res   string `json:"res"`
	HDR   string `json:"hdr"`
	N     int    `json:"n"`
	Kbps  int    `json:"kbps"`
	Now   bool   `json:"now"`
}

// Available is what would be gained for a file, in a few typed lines (shown in the library and kept in the database).
type Available struct {
	Text        string           `json:"text"`
	Gains       []Gain           `json:"gains"`
	Seen        []Seen           `json:"seen"`
	Releases    int              `json:"releases"`
	TS          float64          `json:"ts"`
	ToTitle     string           `json:"to_title"`
	ToVideo     map[string]any   `json:"to_video"`
	ToAudio     []map[string]any `json:"to_audio"`
	EstSizeGB   float64          `json:"est_size_gb"`
	NFound      int              `json:"n_found"`
	ScoreNew    float64          `json:"score_new"`
	ScoreCur    float64          `json:"score_cur"`
	ArrScore    *int             `json:"arr_score"`
	ArrScoreCur *int             `json:"arr_score_cur"`
}

// AvailableSummary: what would be gained for this file.
func AvailableSummary(cur *planner.Source, plan *planner.Combo, cands []*Cand, nReleases int) Available {
	V := cur
	if c := findCand(cands, plan.VideoSource); c != nil {
		V = c.S
	}
	cv, nv := cur.Video, V.Video
	var gains []Gain
	for _, f := range []struct{ field, label, c, n string }{
		{"edition", "cut", cv.Edition, nv.Edition}, {"res", "resolution", cv.Res, nv.Res}, {"hdr", "HDR", cv.HDR, nv.HDR}, {"codec", "codec", cv.Codec, nv.Codec}} {
		if f.n != "" && f.n != f.c {
			from := f.c
			if from == "" {
				from = "?"
			}
			gains = append(gains, Gain{"video", fmt.Sprintf("%s: %s -> %s", f.label, from, f.n)})
		}
	}
	pretty := func(c string) string {
		if p, ok := media.Pretty[c]; ok {
			return p
		}
		return c
	}
	have := map[[2]string]bool{}
	langsHave := map[string]bool{}
	for _, t := range cur.Tracks {
		have[[2]string{t.Lang, t.Cls}] = true
		langsHave[t.Lang] = true
	}
	for _, a := range plan.FinalAudio {
		switch {
		case langsHave[a.Lang] && !have[[2]string{a.Lang, a.Cls}]:
			t := "+ " + a.Lang + " " + pretty(a.Cls)
			if media.Lossless[a.Cls] {
				t += " (lossless)"
			}
			gains = append(gains, Gain{"audio", t})
		case !langsHave[a.Lang] && a.Lang != "" && a.Lang != "und":
			gains = append(gains, Gain{"lang", fmt.Sprintf("+ language %s (%s)", a.Lang, pretty(a.Cls))})
		}
	}
	curBest := 0
	for _, t := range cur.Tracks {
		curBest = max(curBest, planner.ClassRank[t.Cls])
	}
	bestCls := "" // the best kind of sound of the result
	for _, a := range plan.FinalAudio {
		if bestCls == "" || planner.ClassRank[a.Cls] > planner.ClassRank[bestCls] {
			bestCls = a.Cls
		}
	}
	anyAudio := false
	for _, g := range gains {
		anyAudio = anyAudio || g.K == "audio"
	}
	if planner.ClassRank[bestCls] > curBest && !anyAudio {
		gains = append(gains, Gain{"audio", "better audio: " + pretty(bestCls)})
	}
	sc, sc0 := plan.ArrScore, plan.ArrScoreCur
	if sc != nil && sc0 != nil && *sc != *sc0 {
		gains = append(gains, Gain{"score", fmt.Sprintf("score %d -> %d", *sc0, *sc)})
	}
	seen := map[[3]string]*Seen{}
	var order [][3]string
	all := []*planner.Source{cur}
	for _, c := range cands {
		all = append(all, c.S)
	}
	for _, s := range all {
		v := s.Video
		k := [3]string{or(v.Codec, "?"), or(v.Res, "?"), or(v.HDR, "sdr")}
		e := seen[k]
		if e == nil {
			e = &Seen{Codec: k[0], Res: k[1], HDR: k[2]}
			seen[k] = e
			order = append(order, k)
		}
		if s != cur {
			e.N++
		}
		e.Now = e.Now || s == cur
		e.Kbps = max(e.Kbps, v.KBPS)
	}
	var seenList []Seen
	for _, k := range order {
		seenList = append(seenList, *seen[k])
	}
	sort.SliceStable(seenList, func(i, j int) bool {
		if seenList[i].N != seenList[j].N {
			return seenList[i].N > seenList[j].N
		}
		return seenList[i].Codec < seenList[j].Codec
	})
	if len(seenList) > 10 {
		seenList = seenList[:10]
	}
	var texts []string
	for _, g := range gains {
		texts = append(texts, g.T)
	}
	text := strings.Join(texts, "; ")
	if text == "" {
		text = "a better combination of tracks"
	}
	toAudio := []map[string]any{}
	for _, a := range plan.FinalAudio {
		toAudio = append(toAudio, map[string]any{"lang": a.Lang, "cls": a.Cls, "channels": a.Channels, "bitrate": a.Bitrate,
			"new": !have[[2]string{a.Lang, a.Cls}]})
	}
	if gains == nil {
		gains = []Gain{}
	}
	return Available{Text: text, Gains: gains, Seen: seenList, Releases: nReleases, TS: Now(), ToTitle: V.Title,
		ToVideo: map[string]any{"codec": nv.Codec, "res": nv.Res, "hdr": nv.HDR, "edition": nv.Edition, "kbps": nv.KBPS},
		ToAudio: toAudio, EstSizeGB: plan.EstSizeGB, NFound: nReleases, ScoreNew: plan.ScoreNew, ScoreCur: plan.ScoreCur,
		ArrScore: sc, ArrScoreCur: sc0}
}

func or(s, d string) string {
	if s == "" {
		return d
	}
	return s
}
