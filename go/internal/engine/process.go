//go:build cgo

package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/langs"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/planner"
	"github.com/flipou83/audiograft/internal/releases"
	"github.com/flipou83/audiograft/internal/titles"
)

// libraryAway: not one of the files of the same library kept in other folders can be reached either. Each folder counts
// once: the files of one deleted folder must not look like a whole library that is gone.
func (c *Ctx) libraryAway(cfg config.Map, item Item) bool {
	seen := map[string]bool{filepath.Dir(item.Path): true}
	n := 0
	for _, o := range c.DB.ListItems() {
		if o.App != item.App || o.Path == "" || seen[filepath.Dir(o.Path)] {
			continue
		}
		seen[filepath.Dir(o.Path)] = true
		if _, e := os.Stat(LocalPath(cfg, o.Path, "arr")); e == nil {
			return false
		}
		if n++; n == 20 {
			break
		}
	}
	return n >= 3
}

// PlanTrack is one audio track lent by a donor.
type PlanTrack struct {
	Ordinal int     `json:"ordinal"`
	DelayMS float64 `json:"delay_ms"`
	Scale   *[2]int `json:"scale"`
	Lang    string  `json:"lang"`
	Cls     string  `json:"cls"`
	Name    string  `json:"name"`
}

// PlanDonor is a file that lends tracks, with how its sound was checked.
type PlanDonor struct {
	ID     string      `json:"id"`
	Path   string      `json:"path"`
	Tracks []PlanTrack `json:"tracks"`
	Ref    [2]int      `json:"ref"`
	Sync   SyncResult  `json:"sync"`
}

// PlanSource says what a release gave (kept in the long-term memory).
type PlanSource struct {
	GUID     string   `json:"guid"`
	Release  string   `json:"release"`
	Indexer  string   `json:"indexer"`
	Protocol string   `json:"protocol"`
	SizeGB   float64  `json:"size_gb"`
	Gives    []string `json:"gives"`
}

// PlanDownload is a download that must be removed when the work ends.
type PlanDownload struct {
	GUID   string `json:"guid"`
	Handle Handle `json:"handle"`
}

// StoredPlan is the plan written in the item (what will be built once approved).
type StoredPlan struct {
	Base struct {
		ID   string `json:"id"`
		Path string `json:"path"`
	} `json:"base"`
	Keep        []int               `json:"keep"`
	Donors      []PlanDonor         `json:"donors"`
	Sources     []PlanSource        `json:"sources"`
	Downloads   []PlanDownload      `json:"downloads"`
	TargetSize  int64               `json:"target_size"`
	TargetMTime float64             `json:"target_mtime"`
	Explain     []string            `json:"explain"`
	Parts       []PlanPart          `json:"parts,omitempty"` // the same thing, for the page
	ScoreNew    float64             `json:"score_new"`
	ScoreCur    float64             `json:"score_cur"`
	Order       []planner.OrderItem `json:"order"`
	ArrScore    *int                `json:"arr_score"`
	ArrScoreCur *int                `json:"arr_score_cur"`
	NewTitle    string              `json:"new_title"`
	Subs        *PlanSubs           `json:"subs,omitempty"`
	Signs       []PlanSigns         `json:"signs,omitempty"` // the lines a dub does not translate, from the other versions
	Whole       *WholeFilm          `json:"whole,omitempty"` // your file runs unlike all the others: see oddfile.go
	// CleanOnly: nothing is added, the file only loses what is not wanted (see care.go). Was is the state it goes back to.
	CleanOnly bool   `json:"clean_only,omitempty"`
	Was       string `json:"was,omitempty"`
	Lighter   bool   `json:"lighter,omitempty"` // it replaces a picture over the limit: its score may be lower
	Doubt     bool   `json:"-"`                 // damage was met while assembling: the whole film is read before it replaces anything
}

// Real is a version that was downloaded and measured.
type Real struct {
	Path   string
	Handle Handle
	MI     *media.Info
	Src    *planner.Source
	// OrdMap: when only the sound of a version was kept, where each original audio track number went (old -> new)
	OrdMap map[int]int
	InStep map[int]bool // its own dubs already compared with its picture
}

// EffectivePrefs is your menu adjusted for THIS movie/series: its own Radarr/Sonarr quality profile decides the allowed
// resolutions and (when the bitrate window was left at 0 = automatic) the size limit.
func (c *Ctx) EffectivePrefs(item Item) planner.Prefs {
	cfg := c.Config()
	var P planner.Prefs
	b, _ := json.Marshal(config.At(cfg, "preferences"))
	_ = json.Unmarshal(b, &P)
	P.Tidy() // typed by hand, on a phone most of the time: "Fr", "H.265", "4K"
	P.Audio.DropOtherLanguages = config.At(cfg, "preferences.audio.keep_other_languages") != true
	P.Video.VideoFirst = config.At(cfg, "preferences.video.video_first") != false // on unless you turn it off
	P.Audio.AnySound = config.At(cfg, "preferences.audio.any_sound") != false     // a missing language is added even in ordinary sound
	P.Audio.KeepBetterVFF = config.At(cfg, "preferences.audio.keep_better_vff") != false
	P.Audio.PreferVFQ = config.At(cfg, "preferences.audio.prefer_vfq") != false // "only the VFQ when it exists"
	flowPrefs(c.flowFor(item).Audio, &P)
	if c.isMissing(item) {
		absentPrefs(cfg, &P)
	}
	if v := config.At(cfg, "preferences.follow_arr_profile"); (v != nil && v != true) || item.ProfileID == 0 {
		return P
	}
	s, err := c.ProfileSummary(item.App, item.ProfileID)
	if err != nil || s == nil {
		return P
	}
	V := &P.Video
	if len(s.Resolutions) > 0 && len(V.ResolutionOrder) == 0 { // your own list always wins
		V.ResolutionOrder = s.Resolutions
	}
	if V.MaxMbps == 0 && s.MaxKbps != 0 { // 0 = automatic: use the profile's limit
		V.MaxKbps = s.MaxKbps
	}
	if V.MinMbps == 0 && s.MinKbps != 0 {
		V.MinKbps = s.MinKbps
	}
	return P
}

// RecordDecision keeps the reasoning (shown under the result on the card) and writes it to the file's log.
func (c *Ctx) RecordDecision(key string, trace []string) {
	b, _ := json.Marshal(trace)
	c.DB.UpdateItem(key, F{"decision": string(b)})
	for _, l := range trace {
		c.Log(key, "decision: "+l)
	}
}

func nameOf(sid string, cands []*Cand) string {
	if sid == "existing" {
		return "your current file"
	}
	if x := findCand(cands, sid); x != nil {
		return short(x.S.Title, 60)
	}
	return sid
}

func videoCaps(caps map[string]CapInfo) map[string]int {
	if len(caps) == 0 {
		return nil
	}
	out := map[string]int{}
	for r, c := range caps {
		out[r] = int(c.Ref)
	}
	return out
}

