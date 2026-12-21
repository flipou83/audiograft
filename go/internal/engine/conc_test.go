package engine

import (
	"fmt"

	"github.com/flipou83/audiograft/internal/config"
	"testing"
	"time"
)

// The preparation line keeps two lines of work per allowed preparation worker (4 by default), nothing more.
func TestPreparationLineFollowsItsWorkers(t *testing.T) {
	c, _ := newTestCtx(t)
	for i := 0; i < 20; i++ {
		c.DB.UpsertItem(fmt.Sprintf("radarr:%d", i), F{"app": "radarr", "title": fmt.Sprint("Film", i), "path": "/x.mkv", "status": "wanted"})
	}
	w := NewWorker(c, Hooks{})
	_ = c.Cfg.Update(config.Map{"auto_search": true, "search_confirmed": true, "prepare_workers": float64(1)})
	w.lastScan = time.Now()
	c.Preflight.State = "ok"
	w.feed(c.Config())
	if len(w.queued) != 2 {
		t.Fatalf("one preparation worker: %d queued", len(w.queued))
	}
	_ = c.Cfg.Update(config.Map{"prepare_workers": float64(4)})
	w.feed(c.Config())
	if len(w.queued) != 8 {
		t.Fatalf("four preparation workers: %d queued", len(w.queued))
	}
	for tg := range w.queued {
		if tg.Kind != "prepare" {
			t.Fatalf("a download started without preparation: %v", tg)
		}
	}
}

// Downloads only start from files whose preparation is finished ('ready'), as many as there are download workers.
func TestDownloadsOnlyStartFromPreparedFiles(t *testing.T) {
	c, _ := newTestCtx(t)
	for i := 0; i < 6; i++ {
		c.DB.UpsertItem(fmt.Sprintf("radarr:%d", i), F{"app": "radarr", "title": fmt.Sprint("Film", i), "path": "/x.mkv", "status": "ready"})
	}
	c.DB.UpsertItem("radarr:99", F{"app": "radarr", "title": "Not prepared", "path": "/x.mkv", "status": "wanted"})
	w := NewWorker(c, Hooks{})
	_ = c.Cfg.Update(config.Map{"auto_search": true, "search_confirmed": true, "concurrency": float64(4)})
	w.lastScan = time.Now()
	c.Preflight.State = "ok"
	w.feed(c.Config())
	n := 0
	for tg := range w.queued {
		if tg.Kind == "process" {
			n++
			if tg.Key == "radarr:99" {
				t.Fatal("an unprepared file was downloaded")
			}
		}
	}
	if n != 4 {
		t.Fatalf("%d downloads started, want 4", n)
	}
}

// Four preparation workers must not all take episodes of the same season: they would only wait for each other.
func TestPreparationSpreadsOverDifferentSeasons(t *testing.T) {
	c, _ := newTestCtx(t)
	s1 := 1
	for i := 0; i < 5; i++ {
		c.DB.UpsertItem(fmt.Sprintf("sonarr:%d", i), F{"app": "sonarr", "title": fmt.Sprint("Ep", i), "path": "/x.mkv", "status": "wanted", "series_id": 7, "season": s1})
	}
	for i := 0; i < 3; i++ {
		c.DB.UpsertItem(fmt.Sprintf("radarr:%d", i), F{"app": "radarr", "title": fmt.Sprint("Film", i), "path": "/x.mkv", "status": "wanted"})
	}
	_ = c.Cfg.Update(config.Map{"auto_search": true, "search_confirmed": true})
	w := NewWorker(c, Hooks{})
	w.lastScan = time.Now()
	c.Preflight.State = "ok"
	w.feed(c.Config())
	eps := 0
	for tg := range w.queued {
		if len(tg.Key) > 6 && tg.Key[:6] == "sonarr" {
			eps++
		}
	}
	if len(w.queued) != 4 || eps != 1 {
		t.Fatalf("queued %d, episodes %d (want 4 and 1)", len(w.queued), eps)
	}
}

// "Series first" and the alphabetical order decide which file is prepared first.
func TestPreparationOrderAndPriority(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "Zorro", "path": "/x.mkv", "status": "wanted"})
	c.DB.UpsertItem("radarr:2", F{"app": "radarr", "title": "Alpha", "path": "/x.mkv", "status": "wanted"})
	c.DB.UpsertItem("sonarr:1", F{"app": "sonarr", "title": "Show S01E01", "path": "/x.mkv", "status": "wanted", "series_id": 1, "season": 1})
	w := NewWorker(c, Hooks{})
	_ = c.Cfg.Update(config.Map{"search_order": "alphabetical", "search_priority": "series"})
	got := w.order(c.DB.DueItems(Now()+1), false)
	if got[0].Key != "sonarr:1" || got[1].Key != "radarr:2" || got[2].Key != "radarr:1" {
		t.Fatalf("order %v %v %v", got[0].Key, got[1].Key, got[2].Key)
	}
}

