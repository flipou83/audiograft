//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/langs"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/planner"
	"github.com/flipou83/audiograft/internal/store"
)

type tag struct{ Kind, Key string }

// Hooks are what the worker needs from the rest of the program (set in main; tests use fakes).
type Hooks struct {
	// Scan reads both libraries and returns when finished (the inventory itself lives in the store).
	Scan func() error
	// Entries are the files of the inventory (after a scan).
	Entries func(app string) []store.Entry
	// Backup makes a copy of the databases (nil = none).
	Backup func() error
}

// Worker runs the jobs: several searches may run together (setting "concurrency"), one main thread does the rest
// (replacing an approved file, inventory, checks) so it never waits behind a search. A scheduler feeds the queue.
type Worker struct {
	c     *Ctx
	Hooks Hooks

	mu        sync.Mutex
	q, q2     chan tag
	qP        chan tag // preparation (search + plan) has its own line; the assembly has none (one thread per file)
	queued    map[tag]bool
	running   map[tag]bool
	turns     map[tag]int // which run of a job holds the mark in running: SubmitAgain can start the next one before the last has ended
	turn      int
	slots     map[string]int // file key -> worker box number (1..8), kept while the file runs so the page never reshuffles
	heavy     sync.RWMutex
	post      map[string]bool   // files whose download is being repaired/unpacked: they no longer take a download slot
	dls       map[string][2]int // file key -> downloads under way: [usenet, torrent]
	threads   int               // download threads started
	lanes     map[string]string // file key -> the lane it is running in (prepare, process, finalize)
	tune      tuneState         // what the server chose for the lines (see tuning.go)
	warned    map[string]bool
	lone      map[string]bool // files marked as busy that no job was working on at the last look (see strays)
	dubTurn   bool            // the turn of the dubs in the quiet line (used by its loop only)
	farmSkip  map[string]bool // films no chip elsewhere could read (only farmCare touches it)
	care      *CareNow        // what the quiet line is doing (see care.go)
	pinned    []string
	paused    bool
	draining  bool // an update is waiting for the running files to finish: nothing new starts (not kept across a restart)
	lastScan  time.Time
	scanSoon  atomic.Int64 // Radarr or Sonarr said that something changed: when to read the library (0 = nothing said)
	orphaning atomic.Bool

	resumeJobs   []Job
	resumed      bool
	startupSwept chan struct{}

	NextKeys   []string
	NextTotal  int
	CycleTotal int
	Feeder     Feeder
	nextAt     time.Time // when NextKeys was last computed (zero = compute it again)

	lastRetry time.Time

	lastRoom, lastTools, lastHouse, lastScoring, lastJanitor, lastDoctor, lastBackup time.Time
	janitored                                                                        bool
	janitorBusy                                                                      bool
	stop                                                                             chan struct{}
	compareNow                                                                       chan struct{} // a comparison is asked at once
	tick                                                                             time.Duration
}

// nextEvery is how often the preview of the next files is recomputed while no file needs to be chosen.
const nextEvery = 30 * time.Second

// Feeder says why nothing starts (shown on the page).
type Feeder struct {
	Why  string `json:"why"`
	Text string `json:"text"`
	Due  int    `json:"due,omitempty"`
}

// NewWorker builds the worker and starts its threads.
func NewWorker(c *Ctx, h Hooks) *Worker {
	w := &Worker{c: c, Hooks: h, q: make(chan tag, 100000), q2: make(chan tag, 100000), qP: make(chan tag, 100000), queued: map[tag]bool{}, running: map[tag]bool{},
		startupSwept: make(chan struct{}), stop: make(chan struct{}), compareNow: make(chan struct{}, 1), tick: 4 * time.Second}
	w.resumeJobs = c.DB.JobsOpen()
	w.resumed = len(w.resumeJobs) == 0
	_ = c.DB.KVGet("pinned", &w.pinned)
	_ = c.DB.KVGet("paused", &w.paused)
	c.Worker = w
	return w
}

// Start launches the threads.
func (w *Worker) Start() {
	w.mu.Lock()
	for ; w.threads < downloadThreads; w.threads++ { // threads beyond the allowed number sleep
		go w.loop(w.threads, w.q, w.downloadLimit)
	}
	w.mu.Unlock()
	for n := 0; n < 6; n++ {
		go w.loop(n, w.qP, w.prepareWorkers)
	}
	go w.loop(-1, w.q2, nil)
	go w.scheduler()
	go w.careLoop()
	go w.farmWatch()
	go w.farmCare()
	go w.newsLoop()
	go w.pointsLoop()
	go w.tidyLoop()
	go w.queueLoop()
	go w.seekLoop()
	go w.orphanLoop()
	go w.indexerLoop()
	go w.compareLoop()
	go w.atlasLoop()
	go w.subsLoop()
	go w.paceLoop()
	go w.reportsLoop()
	go w.counselLoop()
	go w.harmonyLoop()
}

// BackupDone tells when the last copy of the database was made (before Start).
func (w *Worker) BackupDone(t time.Time) { w.lastBackup = t }

// Stop ends the scheduler (running jobs finish their step).
func (w *Worker) Stop() { close(w.stop) }

func (w *Worker) Pinned() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.pinned...)
}

func (w *Worker) SetPinned(v []string) {
	seen := map[string]bool{}
	v = slices.DeleteFunc(slices.Clone(v), func(k string) bool { // (one put first again must lose its old place)
		was := seen[k]
		seen[k] = true
		return was
	})
	w.mu.Lock()
	w.pinned, w.nextAt = v, time.Time{}
	w.mu.Unlock()
	w.c.DB.KVSet("pinned", v)
}

func (w *Worker) Paused() bool { w.mu.Lock(); defer w.mu.Unlock(); return w.paused || w.draining }

// SetDraining stops anything new from starting (the running files finish); it is not saved, so a restart resumes the work.
func (w *Worker) SetDraining(v bool) { w.mu.Lock(); w.draining = v; w.mu.Unlock() }

// Draining tells whether an update is waiting for the running files.
func (w *Worker) Draining() bool { w.mu.Lock(); defer w.mu.Unlock(); return w.draining }

// NothingRunning tells whether no file is being worked on right now (files waiting in line do not count).
func (w *Worker) NothingRunning() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	for t := range w.queued {
		if t.Kind == "finalize" { // an assembly already in line is not stopped by the pause: wait for it too
			return false
		}
	}
	return len(w.running) == 0
}

// OnlyDownloading tells whether the only thing running is downloads: no search, no assembly (running or waiting), and
// every file in the "process" lane is at its download step. Such files can be left to restart: the download itself
// goes on in SABnzbd or qBittorrent and is found again after the restart.
func (w *Worker) OnlyDownloading() bool {
	w.mu.Lock()
	var keys []string
	rooms := map[string]bool{}
	for t := range w.queued {
		if t.Kind == "finalize" {
			w.mu.Unlock()
			return false
		}
	}
	for t := range w.running {
		if t.Kind != "process" && t.Kind != "finalize" {
			w.mu.Unlock()
			return false
		}
		keys = append(keys, t.Key)
		if t.Kind == "finalize" {
			rooms[t.Key] = true
		}
	}
	w.mu.Unlock()
	for _, k := range keys {
		it := w.c.DB.GetItem(k)
		if rooms[k] { // an assembly: only one that has not begun, for lack of room
			if it == nil || !strings.HasPrefix(it.Step, stepRoom) {
				return false
			}
			continue
		}
		if it == nil || !strings.HasPrefix(it.Step, "Downloading") && !strings.HasPrefix(it.Step, StepTorrentQueued) && !strings.HasPrefix(it.Step, StepQueued) {
			return false
		}
	}
	return len(keys) > 0
}