func (c *Ctx) planOpts(item Item, cfg config.Map, scorer planner.Scorer, weight float64, caps map[string]CapInfo, minScore *int, trace *[]string) planner.Options {
	o := planner.Options{VideoCaps: videoCaps(caps), MinScore: minScore, Trace: trace,
		NoRemux:    func() bool { v := config.At(cfg, "preferences.video.no_remux"); return v == nil || v == true }(),
		NoLower:    func() bool { v := config.At(cfg, "after.require_score_not_lower"); return v == nil || v == true }(),
		CurrentBad: c.Damaged(item), NoFile: c.unreadable(item), SoundOK: c.replaceAsked(item) == whyUpscale, Lightest: true}
	if c.isMissing(item) {
		o.MustSpeak, o.OneIsEnough = absentLanguages(cfg, c.EffectivePrefs(item), item.OrigLang)
		if config.At(cfg, "seek.own_low") != false { // better than nothing, whatever the application thinks of it
			o.MinScore = nil
		}
	}
	if scorer != nil {
		o.Scorer, o.ArrWeight = scorer, weight
	}
	return o
}

// ProcessItem is the search for one file (the heart of Audiograft).
//
//  1. Read the release NAMES only (like Radarr/Sonarr). If nothing could be better, stop: nothing is downloaded.
//  2. Otherwise, repeatedly: ask the planner for the best combination of video + audio among ALL versions seen; download
//     the versions it needs and does not have yet (measuring them for real); re-plan with the real content.
//  3. When the plan only needs files already downloaded, align the sound, store the plan, and either wait for your
//     approval or build it at once (automatic mode).
//
// Any exit (done, nothing better, error) removes what was downloaded.
func (c *Ctx) ProcessItem(key string) error {
	defer c.releaseDownloads(key)
	return c.searchFile(key, false)
}

// PrepareItem is the first part of ProcessItem on its own: read the release names, work out whether something better
// exists, and write it all down. Nothing is downloaded. A file with an upgrade becomes 'ready' and waits for a download
// slot; the others are finished here ("nothing better").
func (c *Ctx) PrepareItem(key string) error {
	defer c.releaseDownloads(key)
	return c.searchFile(key, true)
}

// loadStoredReleases puts the releases written down by an earlier search back in the short-term memory.
func (c *Ctx) loadStoredReleases(key string) bool {
	var rels []Rel
	for _, r := range c.DB.ListReleases(key) {
		var x Rel
		if json.Unmarshal([]byte(r.Raw), &x) == nil && x.GUID != "" {
			rels = append(rels, x)
		}
	}
	if len(rels) == 0 {
		return false
	}
	c.RelCache.Set(key, rels)
	return true
}

func roundTo(x float64, n int) float64 { return pyRound(x, n) }

// dlOverview is what the current plan needs to download, for the page ("version 2 of 3"): one entry per release to look
// inside (your current file is never listed), in the order they are downloaded, with what each one brings and its state.
func dlOverview(plan *planner.Combo, cands []*Cand, real map[string]*Real, running string) []*DlItem {
	ids := []string{}
	add := func(g string) {
		if g == "existing" {
			return
		}
		for _, x := range ids {
			if x == g {
				return
			}
		}
		ids = append(ids, g)
	}
	add(plan.VideoSource)
	for _, d := range plan.Donors {
		add(d.Source)
	}
	var out []*DlItem
	for _, g := range ids {
		cd := findCand(cands, g)
		if cd == nil {
			continue
		}
		var gives []map[string]any
		if g == plan.VideoSource {
			gives = append(gives, map[string]any{"video": cd.S.Video})
		}
		for _, d := range plan.Donors {
			if d.Source != g {
				continue
			}
			for _, o := range d.Tracks {
				if o >= 0 && o < len(cd.S.Tracks) {
					t := cd.S.Tracks[o]
					gives = append(gives, map[string]any{"audio": map[string]any{"lang": t.Lang, "cls": t.Cls, "ch": t.Channels}})
				}
			}
		}
		it := &DlItem{GUID: g, Title: short(cd.S.Title, 90), GB: roundTo(cd.S.SizeGB, 1), Proto: cd.Raw.Protocol, Gives: gives, State: "wait"}
		if real[g] != nil {
			it.State, it.Pct = "done", 100
		} else if strings.Contains("\x00"+running+"\x00", "\x00"+g+"\x00") {
			it.State = "run"
		}
		out = append(out, it)
	}
	return out
}

// rememberDlFail keeps a version that failed on the page (what it was meant to bring, and why it failed).
func (c *Ctx) rememberDlFail(key string, plan *planner.Combo, cands []*Cand, g, why string) {
	for _, i := range dlOverview(plan, cands, map[string]*Real{}, "") {
		if i.GUID != g {
			continue
		}
		i.State, i.Err, i.Pct = "fail", short(why, 160), 0
		c.mu.Lock()
		if c.dlfail == nil {
			c.dlfail = map[string][]*DlItem{}
		}
		c.dlfail[key] = append(c.dlfail[key], i)
		c.mu.Unlock()
	}
}

func (c *Ctx) publishDl(key string, plan *planner.Combo, cands []*Cand, real map[string]*Real, running string) {
	items := dlOverview(plan, cands, real, running)
	c.mu.Lock()
	for _, f := range c.dlfail[key] { // what failed stays listed, in red
		dup := false
		for _, i := range items {
			if i.GUID == f.GUID {
				dup = true
				i.State, i.Err = "fail", f.Err
			}
		}
		if !dup {
			items = append(items, f)
		}
	}
	c.mu.Unlock()
	o := &DlOverview{Items: items}
	for _, i := range items {
		if i.State == "fail" { // another version replaces it: it is no download to wait for
			continue
		}
		o.Total++
		if i.State == "done" {
			o.Done++
		}
		o.GB += i.GB
	}
	o.GB = roundTo(o.GB, 1)
	c.setDlPlan(key, o)
}

func (c *Ctx) dlPct(key, guid string, pct float64, step, phase string, eta *int, speed *float64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ov := c.dlplan[key]
	if ov == nil {
		return
	}
	for _, i := range ov.Items {
		if i.GUID == guid {
			i.Pct = roundTo(pct, 1)
			if i.Phase != phase {
				i.Since = Now() // when this step began (shown while unpacking: no ETA there)
			}
			i.Step, i.Sub, _ = strings.Cut(step, "|")
			i.Phase, i.ETA, i.Speed = phase, eta, speed
		}
	}
}

func givesText(plan *planner.Combo, cands []*Cand, g string) string {
	var parts []string
	if g == plan.VideoSource {
		parts = append(parts, "the video")
	}
	var tr []media.AudioTrack
	if x := findCand(cands, g); x != nil {
		tr = x.S.Tracks
	}
	for _, d := range plan.Donors {
		if d.Source == g {
			for _, o := range d.Tracks {
				if o >= 0 && o < len(tr) {
					parts = append(parts, tr[o].Label())
				}
			}
		}
	}
	return or(strings.Join(parts, ", "), "its content")
}

