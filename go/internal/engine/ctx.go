//go:build cgo

package engine

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/flipou83/audiograft/internal/arr"
	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/scoring"
)

// Stage is one step shown on the card of a file: state run | done | fail | skip, with a timer.
type Stage struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	State  string   `json:"state"`
	Detail string   `json:"detail"`
	Start  float64  `json:"start"`
	End    *float64 `json:"end"`
	Pct    *float64 `json:"pct"`
}

// StoryLine is one line of the story shown on a file ("trying version 2", "did not work, next one"...).
type StoryLine struct {
	K string  `json:"k"`
	A []any   `json:"a"`
	T float64 `json:"t"`
}

// DlItem is one release the current plan needs, with its download progress.
type DlItem struct {
	GUID  string           `json:"guid"`
	Title string           `json:"title"`
	GB    float64          `json:"gb"`
	Proto string           `json:"proto"`
	Gives []map[string]any `json:"gives"`
	State string           `json:"state"` // done | run | wait | fail
	Err   string           `json:"err,omitempty"`
	Pct   float64          `json:"pct"`
	Step  string           `json:"step,omitempty"`
	Phase string           `json:"phase,omitempty"`
	Sub   string           `json:"sub,omitempty"` // after the download: verify | repair | unpack | move | script | post
	Since float64          `json:"since,omitempty"`
	ETA   *int             `json:"eta,omitempty"`
	Speed *float64         `json:"speed,omitempty"`
}

// DlOverview is what the page shows of the downloads a plan needs ("version 2 of 3").
type DlOverview struct {
	Items []*DlItem `json:"items"`
	Total int       `json:"total"`
	Done  int       `json:"done"`
	GB    float64   `json:"gb"`
}

// Preflight is the result of the start-up checks.
type Preflight struct {
	State    string         `json:"state"` // pending | queued | running | ok | failed
	Checks   []PreflightRow `json:"checks"`
	Finished float64        `json:"finished"`
}

// PreflightRow is one check.
type PreflightRow struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// Ctx is everything a step of the pipeline needs: settings, database, clients, caches. One for the whole program.
type Ctx struct {
	torrents torrentLine
	pulse    usenetPulse // the places of the torrent line
	out      outageBoard // the services that do not answer
	health   indexerHealth
	news     newsBoard // what the indexers have just announced
	// Listen tells the language spoken in a short sound file (nil = not available).
	Listen    func(wav string) (string, error)
	disk      diskGuard
	checks    workLine // the video check, one film at a time
	builds    workLine // the assemblies
	slow      workLine // the video check of the films the graphics chip cannot read, by the processor, one at a time
	sounds    workLine // the added sound, decoded by the processor
	remuxOf   sync.Map // the video bit rate of the Remux of each film shown (see glance.go)
	loaderMu  sync.Mutex
	trial     LoaderTrial
	pausing   torrentRoom
	mute      sync.Map // the players that have been silent for long (see watching.go)
	remedyMu  sync.Mutex
	early     map[string]func() // gives back the downloads of a film as soon as its new file is proved identical to them
	server    serverProbe
	libRoom   roomProbe
	chapterMu sync.Mutex
	space     spaceBook
	bench     benchBoard // the measure of the machine
	farm      farm       // the other computers that help (see farm.go)
	pace      pacer      // how many films at once
	building  buildBook
	films     sync.Map           // library file -> key of the assembly that is about to replace it
	interest  map[string]float64 // file -> how much people watch it (guarded by mu)
	Cfg       *config.Settings
	DB        *DB
	Scoring   *scoring.Store

	mu         sync.Mutex
	parsed     *BoundedMap[string, *arr.ParseResult]
	profiles   map[string]profHit
	hookSeen   atomic.Int64 // calls received from Radarr and Sonarr (see harmony.go)
	listSeen   atomic.Int64 // lists they have read here (see lists.go)
	lists      listCache
	RelCache   *BoundedMap[string, []Rel]
	steps      map[string]*stepInfo
	seasonC    *BoundedMap[string, seasonHit]
	syncMemo   *BoundedMap[string, SyncResult] // sounds already compared
	told       *BoundedMap[string, toldLine]   // see logOnce
	tierC      *BoundedMap[string, seasonHit]
	metaC      *BoundedMap[string, metaHit]
	seasonLock map[string]*sync.Mutex
	stages     map[string][]*Stage
	story      *BoundedMap[string, []StoryLine]
	dlplan     map[string]*DlOverview
	parts      map[string]*partState
	rails      map[string]*railState // the whole bar of each film being put together (see rail.go)
	railGets   map[string]*railGet   // ... and of those being downloaded
	railMu     sync.Mutex
	filmFiles  map[string][]string // the files being compared for each film: they tell which computer works on it
	speeds     map[string]*speedometer
	inuse      map[string]map[clientID]bool // downloads a running job holds (finished or not): the janitor never touches them
	dlfail     map[string][]*DlItem         // the versions that failed for a file: they stay on the page, in red
	cancelled  map[string]bool
	skipped    map[string]bool // cancelled by "Skip": not taken again when the work resumes
	restart    map[string]bool
	backups    map[string]string

	Preflight Preflight
	preMu     sync.RWMutex // the page reads the checks while they run
	Worker    *Worker
	Resume    any
	Sleep     func(time.Duration) // tests replace it so waits are instant
	Syncer    *Syncer             // tests replace the decoder
}

