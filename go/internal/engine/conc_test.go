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
