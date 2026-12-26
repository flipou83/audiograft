//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
)

func heavyWorld(t *testing.T, c *Ctx) {
	_ = c.Cfg.Update(config.Map{"preferences": config.Map{"video": config.Map{"remux_cap": config.Map{"enabled": true, "percent": 50.0}}}})
	c.DB.UpsertItem("radarr-7", F{"app": "radarr", "arr_id": 7, "title": "A Prophet", "orig_lang": "fra", "current": `{"duration":9300,"video":{"kbps":9000,"res":"1080p"}}`})
	c.DB.SaveRelease("radarr-7", Rel{GUID: "r", Title: "A.Prophet.2009.1080p.BluRay.REMUX.AVC.DTS-HD.MA.5.1-X", Size: int64(43 * GB)})
}

// Radarr downloads a version over the limit: it is treated as a failed download.
func TestWhatRadarrDownloadsOverTheLimitIsBlocked(t *testing.T) {
	c, f, w := lineWorld(t)
	heavyWorld(t, c)
	one := func(id, movie int, title string, gb float64, has bool) map[string]any {
		return map[string]any{"id": id, "downloadId": fmt.Sprint("D", id), "title": title, "status": "downloading", "protocol": "usenet", "size": gb * GB, "sizeleft": gb * GB / 2,
			"movie": map[string]any{"id": movie, "title": "F", "year": 2009, "runtime": 155, "hasFile": has}}
	}
	f.queue = []map[string]any{
		one(1, 7, "A.Prophet.2009.1080p.BluRay.x264.DTS-HEAVY", 26, true),
		one(2, 7, "A.Prophet.2009.1080p.BluRay.x265.DDP5.1-LIGHT", 9, true),
		one(3, 8, "Other.2010.1080p.BluRay.x264.DTS-UNKNOWN", 60, false), // its Remux was never seen: nobody can tell
		one(4, 8, "Other.2010.1080p.BluRay.REMUX.AVC-Y", 30, false),
	}
	w.heavyRound()
	if l := strings.Join(f.log, "\n"); !strings.Contains(l, "drop 1 block=true") || !strings.Contains(l, "drop 4 block=true") || strings.Contains(l, "drop 2") || strings.Contains(l, "drop 3") {
		t.Fatal(l)
	}
	n := len(f.log)
	w.heavyRound()
	if len(f.log) != n {
		t.Fatal(f.log)
	}
	// nothing lighter came in ten tries, and there is no film at all: a heavy one is better than none
	q := c.QueueState()
	for i := 0; i < c.queueSearches(); i++ {
		q.Searched["radarr|7"] = append(q.Searched["radarr|7"], Now())
	}
	c.DB.KVSet(queueKey, q)
	f.queue = []map[string]any{one(5, 7, "A.Prophet.2009.1080p.BluRay.x264.DTS-HEAVY2", 26, false)}
	w.heavyRound()
	if len(f.log) != n {
		t.Fatal(f.log)
	}
	f.queue = []map[string]any{one(6, 7, "A.Prophet.2009.1080p.BluRay.x264.DTS-HEAVY2", 26, true)}
	w.heavyRound()
	if len(f.log) == n {
		t.Fatal("there is a film already: it must be blocked")
	}
	// limit off
	_ = c.Cfg.Update(config.Map{"preferences": config.Map{"video": config.Map{"remux_cap": config.Map{"enabled": false}}}})
	n = len(f.log)
	f.queue = []map[string]any{one(9, 7, "A.Prophet.2009.1080p.BluRay.x264.DTS-HEAVY", 26, true)}
	if w.heavyRound(); len(f.log) != n {
		t.Fatal(f.log)
	}
}

// The heavy file was replaced: its download is marked as failed, and only that one, only when it was too heavy.
func TestTheOldHeavyVersionIsMarkedAsFailed(t *testing.T) {
	c, _ := newTestCtx(t)
	heavyWorld(t, c)
	gb := 26.0
	var failed []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch p := strings.TrimPrefix(r.URL.Path, "/api/v3/"); {
		case p == "history/movie" && r.URL.Query().Get("movieId") == "7":
			e := func(id int, kind, dl, date string) map[string]any {
				return map[string]any{"id": id, "eventType": kind, "downloadId": dl, "date": date, "sourceTitle": "A.Prophet.2009.1080p.BluRay.x264.DTS-HEAVY", "data": map[string]any{"size": fmt.Sprintf("%.0f", gb*GB)}}
			}
			_ = json.NewEncoder(w).Encode([]any{e(12, "grabbed", "B", "2026-12-20T10:00:00Z"), e(13, "downloadFolderImported", "B", "2026-12-20T11:00:00Z"),
				e(10, "grabbed", "A", "2026-12-01T10:00:00Z"), e(11, "downloadFolderImported", "A", "2026-12-01T11:00:00Z"), e(14, "grabbed", "C", "2026-12-21T11:00:00Z")})
		case strings.HasPrefix(p, "history/failed/") && r.Method == "POST":
			failed = append(failed, p[15:])
			fmt.Fprint(w, "{}")
		default:
			fmt.Fprint(w, "{}")
		}
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
	it := *c.DB.GetItem("radarr-7")
	c.failTooHeavy(it)
	if strings.Join(failed, " ") != "12" {
		t.Fatal(failed)
	}
	gb = 9
	if c.failTooHeavy(it); len(failed) != 1 {
		t.Fatal("it was light", failed)
	}
}