// ActiveKeys are the files that have work running or waiting in the lines.
func (w *Worker) ActiveKeys() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	seen := map[string]bool{}
	var keys []string
	for _, m := range []map[tag]bool{w.running, w.queued} {
		for t := range m {
			if t.Key != "" && !seen[t.Key] {
				seen[t.Key] = true
				keys = append(keys, t.Key)
			}
		}
	}
	return keys
}

func (w *Worker) SetPaused(v bool) {
	w.mu.Lock()
	w.paused = v
	w.mu.Unlock()
	w.c.DB.KVSet("paused", v)
}

// Submit puts a job in line (ignored if the same job is already waiting or running).
func (w *Worker) Submit(kind, key string) bool {
	w.mu.Lock()
	t := tag{kind, key}
	if w.queued[t] || w.running[t] {
		w.mu.Unlock()
		return false
	}
	w.queued[t] = true
	w.mu.Unlock()
	if kind == "prepare" && key != "" {
		w.c.DB.UpdateItem(key, F{"status": "queued", "step": "Waiting to be prepared", "progress": 0})
	}
	if key != "" && (kind == "process" || kind == "finalize") {
		w.c.DB.JobAdd(kind, key)
		step := "Starting…"
		if kind == "process" {
			step = "Waiting in line"
		}
		w.c.DB.UpdateItem(key, F{"status": "queued", "step": step, "progress": 0})
	}
	switch kind {
	case "process":
		w.q <- t
	case "prepare":
		w.qP <- t
	case "finalize":
		go w.run(t) // no line: every file to assemble gets its own worker at once
	default:
		w.q2 <- t
	}
	return true
}

// SubmitAgain puts a file back in line from inside its own job, which is about to end: the job is counted as over now.
func (w *Worker) SubmitAgain(kind, key string) bool {
	w.mu.Lock()
	for _, k := range []string{"prepare", "process", "finalize"} {
		delete(w.running, tag{k, key})
	}
	w.mu.Unlock()
	return w.Submit(kind, key)
}

// Status is the snapshot for the web page.
func (w *Worker) Status() map[string]any {
	w.mu.Lock()
	var run [][2]string
	for t := range w.running {
		run = append(run, [2]string{t.Kind, t.Key})
	}
	sort.Slice(run, func(i, j int) bool { return run[i][0]+run[i][1] < run[j][0]+run[j][1] })
	queued := len(w.queued)
	lanes := map[string]map[string]int{"prepare": {}, "process": {}, "finalize": {}}
	for t := range w.running {
		if l := lanes[t.Kind]; l != nil {
			l["running"]++
		}
	}
	for t := range w.queued {
		if l := lanes[t.Kind]; l != nil {
			l["queued"]++
		}
	}
	slots := map[string]int{}
	for k, n := range w.slots {
		slots[k] = n
	}
	torrentWait := w.torrentKeysLocked()
	draining := w.draining
	paused, pinned, next := w.paused, append([]string(nil), w.pinned...), append([]string(nil), w.NextKeys...)
	cycle, nextTotal, feeder := w.CycleTotal, w.NextTotal, w.Feeder
	w.mu.Unlock()
	var cur any
	if len(run) > 0 {
		cur = run[0]
	}
	return map[string]any{"paused": paused, "draining": draining, "current": cur, "running": run, "queued": queued, "round_total": cycle,
		"concurrency": w.concurrency(), "torrent_wait": torrentWait, "feeder": feeder, "next": next, "next_total": nextTotal, "pinned": pinned, "slots": slots,
		"queues": w.QueuesView(), "lanes": lanes, "workers": map[string]int{"prepare": w.prepareWorkers(), "process": w.concurrency(), "finalize": w.c.assembliesAtOnce()},
		"ready": w.c.DB.Counts()["ready"], "ready_ahead": w.readyAhead(), "disk": w.c.Disk()}
}

func (w *Worker) concurrency() int {
	n := config.Int(w.c.Config(), "concurrency")
	return max(1, min(8, n))
}

// SetPost says that a file's download is now being repaired/unpacked by the downloader (or is not any more):
// such a file only waits for the downloader, so another download takes its place at once.
func (w *Worker) SetPost(key string, on bool) {
	w.mu.Lock()
	if on {
		if w.post == nil {
			w.post = map[string]bool{}
		}
		w.post[key] = true
	} else {
		delete(w.post, key)
	}
	w.mu.Unlock()
}

// postCount is how many running downloads are only being repaired/unpacked.
func (w *Worker) postCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for t := range w.running {
		if t.Kind == "process" && w.post[t.Key] {
			n++
		}
	}
	return n
}

// Downloading notes that a download of this file is under way; call the returned function when it is over.
func (w *Worker) Downloading(key string, torrent bool) (done func()) {
	i := 0
	if torrent {
		i = 1
	}
	add := func(n int) {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.dls == nil {
			w.dls = map[string][2]int{}
		}
		v := w.dls[key]
		v[i] += n
		if v == ([2]int{}) {
			delete(w.dls, key)
		} else {
			w.dls[key] = v
		}
	}
	add(1)
	var once sync.Once
	return func() { once.Do(func() { add(-1) }) }
}

// torrentOnly is how many running files wait for torrents and nothing else.
func (w *Worker) torrentOnly() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.torrentKeysLocked())
}

func (w *Worker) torrentKeysLocked() []string {
	var out []string
	for t := range w.running {
		if v := w.dls[t.Key]; t.Kind == "process" && !w.post[t.Key] && v[0] == 0 && v[1] > 0 {
			out = append(out, t.Key)
		}
	}
	return out
}

// downloadLimit is the number of files downloading at once: the allowed workers, plus one for each file that is only
// being repaired/unpacked, plus every file that only waits for torrents (their own line), so that the other films and
// series keep going.
func (w *Worker) downloadLimit() int {
	return min(maxDownloadThreads, min(downloadThreads, w.effDownloads()+w.postCount())+w.torrentOnly())
}

const (
	downloadThreads    = 24  // threads started with the program
	maxDownloadThreads = 500 // with the files waiting for torrents, each of which keeps one (they cost almost nothing)
)

// growThreads starts more download threads when files waiting for torrents have taken the others.
func (w *Worker) growThreads() {
	want := w.downloadLimit()
	w.mu.Lock()
	defer w.mu.Unlock()
	for w.threads > 0 && w.threads < want {
		go w.loop(w.threads, w.q, w.downloadLimit)
		w.threads++
	}
}

// prepareWorkers is how many files are searched and planned at the same time (default 4).
func (w *Worker) prepareWorkers() int {
	n := config.Int(w.c.Config(), "prepare_workers")
	if n == 0 {
		n = 4
	}
	return max(1, min(6, w.effPrepare(n)))
}

// readyAhead is how many prepared files wait for a download slot at most (default 24): old searches go stale.
func (w *Worker) readyAhead() int {
	n := config.Int(w.c.Config(), "search.ready_ahead")
	if n == 0 {
		n = 24
	}
	return max(1, w.effAhead(n))
}

// loop is one thread of a line: thread n only works while n is below the number of workers the line is allowed
// (limit == nil: the main line, always on).
func (w *Worker) loop(n int, q chan tag, limit func() int) {
	main := limit == nil
	for {
		pause := time.Second
		if n >= downloadThreads {
			pause = 3 * time.Second // the extra threads look less often
		}
		for !main && (n >= limit() || w.Paused()) {
			select {
			case <-w.stop:
				return
			case <-time.After(pause):
			}
		}
		var t tag
		select {
		case <-w.stop:
			return
		case t = <-q:
		}
		if !main && (w.Paused() || n >= limit()) {
			// The number of workers dropped (or the work was paused) after this thread took the job. It must not keep it:
			// the threads that are still allowed would wait for it forever, with files ready and nothing downloading.
			q <- t
			continue
		}
		for (t.Kind == "process" || t.Kind == "prepare") && w.scanPending() { // inventory first: read both libraries completely
			time.Sleep(2 * time.Second)
		}
		w.run(t)
	}
}

