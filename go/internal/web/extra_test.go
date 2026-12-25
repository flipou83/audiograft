package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/engine"
)

func TestOtherServicesAreTested(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"version":"2.0.1"}`))
	}))
	defer srv.Close()
	s := &Server{}
	if m := s.testOther("tdarr", config.Map{"url": srv.URL}); m["ok"] != true || !strings.Contains(m["message"].(string), "2.0.1") {
		t.Fatalf("tdarr: %v", m)
	}
	if m := s.testOther("sabnzbd", config.Map{"url": ""}); m["ok"] != false {
		t.Fatalf("empty address must fail: %v", m)
	}
	if m := s.testOther("qbittorrent", config.Map{"url": "http://127.0.0.1:1"}); m["ok"] != false {
		t.Fatalf("closed port must fail: %v", m)
	}
}

func TestBrowseListsFolders(t *testing.T) {
	d := t.TempDir()
	_ = os.Mkdir(d+"/a", 0o755)
	mux := http.NewServeMux()
	(&Server{}).moreRoutes(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/browse?path="+d, nil))
	if !strings.Contains(rec.Body.String(), `"a"`) {
		t.Fatal(rec.Body.String())
	}
}

// Every route, with the engine plugged in, must register without a conflict (a duplicate makes the program panic at
// start-up: the container would stop after one second).
func TestHandlerWithEngineRegistersEveryRoute(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Open(dir + "/settings.json")
	db, err := engine.OpenDB(dir + "/e.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &Server{Cfg: cfg, Engine: engine.NewCtx(cfg, db, nil)}
	s.Engine.Worker = engine.NewWorker(s.Engine, engine.Hooks{})
	h := s.Handler()
	for _, p := range []string{"/api/health", "/api/engine/logs", "/api/browse?path=/", "/api/tools", "/api/update-check"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", p, nil))
		if rec.Code == 0 {
			t.Fatal(p)
		}
	}
}

// The summary gives the figures of the last hour, day and week (the finished banner of the Activity section reads them).
func TestSummaryGivesTheRollingWindows(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Open(dir + "/settings.json")
	db, err := engine.OpenDB(dir + "/e.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &Server{Cfg: cfg, Engine: engine.NewCtx(cfg, db, nil)}
	s.Engine.Worker = engine.NewWorker(s.Engine, engine.Hooks{})
	before, after := int64(1000), int64(1600)
	db.AddChange("radarr:1", "applied", engine.Change{SizeBefore: &before, SizeAfter: &after, Added: []string{"English TrueHD 7.1"}})
	db.AddChange("radarr:2", "failed", engine.Change{Note: "x"})
	db.AddChange("radarr:3", "nothing", engine.Change{})
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/api/summary?period=day&tz=0", nil))
	var out struct {
		Windows map[string]struct {
			Changed, Nothing, Failed, Audio int
			Net                             int64
		} `json:"windows"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err, rec.Body.String())
	}
	for _, k := range []string{"hour", "day", "week"} {
		w, ok := out.Windows[k]
		if !ok || w.Changed != 1 || w.Nothing != 1 || w.Failed != 1 || w.Audio != 1 || w.Net != 600 {
			t.Fatalf("%s: %+v (%s)", k, w, rec.Body.String())
		}
	}
}

// The page counts these lists: with nothing to report they must be empty lists, never null.
func TestEmptyReportsAreListsNotNull(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Open(dir + "/settings.json")
	db, err := engine.OpenDB(dir + "/e.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &Server{Cfg: cfg, Engine: engine.NewCtx(cfg, db, nil)}
	s.Engine.Worker = engine.NewWorker(s.Engine, engine.Hooks{})
	h := s.Handler()
	for _, p := range []string{"/api/architect", "/api/doctor", "/api/upscaled"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", p, nil))
		body := rec.Body.String()
		if rec.Code != 200 || strings.Contains(body, `"findings":null`) || strings.Contains(body, `"rows":null`) {
			t.Fatalf("%s: %d %.200s", p, rec.Code, body)
		}
	}
}

// The address of another program (a wrong port) is said in words, not as the complaint of the reader of its answer.
func TestFriendlyNamesAWrongProgram(t *testing.T) {
	got := friendly(errors.New("radarr: answer unreadable: invalid character '<' looking for beginning of value"), "http://x")
	if got != "The address answers, but it is not this program (wrong port or URL base?)." {
		t.Fatal(got)
	}
}
