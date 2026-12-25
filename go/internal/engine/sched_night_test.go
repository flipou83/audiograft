//go:build cgo

package engine

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/store"
)

// dueNow says whether the preparation line would take this file by itself.
func dueNow(c *Ctx, key string) bool {
	for _, i := range c.DB.DueItems(Now() - recheckDays(c.Config())*86400) {
		if i.Key == key {
			return true
		}
	}
	return false
}

// A file that failed is being tried again when the program restarts (an automatic update): the new try is not lost. It
// used to come back as "wanted" with the date of its failure, that is, not looked at again before three months.
func TestARetryInterruptedByARestartIsNotLost(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film", "path": "/x.mkv", "status": "no_source", "note": "not enough free disk space next to the file", "checked": Now() - 1000})
	w := NewWorker(c, Hooks{})
	w.Submit("prepare", "radarr-1") // what autoRetry does
	c.DB.ResetStale()               // the restart
	if it := c.DB.GetItem("radarr-1"); it.Status != "wanted" || !dueNow(c, "radarr-1") {
		t.Fatalf("status %s, checked %.0f s ago: nothing will look at it", it.Status, Now()-it.Checked)
	}
}

// The same when a service goes away during the new try.
func TestARetryInterruptedByAnOutageIsNotLost(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film", "path": "/x.mkv", "status": "running", "checked": Now() - 1000})
	c.RunGuarded("radarr-1", func(string) error { return &Away{"Radarr", "restarting"} })
	if it := c.DB.GetItem("radarr-1"); it.Status != "wanted" || !dueNow(c, "radarr-1") {
		t.Fatalf("status %s, checked %.0f s ago: nothing will look at it", it.Status, Now()-it.Checked)
	}
}

// A kill between "the assembly is in line" and "the download job is over" leaves both jobs written down: only the assembly
// goes on, or the search would throw away the downloads that it is using.
func TestOneFileIsResumedOnce(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film", "path": "/x.mkv", "status": "queued", "plan": "{}"})
	c.DB.JobAdd("process", "radarr-1")
	c.DB.JobState("process", "radarr-1", "running")
	c.DB.JobAdd("finalize", "radarr-1")
	w := NewWorker(c, Hooks{})
	w.heavy.Lock() // the assembly stays in line
	defer w.heavy.Unlock()
	w.resume()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.queued[tag{"process", "radarr-1"}] || !w.queued[tag{"finalize", "radarr-1"}] {
		t.Fatalf("resumed: %v", w.queued)
	}
}

// An assembly whose plan is gone is not resumed: the file goes back in line instead of staying "queued" for ever.
func TestAnAssemblyWithoutPlanGoesBackInLine(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film", "path": "/x.mkv", "status": "running", "checked": Now()})
	c.DB.JobAdd("finalize", "radarr-1")
	c.DB.ResetStale()
	w := NewWorker(c, Hooks{})
	w.resume()
	w.strays()
	w.strays()
	if it := c.DB.GetItem("radarr-1"); it.Status != "wanted" || !dueNow(c, "radarr-1") {
		t.Fatalf("status %s: nobody works on it and nobody will", it.Status)
	}
}

// The end of a job could not be written down (the database was held by something else for too long): the file comes back by
// itself, and a file that is really being worked on is left alone.
func TestAFileNobodyWorksOnComesBack(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film", "path": "/x.mkv", "status": "running", "checked": Now()})
	c.DB.UpsertItem("radarr-2", F{"app": "radarr", "title": "Busy", "path": "/y.mkv", "status": "running"})
	w := NewWorker(c, Hooks{})
	w.running[tag{"process", "radarr-2"}] = true
	w.lastScan, w.lastJanitor, w.lastHouse, w.lastDoctor, w.janitored = time.Now(), time.Now(), time.Now(), time.Now(), true
	c.setPreflight(Preflight{State: "ok"})
	for i := 0; i < 2; i++ {
		w.lastRetry = time.Time{}
		w.schedule()
	}
	if a, b := c.DB.GetItem("radarr-1"), c.DB.GetItem("radarr-2"); a.Status != "wanted" || !dueNow(c, "radarr-1") || b.Status != "running" {
		t.Fatalf("%s, %s", a.Status, b.Status)
	}
}

// The start-up checks change nothing: they need not wait for the assemblies under way.
func TestTheChecksDoNotWaitForTheAssemblies(t *testing.T) {
	c, _ := newTestCtx(t)
	w := NewWorker(c, Hooks{})
	w.heavy.RLock() // an assembly
	defer w.heavy.RUnlock()
	done := make(chan bool)
	go func() { w.run(tag{"preflight", ""}); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the checks wait for the assembly, and all the searches wait for the checks")
	}
}