// aside runs a long wait of an assembly (somebody watches the film, the drive is full) without holding the inventory back,
// and with it every search and every download. Nothing of the library may be touched inside.
func (c *Ctx) aside(key string, wait func()) {
	if w := c.Worker; w != nil {
		w.mu.Lock()
		inJob := w.running[tag{"finalize", key}] // (the mark is only there while run holds the lock for it)
		w.mu.Unlock()
		if inJob {
			w.heavy.RUnlock()
			defer w.heavy.RLock()
		}
	}
	wait()
}

func (w *Worker) run(t tag) {
	c := w.c
	journal := t.Key != "" && (t.Kind == "process" || t.Kind == "finalize")
	if t.Kind == "finalize" { // several files may be assembled together, but never while an inventory is written down (see scan)
		w.heavy.RLock()
		defer w.heavy.RUnlock()
	}
	lane := t.Kind == "process" || t.Kind == "prepare" || t.Kind == "finalize"
	skey := t.Kind + "|" + t.Key
	t0 := time.Now()
	w.mu.Lock()
	delete(w.queued, t)
	w.running[t] = true
	if w.turns == nil {
		w.turns = map[tag]int{}
	}
	w.turn++
	mine := w.turn
	w.turns[t] = mine
	if lane {
		if w.slots == nil {
			w.slots = map[string]int{}
		}
		used := map[int]bool{}
		for k, n := range w.slots {
			if strings.HasPrefix(k, t.Kind+"|") {
				used[n] = true
			}
		}
		n := 1
		for used[n] {
			n++
		}
		w.slots[skey] = n
	}
	w.mu.Unlock()
	if lane {
		c.forgetStep(t.Key)
	}
	if journal {
		c.DB.JobState(t.Kind, t.Key, "running")
	}
	switch t.Kind {
	case "prepare":
		c.DB.ClearStages(t.Key) // a new round: the times of the last one are forgotten
	case "process": // how long the prepared file waited for a download slot
		if at := c.DB.StageTimes(t.Key)["ready_at"]; at > 0 {
			c.DB.SetStage(t.Key, "ready", max(0, Now()-at))
		}
	}
	defer func() {
		if r := recover(); r != nil {
			c.Err(t.Key, "%s failed: %v", t.Kind, r)
		}
		w.mu.Lock()
		again := w.queued[t] || w.turns[t] != mine // SubmitAgain: the next job of this file is already written down as open
		if w.turns[t] == mine {
			delete(w.turns, t)
			delete(w.running, t)
			if lane {
				delete(w.slots, skey)
			}
		}
		w.mu.Unlock()
		if lane {
			c.DB.AddTiming("job:"+t.Kind, time.Since(t0).Seconds())
			phase := map[string]string{"prepare": "prepare", "process": "download", "finalize": "assemble"}[t.Kind]
			if t.Key != "" && phase != "" {
				c.DB.SetStage(t.Key, phase, time.Since(t0).Seconds())
			}
		}
		if journal && !again {
			c.DB.JobDone(t.Kind, t.Key)
		}
		if lane {
			c.endAbsent(t.Key) // a missing film: over, whatever came out of it
		}
	}()
	switch t.Kind {
	case "preflight":
		if c.RunPreflight() {
			w.Submit("scan", "") // the inventory starts only when everything answers
			w.mu.Lock()
			w.lastScan = time.Now()
			w.mu.Unlock()
		}
	case "scan":
		if c.PreflightView().State != "ok" && !c.RunPreflight() {
			c.Err("", "The scan did not start: fix the failed start-up checks first")
			return
		}
		if err := w.scan(); err != nil {
			c.Err("", "Scan: %v", err)
		}
		w.mu.Lock()
		w.lastScan = time.Now()
		w.mu.Unlock()
		w.afterScan()
	case "process":
		c.RunGuarded(t.Key, c.ProcessItem)
	case "prepare":
		c.RunGuarded(t.Key, c.PrepareItem)
	case "finalize":
		c.RunGuarded(t.Key, c.Finalize)
	case "house":
		c.Housekeeping()
	}
}

func (w *Worker) scan() error {
	if w.Hooks.Scan != nil {
		if err := w.Hooks.Scan(); err != nil {
			return err
		}
	}
	if w.Hooks.Entries != nil {
		w.heavy.Lock() // (reading a whole library takes hours: the assemblies went on until here)
		defer w.heavy.Unlock()
		n := w.c.Mirror(w.Hooks.Entries(""))
		w.c.Logf("", "Scan finished (%d files analysed)", n)
	}
	return nil
}

func (w *Worker) scanPending() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	for t := range w.running {
		if t.Kind == "scan" {
			return true
		}
	}
	for t := range w.queued {
		if t.Kind == "scan" {
			return true
		}
	}
	return false
}

func (w *Worker) busyWithRound() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	for t := range w.running {
		if t.Kind == "process" || t.Kind == "finalize" {
			return true
		}
	}
	for t := range w.queued {
		if t.Kind == "process" || t.Kind == "finalize" {
			return true
		}
	}
	return false
}

func (w *Worker) readyToResume() bool {
	select {
	case <-w.startupSwept:
	default:
		return false
	}
	w.mu.Lock()
	scanned := !w.lastScan.IsZero()
	done := w.resumed
	w.mu.Unlock()
	return !done && w.c.PreflightView().State == "ok" && scanned && !w.scanPending()
}

// Resume carries on with what the previous run was doing, in the same order, and writes a summary.
func (w *Worker) resume() {
	c := w.c
	w.mu.Lock()
	jobs := w.resumeJobs
	w.resumeJobs, w.resumed = nil, true
	w.mu.Unlock()
	type row struct {
		Key, Title, Kind, Was string
		Pct                   int
		Running               bool
	}
	var items []row
	nP, nF := 0, 0
	building := map[string]bool{} // stopped between "the assembly is in line" and "the download is over": both were written down
	for _, j := range jobs {
		building[j.Key] = building[j.Key] || j.Kind == "finalize"
	}
	for _, j := range jobs {
		it := c.DB.GetItem(j.Key)
		if it == nil || (j.Kind == "finalize" && it.Plan == "") {
			c.DB.JobDone(j.Kind, j.Key) // the file left the library, or there is nothing to apply any more
			continue
		}
		if j.Kind == "process" && building[j.Key] && it.Plan != "" {
			c.DB.JobDone(j.Kind, j.Key) // a search would throw away the downloads that the assembly is using
			continue
		}
		was, pct := it.Step, it.Progress
		if j.Kind == "process" && j.State != "running" && nP >= 2*w.concurrency() {
			// a file that was only waiting in line goes back to the pool: the feeder fills the line again, in the chosen order
			c.DB.JobDone(j.Kind, j.Key)
			c.DB.UpdateItem(j.Key, F{"status": "wanted", "step": "", "progress": 0, "checked": stillDue(it.Checked)})
			continue
		}
		if w.Submit(j.Kind, j.Key) {
			if j.Kind == "process" {
				nP++
			} else {
				nF++
			}
			c.DB.UpdateItem(j.Key, F{"step": "Resuming after the restart"})
			c.DB.AddHistory(j.Key, "resumed", short("after a restart; it was at: "+or(was, "waiting in line"), 200))
			items = append(items, row{j.Key, it.Title, j.Kind, was, int(pct + 0.5), j.State == "running"})
		}
	}
	if len(items) == 0 {
		return
	}
	keys := map[string]bool{}
	for _, i := range items {
		keys[i.Key] = true
	}
	nDl := 0
	for _, r := range c.DB.DlRows() {
		if !r.IsReleased && keys[r.ItemKey] {
			nDl++
		}
	}
	text := fmt.Sprintf("Restart detected: resuming %d search(es)", nP)
	if nF > 0 {
		text += fmt.Sprintf(" and %d replacement(s)", nF)
	}
	if nDl > 0 {
		text += fmt.Sprintf("; %d download(s) already under way will be picked up again", nDl)
	}
	c.Resume = map[string]any{"t": Now(), "searches": nP, "replacements": nF, "downloads": nDl, "items": items[:min(30, len(items))]}
	c.Log("", text)
	for _, i := range items[:min(8, len(items))] {
		s := "Resumed after the restart. It was at: " + or(i.Was, "waiting in line")
		if i.Pct != 0 {
			s += fmt.Sprintf(" (%d %%)", i.Pct)
		}
		c.Log(i.Key, s)
	}
	c.DB.AddHistory("", "resume", text)
}