// Pace is the download speed and time left, measured from the percentages seen (the same way for SABnzbd and
// qBittorrent). Only the last 90 seconds count, so the estimate follows the real speed. Unpacking has no estimate.
type Pace struct {
	pts    []struct{ t, p float64 }
	window float64 // seconds looked back (0 = paceWindow)
}

const (
	paceWindow    = 90.0
	torrentWindow = 900.0 // a torrent comes in gusts: its time left would jump all the time
)

// Add records one reading.
func (p *Pace) Add(pct float64, now float64) {
	if now == 0 {
		now = Now()
	}
	p.pts = append(p.pts, struct{ t, p float64 }{now, pct})
	kept, window := p.pts[:0], p.window
	if window == 0 {
		window = paceWindow
	}
	for _, x := range p.pts {
		if now-x.t <= window {
			kept = append(kept, x)
		}
	}
	p.pts = kept
}

func (p *Pace) rate() float64 {
	if len(p.pts) < 2 {
		return 0
	}
	a, b := p.pts[0], p.pts[len(p.pts)-1]
	if b.t-a.t < 5 || b.p <= a.p {
		return 0
	}
	return (b.p - a.p) / (b.t - a.t)
}

// ETA is the seconds left, or nil.
func (p *Pace) ETA(pct float64) *int {
	r := p.rate()
	if r == 0 {
		return nil
	}
	v := max(0, int((100-pct)/r))
	return &v
}

// Speed is MB per second, or nil.
func (p *Pace) Speed(sizeGB float64) *float64 {
	r := p.rate()
	if r == 0 {
		return nil
	}
	v := pyRound(sizeGB*1024*r/100, 1)
	return &v
}

var probeSem = make(chan struct{}, 2)

// remember writes in the release database what a version really contains.
func (c *Ctx) remember(key string, cd *Cand, mi *media.Info) {
	for _, r := range c.DB.ListReleases(key) {
		if r.Guid == cd.S.ID {
			c.DB.SetReleaseInfo(key, cd.S.ID, applyFull(viewOf(r), mi), 2)
			return
		}
	}
}

// downloadSource downloads one release completely (or reuses the copy kept while this file is worked on, or the download
// already under way before a restart) and measures its real content.
func (c *Ctx) downloadSource(key string, item Item, cd *Cand, cur *media.Info, onPct func(pct float64, txt, phase string, eta *int, speed *float64)) (*Real, error) {
	rl, err := c.downloadSourceNow(key, item, cd, cur, onPct)
	if rl != nil {
		c.filmFile(key, rl.Path)
	}
	return rl, err
}

