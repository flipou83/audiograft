package engine

import (
	"fmt"

	"github.com/flipou83/audiograft/internal/config"
	"testing"
	"time"
)

// With "concurrency" at 4 the feeder must keep four files in line, and lowering it must not start more.
func TestFeederFillsEveryAllowedWorker(t *testing.T) {
	c, _ := newTestCtx(t)
	for i := 0; i < 10; i++ {
		c.DB.UpsertItem(fmt.Sprintf("radarr:%d", i), F{"app": "radarr", "title": fmt.Sprint("Film", i), "path": "/x.mkv", "status": "wanted"})
	}
	w := NewWorker(c, Hooks{})
	_ = c.Cfg.Update(config.Map{"auto_search": true, "search_confirmed": true, "concurrency": 1})
	cfg := c.Config()
	w.lastScan = time.Now()
	c.Preflight.State = "ok"
	w.feed(cfg)
	if len(w.queued) != 1 {
		t.Fatalf("one worker: %d queued", len(w.queued))
	}
	_ = c.Cfg.Update(config.Map{"concurrency": float64(4)})
	w.feed(c.Config())
	if len(w.queued) != 4 {
		t.Fatalf("four workers: %d queued", len(w.queued))
	}
}

// Four workers must not all take episodes of the same season: they would only wait for each other.
func TestFeederSpreadsWorkersOverDifferentSeasons(t *testing.T) {
	c, _ := newTestCtx(t)
	s1 := 1
	for i := 0; i < 5; i++ {
		c.DB.UpsertItem(fmt.Sprintf("sonarr:%d", i), F{"app": "sonarr", "title": fmt.Sprint("Ep", i), "path": "/x.mkv", "status": "wanted", "series_id": 7, "season": s1})
	}
	for i := 0; i < 3; i++ {
		c.DB.UpsertItem(fmt.Sprintf("radarr:%d", i), F{"app": "radarr", "title": fmt.Sprint("Film", i), "path": "/x.mkv", "status": "wanted"})
	}
	_ = c.Cfg.Update(config.Map{"auto_search": true, "search_confirmed": true, "concurrency": float64(4)})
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