// The clock of a server without a battery is set back a few hours once the network is there: the failed checks are tried
// again all the same.
func TestFailedChecksAreTriedAgainAfterTheClockWentBack(t *testing.T) {
	c, _ := newTestCtx(t)
	w := NewWorker(c, Hooks{})
	w.lastScan, w.lastJanitor, w.lastHouse, w.lastDoctor, w.janitored = time.Now(), time.Now(), time.Now(), time.Now(), true
	c.setPreflight(Preflight{State: "failed", Finished: Now() + 5*3600})
	w.schedule()
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.queued[tag{"preflight", ""}] {
		t.Fatal("nothing starts before the clock has caught up")
	}
}

// "Start again from zero" from inside a job: the end of the old job must not erase the marks of the new one.
func TestTheNewJobKeepsItsMark(t *testing.T) {
	c, dir := newTestCtx(t)
	w := NewWorker(c, Hooks{})
	tg := tag{"process", "radarr-1"}
	asked := make(chan bool, 2)
	end := make(chan bool)
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if n++; n == 1 { // the old job asks: it is told to start again, and an idle thread takes the new job at once
			w.SubmitAgain("process", "radarr-1")
			go w.run(<-w.q)
			<-asked
		} else if n == 2 { // the new job is at work
			asked <- true
			<-end
		}
		http.Error(rw, "no", 404)
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "arr_id": 1, "title": "Film", "path": filepath.Join(dir, "gone", "x.mkv"), "status": "queued"})
	c.DB.JobAdd("process", "radarr-1")
	w.queued[tg] = true
	w.run(tg)
	w.mu.Lock()
	marked := w.running[tg]
	w.mu.Unlock()
	open := len(c.DB.JobsOpen())
	close(end)
	for !w.NothingRunning() {
		time.Sleep(10 * time.Millisecond)
	}
	if !marked || open != 1 {
		t.Fatalf("the new job runs; marked as running: %v, jobs written down: %d", marked, open)
	}
}

// Somebody pauses a film for the night: the assembly that waits for the end of the film must not hold an inventory, and with
// it every search and every download.
func TestAnInventoryDoesNotWaitForTheEndOfAFilm(t *testing.T) {
	c, dir := newTestCtx(t)
	p := filepath.Join(dir, "lib", "Film.mkv")
	write(t, p, "x")
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film", "path": p, "status": "queued", "plan": "{}"})
	var over atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if over.Load() {
			_, _ = w.Write([]byte("[]"))
			return
		}
		fmt.Fprintf(w, `[{"NowPlayingItem":{"Path":%q}}]`, p)
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"jellyfin": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
	scanned := make(chan bool, 1)
	w := NewWorker(c, Hooks{Scan: func() error { scanned <- true; return nil }})
	defer w.Stop()
	c.setPreflight(Preflight{State: "ok"})
	c.Sleep = func(time.Duration) { time.Sleep(20 * time.Millisecond) }
	waiting := make(chan error, 1)
	go func() { // what run does for an assembly
		tg := tag{"finalize", "radarr-1"}
		w.heavy.RLock()
		w.mu.Lock()
		w.running[tg] = true
		w.mu.Unlock()
		err := c.waitWatched(*c.DB.GetItem("radarr-1"), p)
		w.mu.Lock()
		delete(w.running, tg)
		w.mu.Unlock()
		w.heavy.RUnlock()
		waiting <- err
	}()
	time.Sleep(100 * time.Millisecond)
	go w.run(tag{"scan", ""})
	select {
	case <-scanned:
	case <-time.After(3 * time.Second):
		t.Error("the inventory waits for the end of the film")
	}
	over.Store(true)
	select {
	case <-waiting:
	case <-time.After(20 * time.Second):
		t.Fatal("the assembly never went on")
	}
}