func (c *Ctx) downloadSourceNow(key string, item Item, cd *Cand, cur *media.Info, onPct func(pct float64, txt, phase string, eta *int, speed *float64)) (rl *Real, err error) {
	cfg := c.Config()
	if cd.Cache != nil {
		if _, e := os.Stat(cd.Cache.Path); e == nil {
			c.Log(key, fmt.Sprintf("Using the copy already downloaded: '%s'", short(cd.S.Title, 70)))
			mi, e := media.Probe(cd.Cache.Path, media.Options{MediaInfo: true, ScanFrames: true, Exact: true})
			if e == nil {
				c.applyHeard(cd.Cache.Path, mi)
				src := SourceFromMedia(cd.S.ID, "release", cd.S.Title, mi)
				src.Penalty, src.CFScore, src.VideoBlocked = cd.S.Penalty, cd.S.CFScore, cd.S.VideoBlocked
				c.confirmDVFallback(key, cd, src, mi)
				var h Handle
				_ = json.Unmarshal(cd.Cache.Handle, &h)
				c.holdDownload(key, h)
				return &Real{Path: cd.Cache.Path, Handle: h, MI: mi, Src: src}, nil
			}
			// the copy vanished or is damaged (cleaned by another job, a moved folder): it is simply downloaded again
			c.Log(key, fmt.Sprintf("The copy already downloaded cannot be read any more (%s): downloading it again", short(e.Error(), 120)))
		}
	}
	pace := &Pace{}
	if cd.Raw.Protocol == "torrent" {
		pace.window = torrentWindow
	}
	// where the time goes: each phase of the download (queued, download, unpacking) is timed
	var tPhase string
	var tStart time.Time
	tick := func(ph string) {
		if ph != tPhase {
			if tPhase != "" {
				c.DB.AddTiming("dl:"+tPhase, time.Since(tStart).Seconds())
				c.DB.AddStage(key, "dl:"+tPhase, time.Since(tStart).Seconds()) // shown on the file's card
			}
			tPhase, tStart = ph, time.Now()
		}
	}
	defer tick("")
	if c.Worker != nil {
		defer c.Worker.SetPost(key, false)
	}
	progress := func(pct float64, txt string) {
		phase := PhaseOf(txt)
		tick(phase)
		if c.Worker != nil {
			c.Worker.SetPost(key, phase == "post")
		}
		var eta *int
		var speed *float64
		if phase == "download" {
			pace.Add(pct, 0)
			eta, speed = pace.ETA(pct), pace.Speed(cd.S.SizeGB)
		}
		base, _, _ := strings.Cut(txt, "|") // "Unpacking / repairing|repair": the text after | is for the page only
		c.Step(key, fmt.Sprintf("%s (%s)", base, short(cd.S.Title, 40)), pct)
		if onPct != nil {
			onPct(pct, txt, phase, eta, speed)
		}
	}
	stall := time.Duration(config.Int(cfg, "download.stall_minutes")) * time.Minute
	longest := time.Duration(config.Float(cfg, "download.max_hours")*3600) * time.Second
	var p string
	var handle Handle
	gotP := false
	// a download removed when work is cancelled or the wait fails
	wait := func(h Handle, why string) (string, error) {
		defer func() {
			if r := recover(); r != nil {
				if IsCancelled(r) {
					c.DeleteDownloads([]Handle{h}, "you cancelled / restarted this file")
				}
				panic(r)
			}
		}()
		return c.WaitDone(h, item, progress, stall, longest)
	}
	// torrents have their own line: the place is held only while the torrent downloads
	release := func() {}
	defer func() { release() }()
	line := func(torrent, force bool) {
		done := func() {}
		if c.Worker != nil {
			done = c.Worker.Downloading(key, torrent)
		}
		slot := func() {}
		release = func() { slot(); done(); release = func() {} }
		if torrent {
			slot = c.takeTorrentSlot(key, cd.S.SizeGB, force, func() {
				progress(0, StepTorrentQueued)
				c.TouchStep(key) // waiting for a place is not being stuck
			})
		}
	}
	// its qBittorrent is cut off from the Internet for hours: the same version is taken again by the other one
	elsewhere := func(h Handle, e error) (*Real, error) {
		c.Log(key, fmt.Sprintf("'%s': %v, another torrent program takes it over", short(cd.S.Title, 60), e))
		if c.handOver(h) { // picked up there with what it had
			release()
			return c.downloadSource(key, item, cd, cur, onPct)
		}
		c.letGo(h, "taken over by another torrent program: "+e.Error())
		again := *cd
		again.Raw.notIn = h.Client
		release()
		return c.downloadSource(key, item, &again, cur, onPct)
	}
	cut := (*cutOff)(nil)
	// 1) after a restart the download may already be under way (or finished): pick it up instead of starting again
	if old := c.Reattach(item, cd.S.ID); old != nil {
		line(isTorrent(old.Client), true)
		c.Log(key, fmt.Sprintf("Picking up the download that was already under way: '%s'", short(cd.S.Title, 70)))
		c.holdDownload(key, *old) // the cleanup must not take it while it is waited for
		path, e := wait(*old, "")
		switch {
		case e == nil:
			p, handle, gotP = path, *old, true
		case AsAway(e):
			return nil, e
		case errors.As(e, &cut):
			return elsewhere(*old, e)
		case AsTooSlow(e): // not worth waiting for: drop it, the planner uses other versions
			c.DeleteDownloads([]Handle{*old}, "too slow: "+e.Error())
			return nil, &Skip{Msg: e.Error()}
		default:
			c.Warn(key, "The earlier download could not be used (%v): starting it again", e)
			c.DeleteDownloads([]Handle{*old}, "earlier download unusable: "+e.Error())
		}
		release()
	}
	// 2) otherwise start a new one (after making sure the drive has room for it)
	if !gotP {
		c.Log(key, fmt.Sprintf("Downloading '%s' (%.1f GB, %s)", short(cd.S.Title, 70), cd.S.SizeGB, cd.Raw.Protocol))
		tag := fmt.Sprintf("audiograft-%s-%d", key, time.Now().Unix())
		line(cd.Raw.Protocol == "torrent", false) // first its turn, then the room on the drive (checked at the last moment)
		if e := c.EnsureSpace(cd.Raw, func() { c.evictCache(key) }, func() { c.Sweep(false, true, false) }, func(t string) { c.Step(key, t, 0) }, 30*time.Minute); e != nil {
			return nil, &Skip{Msg: e.Error(), Space: true}
		}
		h, e := c.StartDownload(cd.Raw, item, cd.S.Title, tag, cd.S.ID)
		if e != nil {
			if h.ID != "" {
				c.DeleteDownloads([]Handle{h}, "could not finish starting: "+e.Error())
			}
			if errors.Is(e, errNoTorrentClient) {
				return nil, &Away{c.LoaderName(append(c.takers(true), torrentMain)[0]), e.Error()}
			}
			if AsAway(e) || errors.Is(e, errPackInUse) {
				return nil, e // not this release's fault: the file is tried again later
			}
			if AsFetchWait(e) { // a torrent the site does not give for now
				if away := c.prowlarrAway(cd.Raw); away != nil {
					return nil, away
				}
				c.CoolIndexer(cd.Raw.Indexer)
				return nil, &Skip{Msg: e.Error(), Later: true}
			}
			return nil, skipf("could not start the download: %v", e)
		}
		c.holdDownload(key, h)
		path, e := wait(h, "")
		if AsAway(e) {
			return nil, e // the download goes on without us: it is picked up again later
		}
		if errors.As(e, &cut) {
			return elsewhere(h, e)
		}
		if e != nil {
			if AsFetchWait(e) {
				if away := c.prowlarrAway(cd.Raw); away != nil { // the link goes through Prowlarr, which is stopped
					c.DeleteDownloads([]Handle{h}, "Prowlarr could not give the NZB")
					return nil, away
				}
				c.CoolIndexer(cd.Raw.Indexer)
			}
			c.DeleteDownloads([]Handle{h}, "download failed: "+e.Error())
			if dead := (*TooSlow)(nil); errors.As(e, &dead) && dead.Nothing && cd.Raw.notIn == "" && c.otherWorks(h.Client) != "" {
				// not one byte: the peers of this torrent may be reachable through the other client (another VPN, another port)
				c.Log(key, fmt.Sprintf("'%s' received nothing: one try in another torrent program", short(cd.S.Title, 60)))
				again := *cd
				again.Raw.notIn = h.Client
				release()
				return c.downloadSource(key, item, &again, cur, onPct)
			}
			return nil, &Skip{Msg: e.Error(), Later: AsFetchWait(e), Space: AsNoSpace(e)}
		}
		p, handle = path, h
	}
	release() // the download is over: the next torrent may start while this one is examined
	// SABnzbd says "completed" while it may still be moving the file: wait until the file stops growing
	if e := waitStable(p, func(t string) { c.Step(key, t, 100) }); e != nil {
		c.DeleteDownloads([]Handle{handle}, e.Error())
		return nil, skipf("%v", e)
	}
	tick("")
	if c.Worker != nil {
		c.Worker.SetPost(key, false)
	}
	c.Step(key, "Analysing the download", 0)
	probeSem <- struct{}{} // two inspections at a time at most: they use the processor heavily
	tProbe := time.Now()
	mi, e := media.Probe(p, media.Options{MediaInfo: true, ScanFrames: true, Exact: true})
	<-probeSem
	c.DB.AddTiming("dl:analyse", time.Since(tProbe).Seconds())
	if e != nil {
		c.DeleteDownloads([]Handle{handle}, "the download could not be read: "+e.Error())
		return nil, skipf("the download could not be read: %v", e)
	}
	c.hear(key, cd.S.Title, p, mi, append(wantedLanguages(c.EffectivePrefs(item), item.OrigLang), langs.Norm(item.OrigLang)))
	// the downloaded file is the truth: Atmos/DTS:X flags, real tracks, real bitrate
	src := SourceFromMedia(cd.S.ID, "release", cd.S.Title, mi)
	src.Penalty, src.CFScore, src.VideoBlocked = cd.S.Penalty, cd.S.CFScore, cd.S.VideoBlocked
	c.confirmDVFallback(key, cd, src, mi)
	var lb []string
	for _, t := range mi.Audio {
		lb = append(lb, t.Label())
	}
	c.Log(key, "  really contains: "+strings.Join(lb, ", "))
	for _, r := range c.DB.ListReleases(key) { // was its start read before? then it is known now whether it told the truth
		if v := viewOf(r); r.Guid == cd.S.ID && r.Probed == 2 && !v.Video.Exact && v.Video.Source == "probe" && len(v.Audio) > 0 {
			same := tracksText(v.Audio) == tracksText(mi.Audio)
			c.noteLook(func(s *LookStat) {
				if same {
					s.Right++
				} else {
					s.Wrong++
				}
			})
			if !same {
				c.Warn(key, "the start of '%s' had said %s, the whole file has %s", short(cd.S.Title, 60), tracksText(v.Audio), tracksText(mi.Audio))
			}
		}
	}
	c.remember(key, cd, mi)
	return &Real{Path: p, Handle: handle, MI: mi, Src: src}, nil
}