type profHit struct {
	t float64
	p *arr.ProfileSummary
}

type seasonHit struct {
	t float64
	r []Rel
}

// NewCtx builds the context.
func NewCtx(cfg *config.Settings, db *DB, sc *scoring.Store) *Ctx {
	c := &Ctx{Cfg: cfg, DB: db, Scoring: sc, profiles: map[string]profHit{}, seasonLock: map[string]*sync.Mutex{},
		stages: map[string][]*Stage{}, dlplan: map[string]*DlOverview{}, cancelled: map[string]bool{},
		restart: map[string]bool{}, backups: map[string]string{}, Sleep: time.Sleep}
	c.parsed = NewBounded[string, *arr.ParseResult](20000)
	c.RelCache = NewBounded[string, []Rel](6)
	c.seasonC = NewBounded[string, seasonHit](8)
	c.syncMemo = NewBounded[string, SyncResult](64)
	c.told = NewBounded[string, toldLine](64)
	c.tierC = NewBounded[string, seasonHit](400)
	c.metaC = NewBounded[string, metaHit](200)
	c.story = NewBounded[string, []StoryLine](400)
	c.Preflight = Preflight{State: "pending"}
	return c
}

// Config is a fresh copy of the settings.
func (c *Ctx) Config() config.Map { return c.Cfg.Get() }

// Arr builds a Radarr or Sonarr client from the settings.
func (c *Ctx) Arr(kind string) *arr.Client {
	cfg := c.Config()
	return arr.New(kind, config.Str(cfg, kind+".url"), config.Str(cfg, kind+".api_key"))
}

// Prowlarr builds a Prowlarr client.
func (c *Ctx) Prowlarr() *clients.Prowlarr {
	cfg := c.Config()
	return clients.NewProwlarr(config.Str(cfg, "prowlarr.url"), config.Str(cfg, "prowlarr.api_key"))
}

// Indexers are the ones to ask: those of Prowlarr and those typed in Audiograft, without the ones left out by hand.
func (c *Ctx) indexers() *clients.Indexers {
	cfg := c.Config()
	x := &clients.Indexers{Own: DirectIndexers(cfg), Skip: map[string]bool{}}
	if hasProwlarr(cfg) {
		x.P = c.Prowlarr()
	}
	for _, n := range strList(config.At(cfg, "search.indexers_off")) {
		x.Skip[n] = true
	}
	return x
}

// DirectIndexers are those asked without Prowlarr.
func DirectIndexers(cfg config.Map) (out []*clients.Direct) {
	l, _ := cfg["indexers"].([]any)
	for i, v := range l {
		m, _ := v.(config.Map)
		u, _ := m["url"].(string)
		if u == "" || m["enabled"] == false {
			continue
		}
		name, _ := m["name"].(string)
		key, _ := m["api_key"].(string)
		proto, _ := m["protocol"].(string)
		out = append(out, &clients.Direct{ID: -1000 - i, Name: or(name, u), URL: u, Key: key, Proto: or(proto, "usenet")})
	}
	return out
}