// strays puts back in line the files marked as busy that no job works on: a note of the database that was lost (a full or
// slow drive), or a job stopped at the wrong moment. They would stay like that until the next restart.
func (w *Worker) strays() {
	c := w.c
	w.mu.Lock()
	resumed, was := w.resumed, w.lone
	w.mu.Unlock()
	if !resumed {
		return // their jobs are still to come
	}
	lone := map[string]bool{}
	for _, it := range c.DB.ItemsWithStatus("queued", "running") {
		if w.Busy(it.Key) {
			continue
		}
		if !was[it.Key] { // it may just be changing hands: judged at the next look
			lone[it.Key] = true
			continue
		}
		c.Warn(it.Key, "Nothing was working on this file any more: it goes back in line")
		c.discardPlan(it.Key)
		c.DB.UpdateItem(it.Key, F{"status": "wanted", "step": "", "progress": 0, "checked": stillDue(it.Checked)})
	}
	w.mu.Lock()
	w.lone = lone
	w.mu.Unlock()
}

// Busy says whether a job of any kind works on the file, or waits to.
func (w *Worker) Busy(key string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, k := range []string{"prepare", "process", "finalize"} {
		if t := (tag{k, key}); w.queued[t] || w.running[t] {
			return true
		}
	}
	return false
}

// givenUpDays: a file that failed every time is left alone for a month, or as long as the settings say (0 = for good).
const givenUpDays = 30

// recheckDays is how many days pass before a file without anything better is looked at again.
func recheckDays(cfg config.Map) float64 {
	if d := config.Float(cfg, "recheck_days"); d > 0 {
		return d
	}
	return 90
}

// autoRetry: problems that can go away by themselves are tried again later, up to MaxAuto times, waiting longer each time.
func (w *Worker) autoRetry(cfg config.Map) {
	if !config.Bool(cfg, "auto_search") || !config.Bool(cfg, "search_confirmed") || w.Paused() {
		return
	}
	w.mu.Lock()
	noScan := w.lastScan.IsZero()
	w.mu.Unlock()
	if w.c.PreflightView().State != "ok" || noScan || w.scanPending() || w.c.WaitingFor() != "" { // (a try would only meet the same silence)
		return
	}
	now, started, rest := Now(), 0, config.Or(cfg, "after.retry_days", givenUpDays)
	away := w.c.AppsAway()
	wave := map[string]bool{}
	for _, x := range w.c.Waves() {
		wave[x.Class] = true
	}
	for _, it := range w.c.DB.ItemsWithStatus("failed", "no_source") {
		if away[it.App] {
			continue
		}
		at := NextTry(it, now)
		if at == 0 && rest > 0 && it.Status == "failed" && !LeftByOwner(it) && it.Updated > 0 && now-it.Updated > rest*86400 {
			w.c.Logf(it.Key, "Given up %d days ago: looked at again, once", int(rest))
			w.c.DB.UpdateItem(it.Key, F{"status": "wanted", "checked": 0, "fail_count": 0, "last_names": 0, "available": nil})
			started++
			if started >= w.prepareWorkers() {
				break
			}
			continue
		}
		if at == 0 || at > now {
			continue
		}
		remedy, class := w.c.remedyFor(it)
		if remedy == remedyStop || wave[class] {
			continue
		}
		tries := it.FailCount + 1
		w.c.DB.UpdateItem(it.Key, F{"fail_count": tries})
		most := MaxAuto // a failed verification has more tries than the other problems
		if fx := Classify(it.Status, it.Note); fx != nil {
			most = MaxTries(fx.Kind)
		}
		w.c.DB.AddHistory(it.Key, "auto_retry", fmt.Sprintf("try %d of %d, by itself", tries, most))
		w.c.Logf(it.Key, "Trying again by itself (try %d of %d): %s", tries, most, short(it.Note, 120))
		if remedy == remedyOther || remedy == remedyFresh {
			n := w.c.setAside(it, it.Note)
			if remedy == remedyFresh {
				w.c.DB.UpdateItem(it.Key, F{"last_names": 0, "last_detail": 0, "available": nil})
				w.c.Log(it.Key, "The same failure came back: everything is searched again from zero")
			} else if n > 0 {
				w.c.Logf(it.Key, "The same failure came back: %d version(s) set aside, another one is looked for", n)
			}
		}
		w.c.noteRemedy(it.Key, class, remedy)
		w.Submit("prepare", it.Key)
		started++
		if started >= w.prepareWorkers() { // never flood the queue
			break
		}
	}
}

// orderKey is where a file stands in the chosen order (smaller = first). Reading the description of the file (JSON) is
// only done for the orders that need it.
func orderKey(mode string, it Item) [2]float64 {
	var cur struct {
		Video *media.Video       `json:"video"`
		Audio []media.AudioTrack `json:"audio"`
	}
	switch mode {
	case "worst_video", "lossy_only", "one_language", "bitrate_high", "bitrate_low", "worth":
		if it.Current != "" {
			_ = json.Unmarshal([]byte(it.Current), &cur)
		}
	}
	b2f := func(b bool) float64 {
		if b {
			return 1
		}
		return 0
	}
	switch mode {
	case "lowest_score":
		if it.ArrScore == nil {
			return [2]float64{1, 0}
		}
		return [2]float64{0, float64(*it.ArrScore)}
	case "worth": // what the file could gain (its interest for people is applied by order)
		if cur.Video == nil {
			return [2]float64{-1, 0}
		}
		gain := map[string]float64{"av1": 0, "hevc": 1}[strings.ToLower(cur.Video.Codec)]
		if gain == 0 && strings.ToLower(cur.Video.Codec) != "av1" {
			gain = 3 // h264 and older: a much better picture for its size exists almost always
		}
		if cur.Video.HDR == "" || cur.Video.HDR == "sdr" {
			gain += 0.5
		}
		best, fr := 2.0, false
		for _, t := range cur.Audio {
			switch {
			case t.Cls == "truehd_atmos" || t.Cls == "dts_x":
				best = 0
			case media.Lossless[t.Cls] || t.Cls == "ddp_atmos":
				best = min(best, 0.7)
			}
			fr = fr || langs.Norm(t.Lang) == "fra"
		}
		gain += best
		if !fr {
			gain++
		}
		return [2]float64{-gain, 0}
	case "worst_video":
		rank := map[string]float64{"av1": 3, "hevc": 2, "h265": 2, "vp9": 1}
		if cur.Video == nil {
			return [2]float64{0, 0}
		}
		return [2]float64{rank[strings.ToLower(cur.Video.Codec)], float64(cur.Video.Kbps)}
	case "lossy_only":
		l := false
		for _, t := range cur.Audio {
			l = l || media.Lossless[t.Cls]
		}
		return [2]float64{b2f(l), 0}
	case "one_language":
		s := map[string]bool{}
		for _, t := range cur.Audio {
			s[t.Lang] = true
		}
		return [2]float64{float64(len(s)), 0}
	case "biggest":
		return [2]float64{-float64(it.Size), 0}
	case "smallest":
		return [2]float64{float64(it.Size), 0}
	case "bitrate_high", "bitrate_low":
		if cur.Video == nil {
			return [2]float64{0, 0}
		}
		if mode == "bitrate_high" {
			return [2]float64{-float64(cur.Video.Kbps), 0}
		}
		return [2]float64{float64(cur.Video.Kbps), 0}
	}
	return [2]float64{0, 0}
}

