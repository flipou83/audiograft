//go:build cgo

package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/engine"
	"github.com/flipou83/audiograft/internal/selfupdate"
)

func engineServer(t *testing.T) *Server {
	t.Helper()
	dir := t.TempDir()
	s := closedServer(t)
	db, err := engine.OpenDB(dir + "/e.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s.Engine = engine.NewCtx(s.Cfg, db, nil)
	s.Engine.Worker = engine.NewWorker(s.Engine, engine.Hooks{})
	return s
}

// An address typed with a space must not make the request of a poster panic.
func TestAPosterWithAWrongAddress(t *testing.T) {
	s := engineServer(t)
	old := ConfigDir
	ConfigDir = t.TempDir()
	defer func() { ConfigDir = old }()
	s.Engine.DB.UpsertItem("radarr-1", engine.F{"app": "radarr", "arr_id": 1, "title": "x", "path": "/x.mkv"})
	_ = s.Cfg.Update(config.Map{"radarr": config.Map{"url": "http://bad host:1", "api_key": "k"}})
	if w := ask(s.Handler(), "GET", "/api/poster/radarr-1", "", nil); w.Code != 404 {
		t.Fatal(w.Code)
	}
}

// The buttons of the indexers can be pressed one right after the other: none may undo the other.
func TestIndexersSwitchedOffTogether(t *testing.T) {
	s := engineServer(t)
	h := s.Handler()
	var wg sync.WaitGroup
	for i := range 30 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ask(h, "POST", "/api/programs/indexer", `{"key":"I`+strconv.Itoa(i)+`","on":false}`, nil)
		}()
	}
	wg.Wait()
	if l, _ := config.At(s.Cfg.Get(), "search.indexers_off").([]any); len(l) != 30 {
		t.Fatalf("%d of 30 are kept", len(l))
	}
}

// What each reverse proxy really sends: the page's own requests pass, a site that took this server's address does not.
func TestBehindAProxyAndUnderAStolenName(t *testing.T) {
	s := closedServer(t)
	h := s.ownName(sameSite(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })))
	const j, bin = "application/json", "application/octet-stream"
	for _, x := range []struct {
		what, host, origin, kind string
		want                     int
	}{
		{"https, usual port", "ag.example.com", "https://ag.example.com", j, 204},
		{"the backup of the assistant", "ag.example.com", "https://ag.example.com", bin, 204},
		{"Nginx Proxy Manager on an odd port: the port is lost", "ag.example.com", "https://ag.example.com:8443", j, 204},
		{"the backup, same proxy", "ag.example.com", "https://ag.example.com:8443", bin, 204},
		{"a tunnel that gives the inside address", "192.168.1.5:8201", "https://ag.example.com", j, 204},
		{"curl", "192.168.1.5:8201", "", j, 204},
		{"a stolen name", "evil.example:8201", "http://evil.example:8201", j, 403},
		{"a stolen name that hides where it comes from", "evil.example:8201", "null", j, 403},
		{"another site, plain form", "192.168.1.5:8201", "http://evil.example", "text/plain", 403},
		{"another site, plain form, hidden", "192.168.1.5:8201", "null", "", 403},
	} {
		r := httptest.NewRequest("POST", "/api/pause", strings.NewReader("{}"))
		r.Host = x.host
		if r.Header.Set("Content-Type", x.kind); x.origin != "" {
			r.Header.Set("Origin", x.origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != x.want {
			t.Errorf("%s: %d, wanted %d", x.what, w.Code, x.want)
		}
	}
}

// A film chosen by mistake instead of a backup is not read into memory.
func TestABigFileIsNotReadAsABackup(t *testing.T) {
	p := t.TempDir() + "/sent"
	f, _ := os.Create(p)
	_ = f.Truncate(300 << 20)
	f.Close()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := parseBackup(p, t.TempDir())
	runtime.ReadMemStats(&after)
	if mb := (after.TotalAlloc - before.TotalAlloc) >> 20; err == nil || mb > 50 {
		t.Fatalf("%d MB read, %v", mb, err)
	}
}

// A version that was put aside because it kept stopping is not installed again by itself; the next one is.
func TestAVersionPutAsideIsNotInstalledAgain(t *testing.T) {
	name := "9.02"
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, map[string]any{"name": name}) }))
	defer gh.Close()
	oldDir, oldAPI, oldV := ConfigDir, selfupdate.API, Version
	ConfigDir, selfupdate.API, Version = t.TempDir(), gh.URL, "9.01"
	defer func() { ConfigDir, selfupdate.API, Version = oldDir, oldAPI, oldV }()
	if newBuild() != "9.02" {
		t.Fatal(newBuild())
	}
	_ = os.MkdirAll(selfupdate.Dir(ConfigDir), 0o755)
	_ = os.WriteFile(selfupdate.Dir(ConfigDir)+"/REFUSED", []byte("9.02"), 0o644)
	if newBuild() != "" {
		t.Fatal("installed again")
	}
	if name = "9.03"; newBuild() != "9.03" {
		t.Fatal("the next one is welcome")
	}
}

// The history is searched like the library: with or without accents, and "%" is only a character.
func TestTheHistoryIsSearchedWithAccents(t *testing.T) {
	s := engineServer(t)
	s.Engine.DB.UpsertItem("radarr-1", engine.F{"app": "radarr", "title": "Être et avoir (2002)", "path": "/x.mkv"})
	s.Engine.DB.AddChange("radarr-1", "applied", engine.Change{})
	for q, want := range map[string]string{"Être": `"total":1`, "etre": `"total":1`, "%": `"total":0`} {
		if w := ask(s.Handler(), "GET", "/api/changes?q="+url.QueryEscape(q), "", nil); !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s: %s", q, w.Body)
		}
	}
}

// A backup being read when the program was stopped leaves its folder, with the passwords of the other programs in it.
func TestAnInterruptedBackupLeavesNothing(t *testing.T) {
	old := ConfigDir
	ConfigDir = t.TempDir()
	defer func() { ConfigDir = old }()
	_ = os.MkdirAll(ConfigDir+"/import-123", 0o700)
	_ = os.WriteFile(ConfigDir+"/import-123/copy.db", []byte("passwords"), 0o600)
	closedServer(t).Handler()
	if _, err := os.Stat(ConfigDir + "/import-123"); err == nil {
		t.Fatal("still there")
	}
}