// donorTitle is the name a version is judged by: the release, or your file.
func donorTitle(id, release, curPath string) string {
	if id == "existing" {
		return strings.TrimSuffix(filepath.Base(curPath), filepath.Ext(curPath))
	}
	return release
}

// pickRef chooses the pair of audio tracks (one of the current file, one of the donor) that carry the same sound.
func pickRef(base, donor []media.AudioTrack, orig string) (*media.AudioTrack, *media.AudioTrack) {
	order := []string{orig}
	for _, t := range base {
		order = append(order, t.Lang)
	}
	for _, lg := range order {
		var b, d *media.AudioTrack
		for i := range base {
			if base[i].Lang == lg || (base[i].Lang == "und" && lg == orig) {
				b = &base[i]
				break
			}
		}
		for i := range donor {
			if donor[i].Lang == lg || (donor[i].Lang == "und" && lg == orig) {
				d = &donor[i]
				break
			}
		}
		if b != nil && d != nil {
			return b, d
		}
	}
	if len(base) > 0 && len(donor) > 0 {
		return &base[0], &donor[0]
	}
	return nil, nil
}

// lateInItsFile: a dub may already be out of step inside the file that lends it. The delay of a file is measured on one
// track only (the original language, most of the time); the others are compared with that one, by the music and the noises
// they share. Only a gap found at five places at least, always the same, is believed: ms to add, or 0.
func (c *Ctx) lateInItsFile(key, path string, ref, track int, dur float64) float64 {
	if ref == track {
		return 0
	}
	c.Step(key, "Checking that the dub is in step with the original", 0)
	one := Ratio{1, 1}
	r := c.syncer().Measure(path, ref, path, track, dur, dur, MeasureOpts{MaxShift: 5, TolMS: 40, Ratio: &one, Every: 600, Same: true,
		Progress: c.listening(key, "Checking that the dub is in step with the original", dur)})
	// from just under what the final check accepts: a gap it would refuse must be corrected here
	if !r.OK || len(r.Points) < 5 || absf(r.DelayMS) < min(80, max(30, config.Float(c.Config(), "checks.sync_tolerance_ms")-5)) {
		return 0
	}
	c.Logf(key, "Track %d is out of step with the original inside its own file: corrected by %.0f ms", track+1, r.DelayMS)
	return r.DelayMS
}

// placeOf is the delay (ms) of one sound track that is lent, found by comparing that very track with the one of the film it
// joins, as the check of the finished file does. Only the original language was compared before the assembly: another
// track of the same file could be 30 or 50 ms beside it, and the film was built for hours, then refused ("A Complete
// Unknown", "Air Force One", December 2026). why = the track does not follow the film. ref = the track that was compared.
func (c *Ctx) placeOf(key string, base, lent soundOf, ref int, res SyncResult) (delay float64, why string) {
	if lent.ord == ref {
		return res.DelayMS, ""
	}
	if res.NoVoices == "" {
		const step = "Checking that the sound lines up"
		k := Ratio{1, 1}
		if res.Scale != nil {
			k = Ratio{res.Scale[1], res.Scale[0]}
		}
		cfg := c.Config()
		o := MeasureOpts{MaxShift: absf(res.DelayMS)/1000 + 5, TolMS: config.Float(cfg, "checks.sync_tolerance_ms"), Ratio: &k,
			Every: config.Float(cfg, "checks.sync_every_min") * 60, Same: true, Progress: c.listening(key, step, base.dur)}
		a, b, set := soundID(base), soundID(lent), fmt.Sprintf("|place|%v|%v|%v|%v", o.MaxShift, o.TolMS, o.Every, k)
		r, known := c.syncMemo.Get(a + b + set)
		if !known || a == "" || b == "" {
			c.Step(key, step, 0)
			r = c.syncer().Measure(base.path, base.ord, lent.path, lent.ord, base.dur, base.dur*k.F(), o)
			if a != "" && b != "" {
				c.syncMemo.Set(a+b+set, r)
			}
		}
		switch off := absf(r.DelayMS - res.DelayMS); {
		case r.OK && len(r.Points) >= 5:
			if off < 30 && off+r.MaxResidMS <= o.TolMS { // nobody hears it
				return res.DelayMS, ""
			}
			c.Logf(key, "Track %d is out of step with the original inside its own file: corrected by %.0f ms", lent.ord+1, r.DelayMS-res.DelayMS)
			return r.DelayMS, ""
		case !r.OK && !strings.HasPrefix(r.Reason, "could not align"):
			return res.DelayMS, r.Reason
		}
	}
	return res.DelayMS + c.lateInItsFile(key, lent.path, ref, lent.ord, lent.dur), "" // another language, with little in common
}

// stepLost is how far (ms) a dub is from the original in the file that would give the picture, when three places of the film
// agree on it: its whole length, or from a scene on (a dub made for another cut). 0 = in step, or nobody can tell.
func (c *Ctx) stepLost(key, path string, ref, track int, dur float64) float64 {
	one := Ratio{1, 1}
	c.Step(key, "Checking that the dub is in step with the original", 0)
	r := c.syncer().Measure(path, ref, path, track, dur, dur, MeasureOpts{MaxShift: 5, TolMS: 40, Ratio: &one, Every: 600, Same: true,
		Progress: c.listening(key, "Checking that the dub is in step with the original", dur)})
	for _, a := range r.Points {
		n := 0
		for _, b := range r.Points {
			if absf(a.Offset-b.Offset) < 0.04 {
				n++
			}
		}
		if absf(a.Offset) > 0.15 && n >= 3 { // (less than that is not heard)
			return a.Offset * 1000
		}
	}
	return 0
}

func (c *Ctx) failSrc(key, sid string, cands []*Cand, reason string) {
	if sid == "existing" {
		return
	}
	c.DB.AddAttempt(key, sid, nameOf(sid, cands), "failed", reason)
	if !strings.Contains(reason, "cut short") && !strings.Contains(reason, "cannot be read") { // (this one download may be the damaged one)
		c.failCopies(key, sid, reason)
	}
}