// interests says how much people watch each title (0 to about 3).
func (c *Ctx) interests() map[string]float64 {
	c.mu.Lock()
	m := c.interest
	c.mu.Unlock()
	if m == nil {
		m = map[string]float64{}
		c.DB.KVGet("interest", &m)
		c.mu.Lock()
		c.interest = m
		c.mu.Unlock()
	}
	return m // (never changed once it is there: a new inventory puts another one in its place)
}

// DueItems are the files to look at in this round: never checked, or last checked more than recheck_days ago.
func (w *Worker) DueItems() []Item {
	cfg := w.c.Config()
	w.c.rescueStarts(cfg)
	return w.order(w.c.withoutAwayApps(w.c.DB.DueItems(Now()-recheckDays(cfg)*86400)), true)
}

// order sorts files in the chosen order (search_order), movies or series first if wished (search_priority); "search this
// one first" always wins; cluster keeps the episodes of one season together.
func (w *Worker) order(todo []Item, cluster bool) []Item {
	cfg := w.c.Config()
	mode := or(config.Str(cfg, "search_order"), "oldest")
	var interest map[string]float64
	if mode == "worth" {
		interest = w.c.interests()
	}
	// each file's key is computed once, not at every comparison (thousands of files are sorted several times a minute)
	type ranked struct {
		key   [2]float64
		title string
		it    Item
	}
	var atlas map[string]string // what the map of the library says can be gained
	if mode == "worth" && len(todo) > 1 {
		atlas = w.c.DB.KVPrefix(atlasPrefix)
	}
	list := make([]ranked, len(todo))
	for i, it := range todo {
		list[i].it = it
		if mode == "alphabetical" {
			list[i].title = strings.ToLower(it.Title)
		} else {
			list[i].key = orderKey(mode, it)
			if mode == "worth" {
				list[i].key[0] = (list[i].key[0] - atlasBonus(atlas[atlasPrefix+it.Key])) * (1 + interest[it.Key])
			}
		}
	}
	sort.SliceStable(list, func(i, j int) bool {
		a, b := &list[i], &list[j]
		if x, y := a.it.Checked == 0, b.it.Checked == 0; cluster && x != y {
			return x // a file never looked at goes before one that was already treated once, whatever the order
		}
		if mode == "alphabetical" {
			return a.title < b.title
		}
		if a.key != b.key {
			return a.key[0] < b.key[0] || (a.key[0] == b.key[0] && a.key[1] < b.key[1])
		}
		return a.it.Checked < b.it.Checked
	})
	for i := range list {
		todo[i] = list[i].it
	}
	if first := map[string]string{"movies": "radarr", "series": "sonarr"}[config.Str(cfg, "search_priority")]; first != "" {
		sort.SliceStable(todo, func(i, j int) bool { return (todo[i].App == first) && (todo[j].App != first) })
	}
	if cluster {
		todo = clusterSeasons(todo)
	}
	var out []string
	if w.c.DB.KVGet(sharesFirst, &out); len(out) > 0 { // a picture outside the shares of the Remux: before the others, until it is looked at
		first := map[string]bool{}
		for _, k := range out {
			first[k] = true
		}
		sort.SliceStable(todo, func(i, j int) bool {
			a, b := &todo[i], &todo[j]
			return a.Checked == 0 && first[a.Key] && !(b.Checked == 0 && first[b.Key])
		})
	}
	if pin := w.Pinned(); len(pin) > 0 {
		rank := map[string]int{}
		for n, k := range pin {
			rank[k] = n
		}
		r := func(k string) int {
			if v, ok := rank[k]; ok {
				return v
			}
			return len(rank)
		}
		sort.SliceStable(todo, func(i, j int) bool { return r(todo[i].Key) < r(todo[j].Key) })
	}
	return todo
}

// clusterSeasons keeps the chosen order, but once an episode is picked its season-mates follow right after it: they share
// ONE Prowlarr search for the season.
func clusterSeasons(todo []Item) []Item {
	type sk struct{ series, season int }
	seasons := map[sk][]Item{}
	type slot struct {
		k  *sk
		it Item
	}
	var first []slot
	for _, i := range todo {
		if i.App != "sonarr" || i.Season == nil {
			first = append(first, slot{nil, i})
			continue
		}
		k := sk{i.SeriesID, *i.Season}
		if _, ok := seasons[k]; !ok {
			first = append(first, slot{&k, Item{}})
		}
		seasons[k] = append(seasons[k], i)
	}
	var out []Item
	for _, s := range first {
		if s.k != nil {
			out = append(out, seasons[*s.k]...)
		} else {
			out = append(out, s.it)
		}
	}
	return out
}

func (w *Worker) afterScan() {
	cfg := w.c.Config()
	w.c.lookAgainAtShares(cfg)
	w.c.measureShares()
	if config.Bool(cfg, "auto_search") {
		todo := w.DueItems()
		w.mu.Lock()
		w.CycleTotal = len(todo)
		w.mu.Unlock()
		w.c.Logf("", "Inventory finished. Automatic search will go through %d files, order: %s", len(todo), orderName(or(config.Str(cfg, "search_order"), "oldest")))
	}
}

