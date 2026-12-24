// Package jobs runs what happens in the background: the inventory of the libraries, the reading of each file, and the
// refresh of the local copy of the Radarr/Sonarr scoring system (at every start-up, then every N hours).
package jobs

import (
	"errors"
	"fmt"
	"log"
	"os"
	"sync"
	"time"

	"github.com/flipou83/audiograft/internal/arr"
	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/scoring"
	"github.com/flipou83/audiograft/internal/store"
)

// Runner owns the background work.
type Runner struct {
	Cfg     *config.Settings
	Store   *store.Store
	Scoring *scoring.Store

	mu          sync.Mutex
	scoringRun  bool
	scanRun     bool
	scan        ScanInfo
	logs        []LogLine
	lastScoring time.Time
	stop        chan struct{}
}

// ScanInfo is what the page shows while the inventory runs.
type ScanInfo struct {
	Running  bool    `json:"running"`
	Note     string  `json:"note"`
	Total    int     `json:"total"`
	Done     int     `json:"done"`
	Started  float64 `json:"started"`
	Finished float64 `json:"finished"`
	Error    string  `json:"error"`
}

// LogLine is one line of the activity log.
type LogLine struct {
	TS    float64 `json:"ts"`
	Level string  `json:"level"`
	Msg   string  `json:"msg"`
}

// New builds a runner.
func New(cfg *config.Settings, st *store.Store, sc *scoring.Store) *Runner {
	return &Runner{Cfg: cfg, Store: st, Scoring: sc, stop: make(chan struct{})}
}

func now() float64 { return float64(time.Now().UnixNano()) / 1e9 }

// Log adds a line to the activity log (the newest 300 are kept).
func (r *Runner) Log(level, format string, a ...any) {
	line := LogLine{TS: now(), Level: level, Msg: fmt.Sprintf(format, a...)}
	log.Printf("[%s] %s", level, line.Msg)
	r.mu.Lock()
	r.logs = append([]LogLine{line}, r.logs...)
	if len(r.logs) > 300 {
		r.logs = r.logs[:300]
	}
	r.mu.Unlock()
}

// Logs returns the activity log, newest first.
func (r *Runner) Logs() []LogLine {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]LogLine(nil), r.logs...)
}

// ScanState returns the state of the inventory.
func (r *Runner) ScanState() ScanInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.scan
}

// ScoringBusy is true while the local copy is being refreshed.
func (r *Runner) ScoringBusy() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.scoringRun
}

func (r *Runner) client(app string) (*arr.Client, bool) {
	c := r.Cfg.Get()
	if !config.Bool(c, app+".enabled") || config.Str(c, app+".url") == "" {
		return nil, false
	}
	return arr.New(app, config.Str(c, app+".url"), config.Str(c, app+".api_key")), true
}

// RefreshScoring reads the custom formats and profiles of every enabled Radarr/Sonarr (or only one), then checks the
// copy against the scores Radarr/Sonarr gave to releases seen before. Returns false when a refresh is already running.
func (r *Runner) RefreshScoring(only string) bool {
	r.mu.Lock()
	if r.scoringRun {
		r.mu.Unlock()
		return false
	}
	r.scoringRun = true
	r.mu.Unlock()
	go func() {
		defer func() { r.mu.Lock(); r.scoringRun = false; r.mu.Unlock() }()
		for _, app := range []string{"radarr", "sonarr"} {
			if only != "" && only != app {
				continue
			}
			c, ok := r.client(app)
			if !ok {
				continue
			}
			changes, err := r.Scoring.Import(app, c)
			if err != nil {
				r.Log("warning", "Scoring copy: could not read %s: %v", app, err)
				continue
			}
			for _, ch := range changes {
				r.Log("info", "Scoring copy: %s", ch)
			}
			r.Scoring.Verify(app, r.Store, 300)
		}
	}()
	return true
}

// ImportFrom copies the scoring system of one application using the given connection (used by the Test button, whose
// values may not be saved yet).
func (r *Runner) ImportFrom(app string, c *arr.Client) {
	r.mu.Lock()
	if r.scoringRun {
		r.mu.Unlock()
		return
	}
	r.scoringRun = true
	r.mu.Unlock()
	go func() {
		defer func() { r.mu.Lock(); r.scoringRun = false; r.mu.Unlock() }()
		if _, err := r.Scoring.Import(app, c); err != nil {
			r.Log("warning", "Scoring copy: could not read %s: %v", app, err)
			return
		}
		r.Scoring.Verify(app, r.Store, 300)
	}()
}