// Parse is how Radarr/Sonarr read a release name (cached; nil when they could not say).
func (c *Ctx) Parse(app, title string) *arr.ParseResult {
	k := app + "\x00" + title
	if v, ok := c.parsed.Get(k); ok {
		return v
	}
	p, err := c.Arr(app).Parse(title)
	if err != nil {
		return nil // not remembered: Radarr/Sonarr may only be restarting, so the next call asks again
	}
	c.parsed.Set(k, p)
	return p
}

// ProfileSummary is the quality-profile summary from Radarr/Sonarr, cached for 10 minutes.
func (c *Ctx) ProfileSummary(app string, pid int) (*arr.ProfileSummary, error) {
	k := fmt.Sprintf("%s:%d", app, pid)
	c.mu.Lock()
	h, ok := c.profiles[k]
	c.mu.Unlock()
	if ok && Now()-h.t < 600 {
		return h.p, nil
	}
	s, err := c.Arr(app).ProfileSummary(pid)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.profiles[k] = profHit{Now(), s}
	c.mu.Unlock()
	return s, nil
}

// Log writes a message for an item (key "" = general).
func (c *Ctx) Log(key, msg string, level ...string) {
	lv := "info"
	if len(level) > 0 {
		lv = level[0]
	}
	c.DB.Log(key, lv, msg)
}

// Logf is Log with a format.
func (c *Ctx) Logf(key, format string, a ...any) { c.Log(key, fmt.Sprintf(format, a...)) }

// Warn and Err write a warning or an error.
func (c *Ctx) Warn(key, format string, a ...any) { c.Log(key, fmt.Sprintf(format, a...), "warning") }
func (c *Ctx) Err(key, format string, a ...any)  { c.Log(key, fmt.Sprintf(format, a...), "error") }

// Stage shows a step on the card: state run | done | fail | skip. pct < 0 = unchanged. Timers are kept per step.
func (c *Ctx) Stage(key, sid, name, state, detail string, pct float64) {
	c.mu.Lock()
	var st *Stage
	for _, x := range c.stages[key] {
		if x.ID == sid {
			st = x
		}
	}
	if st == nil {
		n := name
		if n == "" {
			n = sid
		}
		st = &Stage{ID: sid, Name: n, State: "run", Start: Now()}
		c.stages[key] = append(c.stages[key], st)
	}
	if name != "" {
		st.Name = name
	}
	st.State = state
	if detail != "" {
		st.Detail = detail
	}
	step := st.Name
	if st.Detail != "" {
		step = st.Name + ": " + st.Detail
	}
	if pct >= 0 {
		st.Pct = &pct
	}
	p := 0.0
	if st.Pct != nil {
		p = *st.Pct
	}
	if state != "run" && st.End == nil {
		t := Now()
		st.End = &t
	}
	c.mu.Unlock()
	c.DB.UpdateItem(key, F{"step": step, "progress": p})
}

// Stages returns a copy of the steps of one item.
func (c *Ctx) Stages(key string) []Stage {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Stage, 0, len(c.stages[key]))
	for _, s := range c.stages[key] {
		out = append(out, *s)
	}
	return out
}

// ResetStages forgets the steps and the story of an item (a new search begins).
func (c *Ctx) ResetStages(key string) {
	c.mu.Lock()
	c.stages[key] = nil
	delete(c.parts, key)
	delete(c.rails, key)
	delete(c.railGets, key)
	delete(c.filmFiles, key)
	delete(c.speeds, key)
	c.mu.Unlock()
	c.story.Set(key, nil)
}

// Tell adds one line to the story shown on the file. Kept short (40 lines).
func (c *Ctx) Tell(key, kind string, args ...any) {
	l, _ := c.story.Get(key)
	a := make([]any, len(args))
	for i, x := range args {
		switch v := x.(type) {
		case int, int64, float64:
			a[i] = v
		default:
			a[i] = short(fmt.Sprint(x), 140)
		}
	}
	l = append(l, StoryLine{K: kind, A: a, T: float64(int64(Now() + 0.5))})
	if len(l) > 40 {
		l = l[len(l)-40:]
	}
	c.story.Set(key, l)
}

// Story returns the story of one item.
func (c *Ctx) Story(key string) []StoryLine { l, _ := c.story.Get(key); return l }