// feed keeps every allowed slot busy with the next file and says why nothing starts.
func (w *Worker) feed(cfg config.Map) Feeder {
	w.mu.Lock()
	noScan := w.lastScan.IsZero()
	stale := time.Since(w.nextAt) >= nextEvery
	w.mu.Unlock()
	// Reading and sorting all the due files is the expensive part, and this runs every few seconds: it is done only
	// when a file is about to be chosen, and otherwise twice a minute for the "next in line" shown on the page.
	var due []Item
	loaded := false
	loadDue := func() {
		if loaded {
			return
		}
		due, loaded = w.DueItems(), true
		keys := []string{}
		for _, i := range due[:min(8, len(due))] {
			keys = append(keys, i.Key)
		}
		w.mu.Lock()
		w.NextKeys, w.NextTotal, w.nextAt = keys, len(due), time.Now()
		w.mu.Unlock()
	}
	if !noScan && stale && !w.scanPending() {
		loadDue()
	}
	switch {
	case !config.Bool(cfg, "auto_search"):
		return Feeder{Why: "off", Text: "Automatic search is off"}
	case !config.Bool(cfg, "search_confirmed"):
		return Feeder{Why: "unconfirmed", Text: "Waiting for you to press Start searching"}
	case w.Draining():
		return Feeder{Why: "update", Text: "An update is waiting: the running files finish, then it installs by itself"}
	case w.Paused():
		return Feeder{Why: "paused", Text: "Paused"}
	case noScan:
		return Feeder{Why: "noscan", Text: "Waiting for the first inventory of your libraries"}
	case w.c.PreflightView().State != "ok":
		return Feeder{Why: "preflight", Text: "The start-up checks have not passed yet"}
	case w.scanPending():
		return Feeder{Why: "scan", Text: "The inventory is running: searches start right after it"}
	}
	if s := w.c.WaitingFor(); s != "" {
		return Feeder{Why: "away", Text: fmt.Sprintf("Waiting for %s, which does not answer", s)}
	}
	if d := w.c.Disk(); d != nil && d.Low {
		return Feeder{Why: "disk", Text: d.text()}
	}
	// how busy each line is
	lane := func(kind string) (n int) {
		for t := range w.running {
			if t.Kind == kind {
				n++
			}
		}
		for t := range w.queued {
			if t.Kind == kind {
				n++
			}
		}
		return
	}
	w.mu.Lock()
	nPrep, nDown, nFin := lane("prepare"), lane("process"), lane("finalize")
	var prepLine []string
	for t := range w.running {
		if t.Kind == "prepare" {
			prepLine = append(prepLine, t.Key)
		}
	}
	for t := range w.queued {
		if t.Kind == "prepare" {
			prepLine = append(prepLine, t.Key)
		}
	}
	w.mu.Unlock()
	ready := w.order(w.c.withoutFullLine(w.c.withoutTorrentWaits(w.c.withoutAwayApps(w.c.DB.ReadyItems()))), false)
	freeP := 2*w.prepareWorkers() - nPrep
	if len(ready)+nPrep >= w.readyAhead() {
		freeP = 0
	}
	if freeP > 0 {
		loadDue()
	}
	if pin := w.Pinned(); len(pin) > 0 && loaded {
		var keep []string
		for _, k := range pin {
			for _, i := range append(append([]Item{}, due...), ready...) {
				if i.Key == k {
					keep = append(keep, k)
					break
				}
			}
		}
		if len(keep) != len(pin) {
			w.SetPinned(keep)
		}
	}
	started := 0
	// DOWNLOAD line: only files whose preparation is finished; their downloads start at once (no new search).
	freeD := w.downloadLimit() - nDown
	for _, i := range ready {
		if freeD <= 0 {
			break
		}
		w.atLeastOneInRound()
		w.c.Logf("", "Download line: next file is %s", i.Title)
		if w.Submit("process", i.Key) {
			freeD--
			started++
		}
	}
	// PREPARATION line: searches ahead of time, as long as fewer than 'ready ahead' prepared files wait.
	// Two episodes of one season share one search: one at a time per season, the others are other series or movies.
	type sk struct{ series, season int }
	busySeason := map[sk]bool{}
	for _, k := range prepLine {
		if it := w.c.DB.GetItem(k); it != nil && it.App == "sonarr" && it.Season != nil {
			busySeason[sk{it.SeriesID, *it.Season}] = true
		}
	}
	if len(ready) == 0 && nPrep+nDown+nFin == 0 {
		loadDue()
	}
	if loaded && len(due) == 0 && len(ready) == 0 && nPrep+nDown+nFin == 0 {
		for app := range w.c.AppsAway() {
			return Feeder{Why: "away", Text: fmt.Sprintf("Waiting for %s, which does not answer", capital(app))}
		}
		days := config.Int(cfg, "recheck_days")
		if days <= 0 {
			days = 90
		}
		return Feeder{Why: "done", Text: fmt.Sprintf("Nothing left to check: every file was checked in the last %d days", days)}
	}
	for _, i := range due {
		if freeP <= 0 {
			break
		}
		if i.App == "sonarr" && i.Season != nil {
			k := sk{i.SeriesID, *i.Season}
			if busySeason[k] {
				continue
			}
			busySeason[k] = true
		}
		w.atLeastOneInRound()
		if w.Submit("prepare", i.Key) {
			freeP--
			started++
		}
	}
	why := "busy"
	if started > 0 {
		why = "started"
	}
	w.mu.Lock()
	waiting := w.NextTotal
	w.mu.Unlock()
	return Feeder{Why: why, Text: "Searching", Due: waiting}
}

func (w *Worker) scheduler() {
	c := w.c
	for {
		select {
		case <-w.stop:
			return
		case <-time.After(w.tick):
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					c.Err("", "scheduler: %v", r)
				}
			}()
			w.schedule()
			w.growThreads()
		}()
	}
}

func (w *Worker) schedule() {
	c := w.c
	cfg := c.Config()
	now := time.Now()
	w.mu.Lock()
	lastScan := w.lastScan
	w.mu.Unlock()
	if iv := config.Int(cfg, "scan_interval_minutes"); iv > 0 && !lastScan.IsZero() && now.Sub(lastScan) > time.Duration(iv)*time.Minute && (!w.busyWithRound() || now.Sub(lastScan) > 2*time.Duration(iv)*time.Minute) {
		w.mu.Lock()
		w.lastScan = now
		w.mu.Unlock()
		w.Submit("scan", "")
	}
	if at := w.scanSoon.Load(); at > 0 && now.UnixNano() > at && !lastScan.IsZero() && now.Sub(lastScan) > 5*time.Minute && !w.scanPending() {
		w.scanSoon.Store(0)
		w.mu.Lock()
		w.lastScan = now
		w.mu.Unlock()
		w.Submit("scan", "")
	}
	pre := c.PreflightView()
	switch pre.State {
	case "pending":
		if lastScan.IsZero() { // first thing after a start: the checks
			c.SetPreflightState("queued")
			w.Submit("preflight", "")
		}
	case "failed":
		if d := Now() - pre.Finished; d > 60 || d < 0 { // (< 0: the clock was set back meanwhile)
			w.Submit("preflight", "") // try again every minute until all is well
		}
	}
	if w.readyToResume() {
		w.resume()
	}
	if now.Sub(w.lastRetry) >= time.Minute { // retries are due after hours: once a minute is plenty
		w.lastRetry = now
		w.strays()
		w.autoRetry(cfg)
	}
	w.tuneQueues(cfg)
	if now.Sub(w.lastDoctor) > 10*time.Minute {
		w.lastDoctor = now
		go w.c.doctorTick()
	}
	w.watchdog()
	room := c.checkDisk()                                       // before choosing what to do next
	if c.roomWanted() && now.Sub(w.lastRoom) > 10*time.Minute { // a torrent waits for room: what is not used any more goes now
		w.lastRoom, room = now, true
		c.dropBlocked()
		if Now()-c.OrphanState().Last > 3600 {
			go w.orphansNow()
		}
	}
	c.guardTorrents()
	feeder := w.feed(cfg)
	w.mu.Lock()
	w.Feeder = feeder
	busy := w.janitorBusy
	w.mu.Unlock()
	if (now.Sub(w.lastJanitor) > 300*time.Second || (room && w.janitored)) && !busy {
		w.lastJanitor = now
		first := !w.janitored
		w.janitored = true
		w.setJanitorBusy(true)
		go func() {
			defer func() {
				w.setJanitorBusy(false)
				if first {
					select {
					case <-w.startupSwept:
					default:
						close(w.startupSwept) // the interrupted swaps are repaired: interrupted jobs may be resumed
					}
				}
			}()
			defer func() {
				if r := recover(); r != nil {
					c.Warn("", "disk cleanup failed: %v", r)
				}
			}()
			c.Sweep(first, room, false)
		}()
	}
	if now.Sub(w.lastHouse) > time.Hour {
		w.lastHouse = now
		w.Submit("house", "")
	}
	// automatic backup of the databases: once at start-up, then every N hours
	bh := config.Int(cfg, "backup.every_hours")
	if config.At(cfg, "backup.every_hours") == nil {
		bh = 24
	}
	if w.Hooks.Backup != nil && bh > 0 && (w.lastBackup.IsZero() || now.Sub(w.lastBackup) > time.Duration(bh)*time.Hour) {
		w.lastBackup = now
		go func() {
			if err := w.Hooks.Backup(); err != nil {
				c.Warn("", "automatic backup failed: %v", err)
			}
		}()
	}
}

// ---------------------------------------------------------------- inventory mirror and start-up checks