// alignAndPlan checks that every donor's sound lines up with the base file (delay, speed) and turns the chosen combination
// into the stored plan. retry = a version was refused: plan again.
func (c *Ctx) alignAndPlan(key string, item Item, plan *planner.Combo, cur *media.Info, curSrc *planner.Source, cands []*Cand,
	real map[string]*Real, orig, curPath string, whole *WholeFilm) (*StoredPlan, bool, error) {
	plan = renumberForStash(plan, real)
	for _, rl := range real { // from here the planner sees the small file and its own numbers
		rl.OrdMap = nil
	}
	srcPath := func(sid string) string {
		if sid == "existing" {
			return curPath
		}
		return real[sid].Path
	}
	srcMI := func(sid string) *media.Info {
		if sid == "existing" {
			return cur
		}
		return real[sid].MI
	}
	baseID := plan.VideoSource
	baseMI := srcMI(baseID)
	// a file that vanished from the disk is not a version that does not match: it is only fetched again
	gone := false
	for g, rl := range real {
		if _, e := os.Stat(rl.Path); e != nil {
			c.Log(key, fmt.Sprintf("'%s' is no longer on the disk: it is fetched again", nameOf(g, cands)))
			c.Cleanup([]Handle{rl.Handle}, wasStopped)
			delete(real, g)
			if cd := findCand(cands, g); cd != nil {
				cd.Cache = nil
			}
			gone = true
		}
	}
	if gone {
		return nil, true, nil
	}
	refuse := func(victim, why string) { // set a version aside, with its download
		c.Warn(key, "'%s' does not match: %s -> trying another version", nameOf(victim, cands), why)
		c.failSrc(key, victim, cands, why)
		if rl := real[victim]; rl != nil {
			c.Cleanup([]Handle{rl.Handle}, wasRefused)
			delete(real, victim)
		}
	}
	if baseID != "existing" && whole == nil { // first the picture: it must be the same film as the file it replaces
		c.Step(key, "Checking that it is the same film", 0)
		if why := c.sameFilm(cur, curPath, baseMI, srcPath(baseID), orig, item.App == "sonarr"); why != "" {
			refuse(baseID, why)
			return nil, true, nil
		}
		// the sounds that come with it: nothing else compares them with its picture
		rl := real[baseID]
		if ref, _ := pickRef(baseMI.Audio, baseMI.Audio, orig); ref != nil && ref.Lang == orig && rl.Src != nil {
			for _, o := range plan.KeepBase {
				if rl.InStep[o] || o >= len(baseMI.Audio) || baseMI.Audio[o].Lang == orig || planner.IsCommentary(&baseMI.Audio[o]) {
					continue
				}
				if gap := c.stepLost(key, rl.Path, ref.Ordinal, o, baseMI.Duration); gap != 0 {
					c.Warn(key, "The %s sound of '%s' is %.0f ms away from its own picture: it is left out", baseMI.Audio[o].Label(), nameOf(baseID, cands), absf(gap))
					rl.Src.Tracks = slices.DeleteFunc(slices.Clone(rl.Src.Tracks), func(t media.AudioTrack) bool { return t.Ordinal == o })
					return nil, true, nil
				}
				if rl.InStep == nil {
					rl.InStep = map[int]bool{}
				}
				rl.InStep[o] = true // (the plan may be made again: this takes a while)
			}
		}
	}
	var donorsOut []PlanDonor
	for _, d := range plan.Donors {
		dmi := srcMI(d.Source)
		bt, dt := pickRef(baseMI.Audio, dmi.Audio, orig)
		if bt == nil || dt == nil {
			victim := d.Source
			if victim == "existing" || bt == nil && baseID != "existing" { // (your own file cannot be set aside: the plan would come back for ever)
				victim = baseID // the picture that was chosen has no sound at all
			}
			refuse(victim, "no audio track to compare with")
			return nil, true, nil
		}
		c.Step(key, "Checking that the sound lines up", 0)
		res := c.sameSound(soundOf{srcPath(baseID), bt.Ordinal, baseMI.Duration}, soundOf{srcPath(d.Source), dt.Ordinal, dmi.Duration},
			c.listening(key, "Checking that the sound lines up", baseMI.Duration))
		title := nameOf(d.Source, cands)
		if sb, e := json.Marshal(res); e == nil {
			c.DB.AddSync(key, title, res.OK, res.Reason, string(sb))
		}
		if !res.OK {
			c.Warn(key, "'%s' does not match: %s -> trying another version", title, res.Reason)
			victim := d.Source
			if victim == "existing" {
				victim = baseID
			}
			c.failSrc(key, victim, cands, res.Reason)
			if rl := real[victim]; rl != nil {
				c.Cleanup([]Handle{rl.Handle}, wasRefused)
				delete(real, victim)
			}
			return nil, true, nil
		}
		c.Log(key, fmt.Sprintf("'%s' lines up (delay %v ms, %.2f match, %d checkpoints)", title, res.DelayMS, res.Confidence, len(res.Points)))
		var tracks []PlanTrack
		marked := media.MarkFrench(donorTitle(d.Source, title, curPath), dmi.Audio) // the new file must go on saying "VFQ"
		for _, o := range d.Tracks {
			delay, why := c.placeOf(key, soundOf{srcPath(baseID), bt.Ordinal, baseMI.Duration}, soundOf{srcPath(d.Source), o, dmi.Duration}, dt.Ordinal, res)
			if why != "" && slices.Contains(plan.KeepBase, bt.Ordinal) { // the new file would be refused for it once built, hours later
				if rl := real[d.Source]; rl != nil && rl.Src != nil && len(d.Tracks) > 1 {
					c.Warn(key, "The %s sound of '%s' does not follow the film all along (%s): it is left out", dmi.Audio[o].Label(), title, why)
					rl.Src.Tracks = slices.DeleteFunc(slices.Clone(rl.Src.Tracks), func(t media.AudioTrack) bool { return t.Ordinal == o })
					return nil, true, nil
				}
				victim := d.Source
				if victim == "existing" { // your own sound does not follow the picture of another version
					victim = baseID
				}
				refuse(victim, why)
				return nil, true, nil
			}
			tracks = append(tracks, PlanTrack{Ordinal: o, DelayMS: delay, Scale: res.Scale, Lang: marked[o].Lang, Cls: dmi.Audio[o].Cls, Name: strings.TrimSpace(dmi.Audio[o].Label() + " " + marked[o].FrenchVoice())})
		}
		donorsOut = append(donorsOut, PlanDonor{ID: d.Source, Path: srcPath(d.Source), Tracks: tracks, Ref: [2]int{bt.Ordinal, dt.Ordinal}, Sync: res})
	}
	var subs *PlanSubs
	if baseID != "existing" { // when we also change the video source, the base must carry the same film as the old file
		c.Log(key, "Video comes from another version")
		var known *SyncResult
		for i := range donorsOut {
			if donorsOut[i].ID == "existing" {
				known = &donorsOut[i].Sync
			}
		}
		if whole != nil { // the two sounds do not run alike: where the subtitles go is known by the proof
			known = &SyncResult{OK: whole.steady(), Reason: "the two versions do not run alike", DelayMS: roundTo(whole.Stretches[0].Off*1000, 0)}
		}
		subs = c.keepSubs(key, orig, curPath, srcPath(baseID), cur, baseMI, known)
	}
	signs := c.lendSigns(key, srcPath(baseID), curPath, subs, donorsOut)
	keep := plan.KeepBase
	if keep == nil {
		keep = []int{}
	}
	st, err := os.Stat(curPath)
	if err != nil {
		return nil, false, c.vanished(item, err)
	}
	// the plan was made for the file read at the start, hours ago perhaps: Radarr or Tdarr may have replaced it since
	if (cur.Size > 0 && st.Size() != cur.Size) || (cur.ModTime > 0 && absf(float64(st.ModTime().UnixNano())/1e9-cur.ModTime) > 1) {
		return nil, false, skipf("the file changed since the plan was made - search again")
	}
	exp := explainPlan(plan, baseID, baseMI, donorsOut, cands, keep)
	for _, l := range exp {
		c.Log(key, "  "+l)
	}
	var sources []PlanSource
	var gids []string
	for g := range real {
		gids = append(gids, g)
	}
	slices.Sort(gids)
	for _, g := range gids {
		cd := findCand(cands, g)
		if cd == nil {
			continue
		}
		var gives []string
		if baseID == g {
			v := cd.S.Video
			var p []string
			for _, x := range []string{v.Codec, v.Res, v.HDR} {
				if x != "" {
					p = append(p, x)
				}
			}
			gives = append(gives, "video "+strings.Join(p, " "))
		}
		for _, dd := range donorsOut {
			if dd.ID == g {
				for _, t := range dd.Tracks {
					gives = append(gives, fmt.Sprintf("audio %s %s", t.Lang, t.Cls))
				}
			}
		}
		if len(gives) > 0 {
			sources = append(sources, PlanSource{GUID: g, Release: cd.S.Title, Indexer: cd.Raw.Indexer, Protocol: cd.Raw.Protocol,
				SizeGB: roundTo(cd.S.SizeGB, 1), Gives: gives})
		}
	}
	// everything was decided from the file read hours ago, before the download: if Radarr/Sonarr replaced it since, the
	// new one was never looked at and must not be replaced on that basis
	if cur.Size > 0 && cur.ModTime > 0 && (st.Size() != cur.Size || absf(float64(st.ModTime().UnixNano())/1e9-cur.ModTime) > 1) {
		return nil, false, skipf("the file in your library changed during the download - it is looked at again before anything is done")
	}
	sp := &StoredPlan{Lighter: plan.Lighter, Whole: whole, Subs: subs, Signs: signs, Keep: keep, Donors: donorsOut, Sources: sources, TargetSize: st.Size(),
		TargetMTime: float64(st.ModTime().UnixNano()) / 1e9, Explain: exp, ScoreNew: plan.ScoreNew, ScoreCur: plan.ScoreCur, Order: plan.Order,
		ArrScore: plan.ArrScore, ArrScoreCur: plan.ArrScoreCur, NewTitle: c.newTitle(item, plan, baseMI.Video)}
	sp.Parts = planParts(cur, baseMI, baseID, keep, donorsOut, func(id string) []media.AudioTrack {
		if mi := srcMI(id); mi != nil {
			return media.MarkFrench(donorTitle(id, nameOf(id, cands), curPath), mi.Audio)
		}
		return nil
	}, func(id string) string {
		if cd := findCand(cands, id); cd != nil {
			return cd.S.Title
		}
		return id
	})
	if note := ""; baseID != "existing" {
		if note = c.tooHeavyNote(item, cur.Video, baseMI.Video, cur.Duration); note != "" {
			sp.Explain = slices.Insert(slices.Clone(sp.Explain), min(1, len(sp.Explain)), strings.Split(note, "\n")...)
			for i := range sp.Parts {
				if p := &sp.Parts[i]; p.Video != nil && p.Act == "added" {
					p.Note = note
				}
			}
		}
	}
	if donorsOut == nil {
		sp.Donors = []PlanDonor{}
	}
	if sources == nil {
		sp.Sources = []PlanSource{}
	}
	sp.Base.ID, sp.Base.Path = baseID, srcPath(baseID)
	for _, g := range gids {
		sp.Downloads = append(sp.Downloads, PlanDownload{GUID: g, Handle: real[g].Handle})
	}
	if sp.Downloads == nil {
		sp.Downloads = []PlanDownload{}
	}
	return sp, false, nil
}