// Ten films in line for the video check are hours of waiting: an inventory passes while they wait, not after the last one.
func TestAnInventoryDoesNotWaitForTheWholeLine(t *testing.T) {
	c, _ := newTestCtx(t)
	defer func(d time.Duration) { checkTick = d }(checkTick)
	checkTick = 20 * time.Millisecond
	w := NewWorker(c, Hooks{})
	c.checks.try("another film", "", true) // at the front
	entered := make(chan bool)
	go func() { // an assembly that waits for its turn
		tg := tag{"finalize", "radarr-1"}
		w.heavy.RLock()
		defer w.heavy.RUnlock()
		w.mu.Lock()
		w.running[tg] = true
		w.mu.Unlock()
		c.checks.enter(c, "radarr-1", "", true, one, func(int, int) {})
		close(entered)
	}()
	time.Sleep(100 * time.Millisecond)
	passed := make(chan bool)
	go func() { w.heavy.Lock(); defer w.heavy.Unlock(); close(passed) }() // an inventory
	select {
	case <-passed:
	case <-time.After(2 * time.Second):
		t.Fatal("the inventory waits for the whole line")
	}
	c.checks.free("another film")
	<-entered
}

// While a service is away, the files that failed keep their tries: each one would only meet the same silence.
func TestAnOutageDoesNotUseUpTheTries(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film", "path": "/x.mkv", "status": "failed", "note": "connection refused", "checked": Now()})
	_ = c.DB.x("UPDATE items SET updated=?", Now()-86400)
	_ = c.Cfg.Update(config.Map{"auto_search": true, "search_confirmed": true})
	w := NewWorker(c, Hooks{})
	w.lastScan = time.Now()
	c.setPreflight(Preflight{State: "ok"})
	c.serviceAway(&Away{"Radarr", "restarting"})
	w.autoRetry(c.Config())
	if it := c.DB.GetItem("radarr-1"); it.FailCount != 0 || it.Status != "failed" {
		t.Fatalf("%s, %d tries used", it.Status, it.FailCount)
	}
}

// With an inventory every N minutes, a start reads the libraries once, after the checks.
func TestAStartReadsTheLibrariesOnce(t *testing.T) {
	c, _ := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"scan_interval_minutes": float64(60)})
	w := NewWorker(c, Hooks{})
	w.lastJanitor, w.lastHouse, w.lastDoctor, w.janitored = time.Now(), time.Now(), time.Now(), true
	w.schedule()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.queued[tag{"scan", ""}] || !w.queued[tag{"preflight", ""}] {
		t.Fatalf("in line: %v", w.queued)
	}
}

// Three bad downloads in a quarter of an hour are one bad moment: one download less, not one less every twenty seconds.
func TestABadMomentTakesOneDownloadAway(t *testing.T) {
	c, _ := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"concurrency": float64(6)})
	w := NewWorker(c, Hooks{})
	for i := 0; i < 3; i++ {
		c.DB.AddChange("radarr-1", "failed", Change{Note: "download failed: Aborted, cannot be completed"})
	}
	for i := 0; i < 5; i++ {
		w.tune.last = time.Time{}
		w.tuneQueues(c.Config())
	}
	if n := w.effDownloads(); n != 5 {
		t.Fatalf("%d downloads at a time", n)
	}
}

// Reading the whole library again takes hours: the films whose versions are all here are assembled meanwhile.
func TestTheAssembliesGoOnDuringAnInventory(t *testing.T) {
	c, dir := newTestCtx(t)
	reading, end := make(chan bool), make(chan bool)
	var list []store.Entry
	w := NewWorker(c, Hooks{Scan: func() error { close(reading); <-end; return nil }, Entries: func(string) []store.Entry { return list }})
	c.setPreflight(Preflight{State: "ok"})
	old, now := filepath.Join(dir, "lib", "Film", "Film.mkv"), filepath.Join(dir, "lib", "Film", "Film AudioGraft.mkv")
	write(t, old, "x")
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film", "path": old, "status": "queued", "size": 1, "mtime": 5})
	e := store.Entry{Status: "analysed"}
	e.Key, e.App, e.Title, e.Path, e.Size = "radarr-1", "radarr", "Film", old, 1
	list = append(list, e) // read before the film changed its name
	over := make(chan bool)
	go func() { w.run(tag{"scan", ""}); close(over) }()
	<-reading
	built := make(chan bool)
	go func() { w.run(tag{"finalize", "radarr-1"}); close(built) }() // (without a plan it ends at once)
	select {
	case <-built:
	case <-time.After(3 * time.Second):
		t.Error("the assembly waits for the end of the inventory")
	}
	if err := os.Rename(old, now); err != nil { // what an assembly does
		t.Fatal(err)
	}
	c.DB.UpdateItem("radarr-1", F{"status": "done", "path": now})
	close(end)
	<-over
	if it := c.DB.GetItem("radarr-1"); it.Status != "done" || it.Path != now {
		t.Errorf("the inventory brought the old name back: %s %s %s", it.Status, it.Note, it.Path)
	}
}