// Mirror registers every file of the inventory in the engine's table (add or refresh), detects files changed or replaced
// outside Audiograft and removes what left the library. Returns how many files were (re)analysed.
func (c *Ctx) Mirror(entries []store.Entry) int {
	cfg := c.Config()
	var P planner.Prefs
	b, _ := json.Marshal(config.At(cfg, "preferences"))
	_ = json.Unmarshal(b, &P)
	reqs := []media.Requirement{}
	for _, w := range planner.Wishes(P) {
		reqs = append(reqs, media.Requirement{Language: w.Language, Feature: w.Feature})
	}
	seen := map[string]map[string]bool{"radarr": {}, "sonarr": {}}
	n := 0
	c.followEpisodes(entries)
	interest := map[string]float64{}
	for _, e := range entries {
		if e.Interest > 0 {
			interest[e.Key] = e.Interest
		}
	}
	c.DB.KVSet("interest", interest)
	c.mu.Lock()
	c.interest = interest
	c.mu.Unlock()
	gone := map[string]bool{}
	away := func(it Item) bool { // asked once for each library: it looks at many files
		if _, asked := gone[it.App]; !asked {
			if gone[it.App] = c.libraryAway(cfg, it); gone[it.App] {
				c.Warn("", "The library of %s cannot be reached (a share or a drive that is away?): what is known of its files is kept", capital(it.App))
			}
		}
		return gone[it.App]
	}
	for _, e := range entries {
		seen[e.App][e.Key] = true
		n += c.register(cfg, P, reqs, e, away)
	}
	for app, keys := range seen {
		if len(keys) == 0 {
			continue
		}
		for _, old := range c.DB.ListItems() {
			if old.App == app && !keys[old.Key] && !busyStatus(old.Status) { // ("ready": a film Radarr lacks, found and waiting for its download)
				c.DB.DeleteItem(old.Key)
			}
		}
	}
	return n
}

// followEpisodes: Sonarr gives a file a new number each time it is replaced, and that number is the key of an episode
// here. The episode Audiograft has just improved is the same one: it keeps its history, what was measured for it, and its
// place at the end of the line, instead of coming back as a file never seen.
func (c *Ctx) followEpisodes(entries []store.Entry) {
	type ep struct{ series, season, episode int }
	now, was := map[string]bool{}, map[ep]Item{}
	for _, e := range entries {
		now[e.Key] = true
	}
	known := map[string]bool{}
	for _, it := range c.DB.ListItems() {
		known[it.Key] = true
		if it.App != "sonarr" || now[it.Key] || it.Season == nil || it.Episode == nil {
			continue
		}
		switch it.Status {
		case "queued", "running", "awaiting_approval":
			continue
		}
		was[ep{it.SeriesID, *it.Season, *it.Episode}] = it
	}
	if len(was) == 0 {
		return
	}
	for _, e := range entries {
		if e.App != "sonarr" || known[e.Key] {
			continue
		}
		if old, ok := was[ep{e.SeriesID, e.Season, e.Episode}]; ok {
			c.DB.Rekey(old.Key, e.Key)
			c.DB.UpdateItem(e.Key, F{"arr_id": e.ArrID, "search_id": e.SearchID})
			delete(was, ep{e.SeriesID, e.Season, e.Episode})
		}
	}
}

func (c *Ctx) register(cfg config.Map, P planner.Prefs, reqs []media.Requirement, e store.Entry, away func(Item) bool) int {
	it := e.Item
	f := F{"app": it.App, "arr_id": it.ArrID, "search_id": it.SearchID, "title": it.Title, "path": it.Path, "series_id": it.SeriesID,
		"orig_lang": it.OrigLang, "profile_id": it.ProfileID, "arr_score": it.ArrScore}
	if it.App == "sonarr" {
		f["season"], f["episode"] = it.Season, it.Episode
	}
	old := c.DB.GetItem(it.Key)
	lp := LocalPath(cfg, it.Path, "arr")
	st, err := os.Stat(lp)
	if err != nil && old != nil && busyStatus(old.Status) {
		return 0 // work under way, or waiting for its turn: it finds out by itself, and its downloads stay protected
	}
	if err != nil && old != nil && old.Path != it.Path && exists(LocalPath(cfg, old.Path, "arr")) {
		return 0 // it took its new name after Radarr/Sonarr had given the list: the next inventory knows it
	}
	if err != nil && old != nil && away(*old) {
		return 0
	}
	if err != nil {
		f["status"], f["note"] = "failed", "file not found - check path mapping"
		c.DB.UpsertItem(it.Key, f)
		return 0
	}
	ext := strings.ToLower(filepath.Ext(lp))
	ok := false
	for _, x := range MuxExt {
		ok = ok || x == ext
	}
	if !ok {
		f["status"] = "skipped"
		f["note"] = fmt.Sprintf("this file is '%s': mkvmerge cannot read that container, so Audiograft cannot rebuild it", or(ext, "without extension"))
		c.DB.UpsertItem(it.Key, f)
		return 0
	}
	same := old != nil && old.Size == st.Size() && int64(old.MTime) == st.ModTime().Unix()
	// work that failed keeps its waiting time; only a file the inventory itself could not see or read is judged again
	if same && old.Status != "new" && (old.Status != "failed" || old.Current != "" && !strings.HasPrefix(old.Note, "file not found") || c.replaceAsked(*old) != "") {
		c.DB.RefreshItem(it.Key, F{"title": it.Title, "path": it.Path, "profile_id": it.ProfileID, "orig_lang": it.OrigLang, "arr_score": it.ArrScore})
		return 0
	}
	if e.Error != "" || (e.Video == nil && len(e.Audio) == 0) {
		f["status"], f["note"] = "failed", or(e.Error, "the file could not be read")
		c.DB.UpsertItem(it.Key, f)
		return 0
	}
	mi := &media.Info{Duration: e.Duration, Size: st.Size(), Audio: e.Audio, Video: e.Video}
	f["size"], f["mtime"], f["current"] = st.Size(), float64(st.ModTime().UnixNano())/1e9, string(mi.Summary())
	missing := media.MissingRequirements(e.Audio, reqs, it.OrigLang)
	var reasons []string
	for _, r := range missing {
		reasons = append(reasons, r.Language+" "+r.Feature)
	}
	V := P.Video
	if e.Video != nil {
		if len(V.CodecOrder) > 0 && e.Video.Codec != V.CodecOrder[0] {
			reasons = append(reasons, fmt.Sprintf("video is %s, you prefer %s", e.Video.Codec, V.CodecOrder[0]))
		}
		reasons = append(reasons, planner.BannedReasons(V, vidOf(e.Video))...)
	}
	status := "satisfied"
	if len(reasons) > 0 {
		status = "wanted"
	}
	if old != nil && (old.Status == "queued" || old.Status == "running" || old.Status == "awaiting_approval") {
		status = old.Status
	}
	if old != nil && old.Size != 0 && !same {
		f["checked"], f["available"] = 0, nil // the file changed under us (e.g. Radarr upgraded it): look again
		c.DB.AddHistory(it.Key, "file_changed", "the file was replaced from outside Audiograft")
		if c.builtHere(*old) { // counted, to know whether Radarr/Sonarr undo the work
			c.DB.AddHistory(it.Key, "undone", fmt.Sprintf("%s replaced the file Audiograft had built by '%s'", capital(it.App), short(filepath.Base(lp), 120)))
			c.Warn(it.Key, "%s replaced the file Audiograft had built by '%s'", capital(it.App), short(filepath.Base(lp), 120))
		}
	}
	if same && strings.HasPrefix(old.Note, "file not found") { // it was away for a moment: what the last search said of it is lost
		f["checked"] = 0
	}
	f["status"], f["wanted"], f["note"] = status, strings.Join(reasons, ", "), ""
	c.DB.UpsertItem(it.Key, f)
	return 1
}