func (c *Ctx) syncer() *Syncer {
	if c.Syncer != nil {
		return c.Syncer
	}
	return NewSyncer()
}

// soundOf is one sound track of a file.
type soundOf struct {
	path string
	ord  int
	dur  float64
}

// soundID names a sound track of a file as it is now ("" = the file is not there).
func soundID(s soundOf) string {
	fi, err := os.Stat(s.path)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%s|%d|%d|%d", s.path, fi.Size(), fi.ModTime().UnixNano(), s.ord)
}

// sameSound measures how the sound of a file lines up with the one of another, all along the film. That is some fifty
// readings: the answer is kept, because the same two files are often compared again (is it the same film? does its sound
// line up? its subtitles?), sometimes the other way round.
func (c *Ctx) sameSound(base, donor soundOf, progress func(float64)) SyncResult {
	cfg := c.Config()
	o := MeasureOpts{MaxShift: config.Float(cfg, "checks.max_shift_s"), TolMS: config.Float(cfg, "checks.sync_tolerance_ms"),
		Every: config.Float(cfg, "checks.sync_every_min") * 60, Progress: progress}
	a, b := soundID(base), soundID(donor)
	set := fmt.Sprintf("|%v|%v|%v", o.MaxShift, o.TolMS, o.Every)
	if a != "" && b != "" {
		if r, ok := c.syncMemo.Get(a + b + set); ok {
			return r
		}
		if r, ok := c.syncMemo.Get(b + a + set); ok && r.OK && r.Scale == nil { // the other way round
			r.DelayMS, r.Dur, r.Points = -r.DelayMS, base.dur, slices.Clone(r.Points)
			for i := range r.Points {
				r.Points[i].Offset = -r.Points[i].Offset
			}
			return r
		}
	}
	r := c.syncer().Measure(base.path, base.ord, donor.path, donor.ord, base.dur, donor.dur, o)
	if !r.OK && !r.OtherCut && c.Syncer == nil {
		if q := withoutVoices(base, donor, o); q.OK {
			c.Logf("", "The voices are not the same in '%s' and '%s': compared by the music and the noises alone, they line up (%d places)", short(filepath.Base(base.path), 60), short(filepath.Base(donor.path), 60), len(q.Points))
			r = q
		}
	}
	if a != "" && b != "" {
		c.syncMemo.Set(a+b+set, r)
	}
	return r
}

var (
	dvOKMu sync.Mutex
	dvOK   = map[string]bool{} // releases whose real file has an HDR10 fallback although the name does not say HDR
)

var (
	reHDRWord = regexp.MustCompile(`(?i)\bhdr(10)?(\+|plus)?\b`)
	reDVWord  = regexp.MustCompile(`(?i)\b(dv|dovi|dolby[ .]?vision)\b`)
)

// withHDRWord adds "HDR" after the Dolby Vision word of a name that does not say it, so that Radarr/Sonarr, which read
// the name, see the fallback the file really has.
func withHDRWord(title string) string {
	if title == "" || reHDRWord.MatchString(strings.ReplaceAll(title, "_", ".")) {
		return title
	}
	sep := " "
	if strings.Contains(title, ".") && !strings.Contains(title, " ") {
		sep = "."
	}
	done := false
	return reDVWord.ReplaceAllStringFunc(title, func(m string) string {
		if done {
			return m
		}
		done = true
		return m + sep + "HDR"
	})
}