// Step tells the page what an item is doing now (0-100). It is also where a "Cancel" takes effect (it panics with
// Cancelled, recovered by RunGuarded).
func (c *Ctx) Step(key, step string, pct float64) {
	if c.IsCancelled(key) {
		panic(Cancelled{})
	}
	c.DB.SetStep(key, step, pct)
	now := time.Now()
	c.mu.Lock()
	si := c.steps[key]
	if si == nil {
		si = &stepInfo{since: now, moved: now}
		if c.steps == nil {
			c.steps = map[string]*stepInfo{}
		}
		c.steps[key] = si
	}
	if si.text != step {
		if name := stepName(si.text); name != "" && stepName(step) != name {
			if secs := now.Sub(si.since).Seconds(); secs >= 1 {
				c.DB.AddStage(key, "s:"+name, secs) // how long each step of the work took, shown in the file's card
			}
		}
		si.text, si.since, si.moved, si.pct = step, now, now, pct
	} else if pct > si.pct+0.05 || pct < si.pct-0.05 {
		si.moved, si.pct = now, pct // the last mark moves only with it: many tiny steps add up to a movement
	}
	learned := c.railStep(key, step)
	c.mu.Unlock()
	c.railLearned(learned)
}

// stepInfo is when the current step of a file began and when it last moved (a different text or progress).
type stepInfo struct {
	text         string
	pct          float64
	since, moved time.Time
}

// StepClock says since when the file is in its current step and since when nothing has moved.
func (c *Ctx) StepClock(key string) (since, moved time.Time, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if si := c.steps[key]; si != nil {
		return si.since, si.moved, true
	}
	return time.Time{}, time.Time{}, false
}

// forgetStep: a new job begins; the last step of the one before may be hours old.
func (c *Ctx) forgetStep(key string) {
	c.mu.Lock()
	delete(c.steps, key)
	c.mu.Unlock()
}

// TouchStep tells the watchdog that something is still alive for this file (a long wait that reports no progress).
func (c *Ctx) TouchStep(key string) {
	c.mu.Lock()
	if si := c.steps[key]; si != nil {
		si.moved = time.Now()
	}
	c.mu.Unlock()
}

// touchAt says when something last moved for a file that waits behind another one.
func (c *Ctx) touchAt(key string, at time.Time) {
	c.mu.Lock()
	if si := c.steps[key]; si != nil {
		si.moved = at
	}
	c.mu.Unlock()
}

// Cancel asks a file's work to stop at its next step.
func (c *Ctx) Cancel(key string, restart bool) {
	c.mu.Lock()
	c.cancelled[key] = true
	if restart {
		c.restart[key] = true
	}
	c.mu.Unlock()
}

// Skip cancels a file at work and leaves it for its next turn.
func (c *Ctx) Skip(key string) {
	c.mu.Lock()
	if c.skipped == nil {
		c.skipped = map[string]bool{}
	}
	c.skipped[key] = true
	c.mu.Unlock()
	c.Cancel(key, false)
}

// IsCancelled says whether a Cancel is pending for a file.
func (c *Ctx) IsCancelled(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cancelled[key]
}

func (c *Ctx) clearCancel(key string) (wasRestart bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.cancelled, key)
	wasRestart = c.restart[key]
	delete(c.restart, key)
	return
}

// DlPlan returns the download overview of a file (nil when none).
func (c *Ctx) DlPlan(key string) *DlOverview {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dlplan[key]
}

func (c *Ctx) setDlPlan(key string, o *DlOverview) {
	c.mu.Lock()
	if o == nil {
		delete(c.dlplan, key)
		delete(c.dlfail, key)
	} else {
		c.dlplan[key] = o
	}
	c.mu.Unlock()
}

// LocalPath translates a Radarr/Sonarr path into the path Audiograft sees (folder translation setting).
func LocalPath(cfg config.Map, p, kind string) string {
	maps, _ := config.At(cfg, "path_maps."+kind).([]any)
	return config.MapPath(p, maps)
}

// Local translates an item's path.
func (c *Ctx) Local(p string) string { return LocalPath(c.Config(), p, "arr") }

// Cleanup removes downloads from the clients (and their files). Failures are retried by the janitor.
func (c *Ctx) Cleanup(handles []Handle, why string) { c.DeleteDownloads(handles, why) }

// Why the downloads of a file go (the journal adds them up, to see what is downloaded for nothing).
const (
	wasUsed    = "used in the new file"
	wasRefused = "for nothing: the version does not match the film"
	wasStopped = "for nothing: the work on the file stopped"
)