// RunPreflight: the start-up checks. Everything Audiograft needs before it searches; slow or failing steps are shown live.
func (c *Ctx) RunPreflight() bool {
	cfg := c.Config()
	rows := []PreflightRow{}
	c.setPreflight(Preflight{State: "running", Checks: rows})
	add := func(id, name string, fn func() (string, error)) {
		d, err := fn()
		r := PreflightRow{ID: id, Name: name, OK: err == nil, Detail: d}
		if err != nil {
			r.Detail = short(err.Error(), 300)
		}
		rows = append(rows, r)
		c.setPreflight(Preflight{State: "running", Checks: rows})
	}
	on := 0
	for _, k := range []string{"radarr", "sonarr"} {
		if !config.Bool(cfg, k+".enabled") {
			continue
		}
		on++
		a := c.Arr(k)
		name := capital(k)
		sample := "The.Matrix.1999.1080p.BluRay.x264-GROUP"
		if k == "sonarr" {
			sample = "Breaking.Bad.S01E01.1080p.BluRay.x264-GROUP"
		}
		add(k+".status", name+": answers", func() (string, error) { return a.Status() })
		if !rows[len(rows)-1].OK {
			continue
		}
		add(k+".parse", name+": reads a release name and gives its score", func() (string, error) {
			p, err := a.Parse(sample)
			if err != nil {
				return "", err
			}
			if p == nil || p.Score == nil {
				return "", fmt.Errorf("%s did not give a score for a sample release name", name)
			}
			return fmt.Sprintf("scores a release name (sample score %d)", *p.Score), nil
		})
		add(k+".profiles", name+": quality profiles and custom formats", func() (string, error) {
			p, err := a.QualityProfiles()
			if err != nil {
				return "", err
			}
			cf, err := a.CustomFormats()
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("%d profiles, %d custom formats", len(p), len(cf)), nil
		})
	}
	if on == 0 {
		rows = append(rows, PreflightRow{ID: "none", Name: "Radarr / Sonarr", Detail: "Neither is enabled: turn one on in Settings, press Test, then Save"})
	}
	for _, t := range []string{"ffprobe", "mkvmerge", "ffmpeg"} {
		add("tool."+t, "Tool "+t, func() (string, error) {
			p := media.Exe(t)
			if _, err := exec.LookPath(p); err != nil && !filepath.IsAbs(p) {
				return "", fmt.Errorf("missing: %s", t)
			}
			return p, nil
		})
	}
	ok, down := true, map[string]string{} // Radarr or Sonarr -> what it did not do
	for _, r := range rows {
		if app, _, _ := strings.Cut(r.ID, "."); !r.OK && on == 2 && (app == "radarr" || app == "sonarr") {
			down[app] = r.Detail
			continue
		}
		ok = ok && r.OK
	}
	if len(down) == 2 {
		ok = false
	} else if ok {
		for app, why := range down { // one of the two is enough to begin: the files of the other wait
			c.serviceAway(&Away{capital(app), why})
		}
	}
	state := "failed"
	if ok {
		state = "ok"
	}
	c.setPreflight(Preflight{State: state, Checks: rows, Finished: Now()})
	if ok && len(down) == 0 {
		c.Log("", "Start-up checks: all good")
	} else if !ok {
		var bad []string
		for _, r := range rows {
			if !r.OK {
				bad = append(bad, r.Name+": "+r.Detail)
			}
		}
		c.Err("", "Start-up checks: FAILED - %s", strings.Join(bad, "; "))
	}
	return ok
}

// stuckAfter is how long a file may stay in one step without any sign of life before it is reported (minutes).
func (w *Worker) stuckAfter(kind string) time.Duration {
	m := config.Float(w.c.Config(), "watchdog_minutes")
	if m <= 0 {
		m = 30
	}
	if kind == "prepare" {
		m = min(m, 10)
	}
	return time.Duration(m * float64(time.Minute))
}

// StuckFor is how long a running file has shown no sign of life, when that is longer than the limit (0 = fine).
func (w *Worker) StuckFor(kind, key string) time.Duration {
	_, moved, ok := w.c.StepClock(key)
	if !ok {
		return 0
	}
	if d := time.Since(moved); d > w.stuckAfter(kind) {
		return d
	}
	return 0
}

// FrozenAfter: an assembly without any movement for that long will not end by itself.
const FrozenAfter = 2 * time.Hour

// Frozen is true when files are being assembled and none of them has moved for a very long time.
func (w *Worker) Frozen() bool {
	hours := config.Or(w.c.Config(), "after.frozen_hours", FrozenAfter.Hours())
	if hours <= 0 {
		return false
	}
	frozenAfter := time.Duration(hours * float64(time.Hour))
	w.mu.Lock()
	var keys []string
	for t := range w.running {
		if t.Kind == "finalize" {
			keys = append(keys, t.Key)
		}
	}
	w.mu.Unlock()
	for _, k := range keys {
		if _, moved, ok := w.c.StepClock(k); !ok || time.Since(moved) < frozenAfter {
			return false
		}
	}
	return len(keys) > 0
}

// mediaToolRuns looks for a media program at work (the image has no pgrep).
func mediaToolRuns() bool {
	l, _ := filepath.Glob("/proc/[0-9]*/comm")
	for _, p := range l {
		b, _ := os.ReadFile(p)
		switch strings.TrimSpace(string(b)) {
		case "mkvmerge", "ffmpeg", "ffprobe", "mediainfo":
			return true
		}
	}
	return false
}

// watchdog looks at every running file: one that has shown nothing for too long is reported once, with a first
// diagnosis (is a media tool still working on it, or is everything silent?).
func (w *Worker) watchdog() {
	w.mu.Lock()
	var tags []tag
	for t := range w.running {
		if t.Kind == "prepare" || t.Kind == "process" || t.Kind == "finalize" {
			tags = append(tags, t)
		}
	}
	if w.warned == nil {
		w.warned = map[string]bool{}
	}
	w.mu.Unlock()
	for _, t := range tags {
		d := w.StuckFor(t.Kind, t.Key)
		w.mu.Lock()
		was := w.warned[t.Kind+"|"+t.Key]
		if d == 0 {
			delete(w.warned, t.Kind+"|"+t.Key)
		} else {
			w.warned[t.Kind+"|"+t.Key] = true
		}
		w.mu.Unlock()
		if d == 0 || was {
			continue
		}
		it := w.c.DB.GetItem(t.Key)
		step := ""
		if it != nil {
			step = it.Step
		}
		diag := "no media tool is running: it looks jammed (the button Cancel starts it again from zero)"
		if mediaToolRuns() {
			diag = "a media tool is still working (a slow disk or a very large file?)"
		}
		w.c.Warn(t.Key, "No progress for %d min in the %s step '%s': %s", int(d.Minutes()), t.Kind, short(step, 60), diag)
		w.c.DB.AddHistory(t.Key, "stuck", fmt.Sprintf("%d min without progress at '%s': %s", int(d.Minutes()), short(step, 60), diag))
	}
}

func (w *Worker) atLeastOneInRound() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.CycleTotal < 1 {
		w.CycleTotal = 1
	}
}

func (w *Worker) setJanitorBusy(v bool) {
	w.mu.Lock()
	w.janitorBusy = v
	w.mu.Unlock()
}

// orderName is the name a person reads for a stored order of the files.
func orderName(o string) string {
	if n, ok := map[string]string{"worth": "Best gain first, the most watched titles before the others", "worst_video": "Worst video first", "lowest_score": "Lowest score first", "oldest": "Checked longest ago first",
		"lossy_only": "Lossy audio first", "one_language": "Fewest languages first", "biggest": "Biggest files first", "smallest": "Smallest files first",
		"bitrate_high": "Highest bit rate first", "bitrate_low": "Lowest bit rate first", "alphabetical": "Alphabetical"}[o]; ok {
		return n
	}
	return o
}