// A running file keeps its worker box number; a freed number is reused.
func TestSlotsAreStable(t *testing.T) {
	c, _ := newTestCtx(t)
	w := NewWorker(c, Hooks{})
	w.mu.Lock()
	w.slots = map[string]int{"a": 1, "b": 2, "c": 3}
	delete(w.slots, "b")
	w.mu.Unlock()
	s := w.Status()["slots"].(map[string]int)
	if s["a"] != 1 || s["c"] != 3 || len(s) != 2 {
		t.Fatalf("slots %v", s)
	}
}

func TestTimingsAddUp(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.AddTiming("dl:download", 10)
	c.DB.AddTiming("dl:download", 30)
	c.DB.AddTiming("dl:post", 5)
	got := c.DB.Timings()
	if len(got) != 2 || got[0].Phase != "dl:download" || got[0].N != 2 || got[0].Total != 40 || got[0].Max != 30 {
		t.Fatalf("%+v", got)
	}
}

// A prepared file becomes 'ready' (and is left alone by the preparation line until it has been downloaded).
func TestPreparedFileBecomesReady(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "Film", "path": "/x.mkv", "status": "running"})
	c.RunGuarded("radarr:1", func(string) error { return &Prepared{Msg: "codec: h264 -> av1"} })
	it := c.DB.GetItem("radarr:1")
	if it.Status != "ready" || len(c.DB.ReadyItems()) != 1 || len(c.DB.DueItems(Now()+1)) != 0 {
		t.Fatalf("status %s", it.Status)
	}
}

// The search written down by the preparation is read back: the download does not search again.
func TestStoredReleasesComeBack(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "Film", "path": "/x.mkv", "status": "ready"})
	c.DB.SaveRelease("radarr:1", Rel{GUID: "g1", Title: "Film.2020.1080p.WEB-DL.x265", Protocol: "usenet", Size: 5e9, DownloadURL: "http://x/nzb"})
	if !c.loadStoredReleases("radarr:1") {
		t.Fatal("nothing read back")
	}
	r, ok := c.RelCache.Get("radarr:1")
	if !ok || len(r) != 1 || r[0].GUID != "g1" || r[0].DownloadURL != "http://x/nzb" || r[0].Protocol != "usenet" {
		t.Fatalf("%+v", r)
	}
}

// A download that is only being repaired/unpacked frees its place: another file starts downloading meanwhile.
func TestUnpackingFreesADownloadSlot(t *testing.T) {
	c, _ := newTestCtx(t)
	for i := 0; i < 8; i++ {
		c.DB.UpsertItem(fmt.Sprintf("radarr:%d", i), F{"app": "radarr", "title": fmt.Sprint("Film", i), "path": "/x.mkv", "status": "ready"})
	}
	w := NewWorker(c, Hooks{})
	_ = c.Cfg.Update(config.Map{"auto_search": true, "search_confirmed": true, "concurrency": float64(2)})
	w.lastScan = time.Now()
	c.Preflight.State = "ok"
	w.feed(c.Config())
	if len(w.queued) != 2 {
		t.Fatalf("%d started, want 2", len(w.queued))
	}
	// both are now running; one of them is being unpacked
	w.mu.Lock()
	for tg := range w.queued {
		w.running[tg] = true
		delete(w.queued, tg)
	}
	w.mu.Unlock()
	var first string
	for tg := range w.running {
		first = tg.Key
		break
	}
	w.SetPost(first, true)
	if w.downloadLimit() != 3 {
		t.Fatalf("limit %d, want 3", w.downloadLimit())
	}
	w.feed(c.Config())
	if len(w.queued) != 1 {
		t.Fatalf("a new download should start while one is unpacking: %d queued", len(w.queued))
	}
	w.SetPost(first, false)
	if w.downloadLimit() != 2 {
		t.Fatal("the place must come back once unpacking is over")
	}
}

// An update may start at once when the only things running are downloads; a search or an assembly makes it wait.
func TestOnlyDownloadingLetsAnUpdateGoAhead(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "A", "path": "/x.mkv", "status": "running", "step": StepUsenet})
	c.DB.UpsertItem("radarr:2", F{"app": "radarr", "title": "B", "path": "/y.mkv", "status": "running", "step": "Assembling"})
	w := NewWorker(c, Hooks{})
	if w.OnlyDownloading() {
		t.Fatal("nothing runs: there is nothing to interrupt")
	}
	w.running[tag{"process", "radarr:1"}] = true
	if !w.OnlyDownloading() {
		t.Fatal("a download alone must let the update go ahead")
	}
	w.running[tag{"process", "radarr:2"}] = true
	if w.OnlyDownloading() {
		t.Fatal("a file at its assembly step must be waited for")
	}
	delete(w.running, tag{"process", "radarr:2"})
	w.queued[tag{"finalize", "radarr:3"}] = true
	if w.OnlyDownloading() {
		t.Fatal("an assembly in line must be waited for")
	}
}

func TestSabPausedForUpdateIsResumedAfterRestart(t *testing.T) {
	c, _ := newTestCtx(t)
	sabResumeEvery = time.Millisecond
	c.DB.KVSet(kvSabPaused, true)
	c.ResumeSabAfterUpdate() // SABnzbd is not configured here: it tries, then gives up without crashing
}
