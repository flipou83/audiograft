//go:build cgo

package engine

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
)

// fakeRadarr answers what the search needs: how it reads a release name, and its own list of releases.
type fakeRadarr struct {
	mu       sync.Mutex
	releases []map[string]any
	calls    map[string]int
}

func (f *fakeRadarr) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.calls[strings.TrimPrefix(r.URL.Path, "/api/v3/")]++
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch strings.TrimPrefix(r.URL.Path, "/api/v3/") {
		case "release":
			_ = json.NewEncoder(w).Encode(f.releases)
		case "parse":
			_ = json.NewEncoder(w).Encode(map[string]any{"customFormatScore": 100, "movie": map[string]any{"id": 1}, "customFormats": []any{}, "languages": []any{map[string]any{"name": "English"}}})
		default:
			_, _ = w.Write([]byte("[]"))
		}
	})
}

func makeVideo(t *testing.T, p string) {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}
	out, err := exec.Command("ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc=size=320x180:rate=10:duration=3", "-f", "lavfi",
		"-i", "sine=frequency=440:duration=3", "-c:v", "libx264", "-c:a", "ac3", "-ac", "6", "-metadata:s:a:0", "language=eng", p).CombinedOutput()
	if err != nil {
		t.Skipf("cannot make a test video: %v %s", err, out)
	}
}

func setup(t *testing.T, rels []map[string]any) (*Ctx, *fakeRadarr, string) {
	c, dir := newTestCtx(t)
	f := &fakeRadarr{releases: rels, calls: map[string]int{}}
	srv := httptest.NewServer(f.handler())
	t.Cleanup(srv.Close)
	if err := c.Cfg.Update(config.Map{
		"radarr":      config.Map{"enabled": true, "url": srv.URL, "api_key": "k"},
		"sabnzbd":     config.Map{"enabled": true, "url": "http://127.0.0.1:1", "api_key": "k"}, // nothing listens: downloads fail
		"search":      config.Map{"protocol_priority": "usenet_only", "probe_mode": "none"},
		"preferences": config.Map{"audio": config.Map{"languages": []any{"eng"}}},
	}); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "lib", "Film (2000)", "Film (2000).mkv")
	_ = exec.Command("mkdir", "-p", filepath.Dir(p)).Run()
	makeVideo(t, p)
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "arr_id": 1, "search_id": 1, "title": "Film (2000)", "path": p, "orig_lang": "eng",
		"status": "wanted"})
	return c, f, p
}

func TestProcessStopsAtTheNamesWhenNothingCouldBeBetter(t *testing.T) {
	c, f, _ := setup(t, []map[string]any{}) // the indexers have nothing
	c.RunGuarded("radarr:1", c.ProcessItem)
	it := c.DB.GetItem("radarr:1")
	if it.Status != "up_to_date" && it.Status != "no_source" {
		t.Fatalf("status %s note %q", it.Status, it.Note)
	}
	if f.calls["release"] != 1 {
		t.Fatalf("one search expected, got %d", f.calls["release"])
	}
	if it.Decision == "" {
		t.Fatal("the reasoning must be kept for the card")
	}
}

func TestProcessSeesAnUpgradeByNameThenTriesToDownload(t *testing.T) {
	rel := map[string]any{"guid": "g1", "title": "Film.2000.1080p.BluRay.TrueHD.Atmos.7.1.x264-GRP", "protocol": "usenet", "indexer": "Idx",
		"size": float64(20 << 30), "downloadUrl": "http://x/nzb", "customFormatScore": float64(200), "rejections": []any{}}
	c, _, _ := setup(t, []map[string]any{rel})
	c.RunGuarded("radarr:1", c.ProcessItem)
	hist := c.DB.History("radarr:1", 50)
	var events []string
	for _, h := range hist {
		events = append(events, h.Event)
	}
	if !strings.Contains(strings.Join(events, ","), "upgrade_possible") {
		t.Fatalf("an upgrade by name must be noticed; history: %v; note: %s", events, c.DB.GetItem("radarr:1").Note)
	}
	// the download client is unreachable: that is not the version's fault, so nothing is held against it and the file waits
	if c.DB.GetItem("radarr:1").Status == "running" {
		t.Fatal("must not stay running")
	}
	if c.DB.TriedGuids("radarr:1")["g1"] || c.DB.GetItem("radarr:1").Status != "ready" || c.WaitingFor() != "SABnzbd" {
		t.Fatalf("SABnzbd is away: status %q, waiting for %q, tried %v", c.DB.GetItem("radarr:1").Status, c.WaitingFor(), c.DB.TriedGuids("radarr:1"))
	}
}