// Scan reads the lists of files of Radarr/Sonarr, then opens every new or changed file to see what is inside.
func (r *Runner) Scan() bool {
	r.mu.Lock()
	if r.scanRun {
		r.mu.Unlock()
		return false
	}
	r.scanRun = true
	r.scan = ScanInfo{Running: true, Started: now(), Note: "asking for the list of files..."}
	r.mu.Unlock()
	go func() {
		err := r.runScan()
		r.mu.Lock()
		r.scanRun = false
		r.scan.Running, r.scan.Finished = false, now()
		if err != nil {
			r.scan.Error = err.Error()
		}
		r.mu.Unlock()
		if err != nil {
			r.Log("error", "Scan: %v", err)
		}
	}()
	return true
}

func (r *Runner) setNote(n string) { r.mu.Lock(); r.scan.Note = n; r.mu.Unlock() }

func (r *Runner) runScan() error {
	cfg := r.Cfg.Get()
	pathMaps, _ := cfg["path_maps"].(config.Map)
	maps, _ := pathMaps["arr"].([]any)
	asked := 0
	var failed []error
	for _, app := range []string{"radarr", "sonarr"} {
		c, ok := r.client(app)
		if !ok {
			continue
		}
		asked++
		var items []arr.Item
		var err error
		if app == "radarr" {
			items, err = c.Movies(r.setNote)
		} else {
			r.setNote("Sonarr: reading the series")
			err = c.Episodes(func(it arr.Item) {
				items = append(items, it)
				if len(items)%50 == 0 {
					r.setNote(fmt.Sprintf("Sonarr: %d episodes read", len(items)))
				}
			})
		}
		if err != nil { // the other one is still read
			failed = append(failed, err)
			r.Log("warning", "Scan: %s could not be read, its files stay as they were: %v", app, err)
			continue
		}
		for i := range items {
			items[i].Path = config.MapPath(items[i].Path, maps)
		}
		a, rm, ch := r.Store.Sync(app, items)
		if n := r.Store.Away(app); n > 0 {
			r.Log("warning", "%s no longer lists %d files, all at once: is a disk missing? They are kept for 7 days", app, n)
		}
		r.Log("info", "%s: %d files (%d new, %d changed, %d gone)", app, len(items), a, ch, rm)
	}
	if asked > 0 && len(failed) == asked {
		return failed[0]
	}
	pend := r.Store.Pending()
	r.mu.Lock()
	r.scan.Total = len(pend)
	r.mu.Unlock()
	workers := max(1, min(4, config.Int(cfg, "concurrency")+1))
	jobs := make(chan store.Entry)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			o := media.DefaultOptions
			for e := range jobs {
				var mt int64
				if st, err := os.Stat(e.Path); err == nil {
					mt = st.ModTime().Unix()
				}
				info, err := media.Probe(e.Path, o)
				msg := ""
				if err != nil {
					msg = err.Error()
				}
				r.Store.Analysed(e.Key, info, mt, msg)
				r.mu.Lock()
				r.scan.Done++
				r.scan.Note = fmt.Sprintf("%d/%d files analysed", r.scan.Done, r.scan.Total)
				r.mu.Unlock()
			}
		}()
	}
	for _, e := range pend {
		jobs <- e
	}
	close(jobs)
	wg.Wait()
	return nil
}

// Start launches the scheduler: the scoring copy is read at every start-up, then every refresh_hours (0 = only at
// start-up). Call Stop to end it.
func (r *Runner) Start() {
	go func() {
		t := time.NewTicker(15 * time.Second) // the refresh is counted in hours: no need to look more often
		defer t.Stop()
		r.tick() // right at start-up: the scoring copy is read without waiting
		for {
			select {
			case <-r.stop:
				return
			case <-t.C:
				r.tick()
			}
		}
	}()
}

// Stop ends the scheduler.
func (r *Runner) Stop() { close(r.stop) }

func (r *Runner) tick() {
	cfg := r.Cfg.Get()
	if !config.Bool(cfg, "radarr.enabled") && !config.Bool(cfg, "sonarr.enabled") {
		return
	}
	hrs := config.Int(cfg, "scoring.refresh_hours")
	due := r.lastScoring.IsZero() || (hrs > 0 && time.Since(r.lastScoring) > time.Duration(hrs)*time.Hour)
	if due && r.RefreshScoring("") {
		r.lastScoring = time.Now()
	}
}

// ScanSync is Scan, but it returns when the inventory is finished (the engine's worker uses it).
func (r *Runner) ScanSync() error {
	r.Scan() // false = one is already running: wait for that one
	for {
		r.mu.Lock()
		run, err := r.scanRun, r.scan.Error
		r.mu.Unlock()
		if !run {
			if err != "" {
				return errors.New(err)
			}
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
}