// confirmDVFallback settles, with the real file, a Dolby Vision version that its name put under suspicion: with an
// HDR10 fallback it is fine (and its new name says HDR); without one it is refused as the video, as the profile wanted.
func (c *Ctx) confirmDVFallback(key string, cd *Cand, src *planner.Source, mi *media.Info) {
	if cd.S.HDRUnverified {
		src.HDRUnverified = false
		v := mi.Video
		if v != nil && (v.DV != nil || v.HDR10Plus || (v.HDR != "" && v.HDR != "sdr")) {
			c.Log(key, fmt.Sprintf("'%s' is really HDR although its name does not say so: it is a true 4K, not an upscale", short(cd.S.Title, 60)))
		} else {
			src.VideoBlocked = append(append([]string{}, cd.S.VideoBlocked...), "2160p without HDR in the real file: almost always an upscale of a 1080p source")
			c.Log(key, fmt.Sprintf("'%s' is a 2160p WITHOUT HDR in the real file: refused as the video (probably an upscale)", short(cd.S.Title, 60)))
		}
	}
	if !cd.S.DVUnverified {
		return
	}
	src.DVUnverified = false
	ok, why := media.HasHDR10Fallback(mi.Video)
	if ok {
		src.VideoBlocked = append([]string{}, cd.S.VideoBlocked...) // the name was wrong about this one
		dvOKMu.Lock()
		dvOK[cd.S.ID] = true
		dvOKMu.Unlock()
		c.Log(key, fmt.Sprintf("Dolby Vision with an HDR10 fallback confirmed in the real file of '%s' (%s): its name does not say HDR, the file does", short(cd.S.Title, 60), why))
		return
	}
	src.VideoBlocked = append(append([]string{}, cd.S.VideoBlocked...), "Dolby Vision without an HDR10 fallback: "+why)
	c.Log(key, fmt.Sprintf("Dolby Vision WITHOUT an HDR10 fallback in the real file of '%s' (%s): refused as the video, as your profile asks", short(cd.S.Title, 60), why))
}

// newTitle is the name the new file will get (so Radarr/Sonarr can rate it correctly).
func (c *Ctx) newTitle(item Item, plan *planner.Combo, video *media.Video) string {
	tracks := make([]media.AudioTrack, len(plan.FinalAudio))
	for i, a := range plan.FinalAudio {
		tracks[i] = media.AudioTrack{Cls: a.Cls, Channels: a.Channels, Bitrate: a.Bitrate, Lang: a.Lang}
	}
	base := plan.BaseTitle
	dvOKMu.Lock()
	ok := dvOK[plan.VideoSource]
	dvOKMu.Unlock()
	if ok {
		base = withHDRWord(base)
	}
	base = withDVTag(base, plan.FELBaked, video)
	_, t := c.BestName(item, base, tracks)
	if t != "" {
		return t
	}
	tr := make([]titles.Track, len(plan.FinalAudio))
	for i, a := range plan.FinalAudio {
		tr[i] = titles.Track{Cls: a.Cls, Channels: a.Channels, Bitrate: a.Bitrate}
	}
	return titles.ComposeTitle(base, tr, 3)
}

// explainPlan gives the human-readable lines of a plan (what is kept, what is added, from which release).
func explainPlan(plan *planner.Combo, baseID string, baseMI *media.Info, donors []PlanDonor, cands []*Cand, keep []int) []string {
	v := baseMI.Video
	vs := "None None None ~None"
	if v != nil {
		vs = fmt.Sprintf("%s %s %s ~%d", or(v.Codec, "None"), or(v.Res, "None"), or(v.HDR, "None"), v.Kbps)
	}
	out := []string{fmt.Sprintf("Video: %s kb/s from %s", vs, nameOf(baseID, cands))}
	var kept []string
	for _, o := range keep {
		if o >= 0 && o < len(baseMI.Audio) {
			kept = append(kept, baseMI.Audio[o].Label())
		}
	}
	out = append(out, "Audio kept: "+or(strings.Join(kept, ", "), "none"))
	for _, d := range donors {
		var names []string
		for _, t := range d.Tracks {
			names = append(names, t.Name)
		}
		out = append(out, fmt.Sprintf("Audio added from %s: %s (delay %v ms)", nameOf(d.ID, cands), strings.Join(names, ", "), d.Sync.DelayMS))
	}
	if len(plan.Drop) > 0 {
		var l []string
		for _, o := range plan.Drop {
			if o >= 0 && o < len(baseMI.Audio) {
				l = append(l, baseMI.Audio[o].Label())
			}
		}
		out = append(out, "Audio removed: "+strings.Join(l, ", "))
	}
	return out
}

func applyFull(v releases.View, mi *media.Info) releases.View {
	return releases.ApplyProbe(v, mi, true)
}

// waitStable waits (at most 6 minutes) until the file exists and its size has not changed for 4.5 seconds.
func waitStable(p string, say func(string)) error {
	var last int64 = -1
	same := 0
	for i := 0; i < 240; i++ {
		fi, err := os.Stat(p)
		switch {
		case err != nil:
			last, same = -1, 0
		case fi.Size() > 0 && fi.Size() == last:
			same++
		default:
			last, same = fi.Size(), 0
		}
		if same >= 3 {
			return nil
		}
		if i == 4 {
			say("Waiting for the finished file")
		}
		time.Sleep(1500 * time.Millisecond)
	}
	return fmt.Errorf("no video file found in the finished folder (%s)", filepath.Base(p))
}

// sameRelease: two release names that only differ by case and separators are the same release (offered by two indexers).
func sameRelease(a, b string) bool { return a != "" && releaseKey(a) == releaseKey(b) }

func releaseKey(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, strings.ToLower(s))
}

// renumberForStash gives the plan the track numbers of the files as they are now: a version reduced to its sound has
// fewer tracks, so the numbers chosen when the whole version was measured no longer point at the same tracks.
func renumberForStash(plan *planner.Combo, real map[string]*Real) *planner.Combo {
	changed := false
	for _, d := range plan.Donors {
		if rl := real[d.Source]; rl != nil && rl.OrdMap != nil {
			changed = true
		}
	}
	if !changed {
		return plan
	}
	np := *plan
	np.Donors = nil
	for _, d := range plan.Donors {
		nd := planner.Donor{Source: d.Source, Tracks: append([]int{}, d.Tracks...)}
		if rl := real[d.Source]; rl != nil && rl.OrdMap != nil {
			for i, o := range nd.Tracks {
				if n, ok := rl.OrdMap[o]; ok {
					nd.Tracks[i] = n
				}
			}
		}
		np.Donors = append(np.Donors, nd)
	}
	np.Order = nil
	for _, o := range plan.Order {
		if rl := real[o.Src]; rl != nil && rl.OrdMap != nil {
			if n, ok := rl.OrdMap[o.Ordinal]; ok {
				o.Ordinal = n
			}
		}
		np.Order = append(np.Order, o)
	}
	return &np
}