// ArrItem converts an engine item into the Radarr/Sonarr item the clients use.
func (it Item) Arr() arr.Item {
	a := arr.Item{Key: it.Key, App: it.App, ArrID: it.ArrID, SearchID: it.SearchID, Title: it.Title, Path: it.Path, Size: it.Size,
		SeriesID: it.SeriesID, OrigLang: it.OrigLang, ProfileID: it.ProfileID, ArrScore: it.ArrScore}
	if it.Season != nil {
		a.Season = *it.Season
	}
	if it.Episode != nil {
		a.Episode = *it.Episode
	}
	return a
}

// JobView is what the page shows on a file that is being worked on (its chips use it).
type JobView struct {
	Step      string      `json:"step"`
	Progress  float64     `json:"progress"`
	Status    string      `json:"status"`
	Note      string      `json:"note"`
	Stages    []Stage     `json:"stages"`
	Story     []StoryLine `json:"story"`
	Downloads *DlOverview `json:"downloads"`
	Attempts  int         `json:"attempts"`
	Parts     []Part      `json:"parts,omitempty"`
	Rail      *Rail       `json:"rail,omitempty"`
	Reading   *Reading    `json:"reading,omitempty"`
	Speed     *Speed      `json:"speed,omitempty"`
}

// JobOf describes the work on one file.
func (c *Ctx) JobOf(it Item) JobView {
	parts, reading := c.Parts(it.Key)
	return JobView{Rail: c.RailOf(it), Parts: parts, Reading: reading, Speed: c.speedNow(it.Key, it.Step), Step: it.Step, Progress: it.Progress, Status: it.Status, Note: it.Note, Stages: c.Stages(it.Key), Story: c.Story(it.Key),
		Downloads: c.DlPlan(it.Key), Attempts: c.DB.AttemptCount(it.Key)}
}

// Jobs are the files being worked on right now (queued, running, waiting for approval), by key.
func (c *Ctx) Jobs() map[string]JobView {
	out := map[string]JobView{}
	for _, it := range c.DB.ItemsWithStatus("queued", "running", "awaiting_approval") {
		out[it.Key] = c.JobOf(it)
	}
	return out
}

// stepName is a step's text without its progress "(35%)" or counters: the same step keeps one name while it moves.
func stepName(text string) string {
	if i := strings.Index(text, "("); i > 0 {
		text = text[:i]
	}
	return strings.TrimSpace(text)
}

// holdDownload says that the work on this file is using a download: the janitor leaves it alone until the work ends.
func (c *Ctx) holdDownload(key string, h Handle) {
	if h.ID == "" {
		return
	}
	c.mu.Lock()
	if c.inuse == nil {
		c.inuse = map[string]map[clientID]bool{}
	}
	if c.inuse[key] == nil {
		c.inuse[key] = map[clientID]bool{}
	}
	c.inuse[key][clientID{h.Client, h.ID}] = true
	c.mu.Unlock()
}

// releaseDownloads ends the holds of a file (its work is over: what it still needs is written in its plan).
func (c *Ctx) releaseDownloads(key string) {
	c.mu.Lock()
	delete(c.inuse, key)
	c.mu.Unlock()
}

// holding says whether the running job of a file has taken hold of its downloads.
func (c *Ctx) holding(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.inuse[key]) > 0
}

func (c *Ctx) heldDownloads() map[clientID]bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[clientID]bool{}
	for _, m := range c.inuse {
		for k := range m {
			out[k] = true
		}
	}
	return out
}

// PreflightView is a private copy of the start-up checks, safe to read while they run.
func (c *Ctx) PreflightView() Preflight {
	c.preMu.RLock()
	defer c.preMu.RUnlock()
	p := c.Preflight
	p.Checks = append([]PreflightRow(nil), p.Checks...)
	return p
}

// SetPreflightState changes only the state of the checks ("queued" when they are asked again).
func (c *Ctx) SetPreflightState(state string) {
	c.preMu.Lock()
	c.Preflight.State = state
	c.preMu.Unlock()
}

func (c *Ctx) setPreflight(p Preflight) {
	p.Checks = append([]PreflightRow(nil), p.Checks...)
	c.preMu.Lock()
	c.Preflight = p
	c.preMu.Unlock()
}
