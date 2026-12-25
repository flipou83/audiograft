//go:build cgo

package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/jobs"
	"github.com/flipou83/audiograft/internal/scoring"
	"github.com/flipou83/audiograft/internal/store"
)

func closedServer(t *testing.T) *Server {
	dir := t.TempDir()
	cfg := config.Open(filepath.Join(dir, "settings.json"))
	st, err := store.Open(filepath.Join(dir, "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	sc := &scoring.Store{Path: filepath.Join(dir, "scoring.json")}
	return New(cfg, st, sc, jobs.New(cfg, st, sc))
}

func ask(h http.Handler, method, path, body string, c *http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if c != nil {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestTheLoginPage(t *testing.T) {
	s := closedServer(t)
	h := s.Handler()
	if ask(h, "GET", "/api/state", "", nil).Code != 200 {
		t.Fatal("open without a password")
	}
	for _, bad := range []string{`{"auth":{"username":"me"}}`, `{"auth":{"password":"short"}}`} {
		if ask(h, "POST", "/api/settings", bad, nil).Code != 400 {
			t.Fatalf("accepted: %s", bad)
		}
	}
	w := ask(h, "POST", "/api/settings", `{"auth":{"password":"correct horse"}}`, nil) // a password alone is enough
	if w.Code != 200 || len(w.Result().Cookies()) != 1 {
		t.Fatalf("%d %v", w.Code, w.Result().Cookies())
	}
	first := w.Result().Cookies()[0]
	if p := config.Str(s.Cfg.Get(), "auth.password"); strings.Contains(p, "horse") || !strings.HasPrefix(p, hashPrefix) {
		t.Fatalf("the password must not be written as it is: %q", p)
	}
	if ask(h, "GET", "/api/state", "", nil).Code != 401 || ask(h, "GET", "/api/state", "", first).Code != 200 {
		t.Fatal("only the one who chose the password is inside")
	}
	if ask(h, "GET", "/", "", nil).Code != 200 || ask(h, "GET", "/api/health", "", nil).Code != 200 {
		t.Fatal("the page (which shows the form) and the health check stay reachable")
	}
	w = ask(h, "POST", "/api/login", `{"username":"anything","password":"correct horse"}`, nil)
	if w.Code != 200 || ask(h, "GET", "/api/settings", "", w.Result().Cookies()[0]).Code != 200 {
		t.Fatal("login")
	}
	forged := *w.Result().Cookies()[0]
	forged.Value = "99999999999" + forged.Value[10:]
	if ask(h, "GET", "/api/state", "", &forged).Code != 401 {
		t.Fatal("a cookie whose date was changed is accepted")
	}
	// saving something else keeps the password; changing it ends the other sessions
	ask(h, "POST", "/api/settings", `{"auth":{"username":"","password":"`+config.Mask+`"}}`, first)
	if ask(h, "GET", "/api/state", "", first).Code != 200 {
		t.Fatal("the mask means unchanged")
	}
	ask(h, "POST", "/api/settings", `{"auth":{"password":"another one!"}}`, first)
	if ask(h, "GET", "/api/state", "", first).Code != 401 {
		t.Fatal("the old session must end with the old password")
	}
	// too many tries
	code := 0
	for i := 0; i < 7; i++ {
		code = ask(h, "POST", "/api/login", `{"password":"wrong"}`, nil).Code
	}
	if code != 429 || ask(h, "POST", "/api/login", `{"password":"another one!"}`, nil).Code != 429 {
		t.Fatalf("guessing must be slowed down: %d", code)
	}
}

func TestLostPasswordAndOldPassword(t *testing.T) {
	s := closedServer(t)
	_ = s.Cfg.Update(config.Map{"auth": config.Map{"username": "Me", "password": "typed-long-ago"}})
	s.ResetPassword()
	if p := config.Str(s.Cfg.Get(), "auth.password"); !strings.HasPrefix(p, hashPrefix) || !s.loginOK("me ", "typed-long-ago") || s.loginOK("you", "typed-long-ago") {
		t.Fatalf("an old password is kept as a fingerprint: %q", p)
	}
	t.Setenv("AUDIOGRAFT_RESET_PASSWORD", "1")
	s.ResetPassword()
	if _, _, on := s.credentials(); on {
		t.Fatal("still closed")
	}
}

func TestTheSavedKeyStaysWithItsAddress(t *testing.T) {
	s := closedServer(t)
	got := ""
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got += r.Header.Get("X-Api-Key") + r.URL.RawQuery }))
	defer other.Close()
	_ = s.Cfg.Update(config.Map{"radarr": config.Map{"url": "http://radarr:7878", "api_key": "SAVED"}, "sabnzbd": config.Map{"url": "http://sab:1", "api_key": "SAVED"}})
	h := s.Handler()
	for _, svc := range []string{"radarr", "sabnzbd"} {
		var m map[string]any
		_ = json.Unmarshal(ask(h, "POST", "/api/test/"+svc, `{"url":"`+other.URL+`","api_key":"`+config.Mask+`"}`, nil).Body.Bytes(), &m)
		if m["ok"] != false || strings.Contains(got, "SAVED") {
			t.Fatalf("%s: the saved key went to another address (%s) %v", svc, got, m)
		}
	}
	ask(h, "POST", "/api/test/radarr", `{"url":"`+other.URL+`","api_key":"typed"}`, nil)
	if !strings.Contains(got, "typed") {
		t.Fatal("a key typed again must be tried")
	}
}

func TestLimitsOfTheNumbers(t *testing.T) {
	s := closedServer(t)
	h := s.Handler()
	ask(h, "POST", "/api/settings", `{"after":{"backup_days":0,"cleanup_dirs":["/data/photos/family"]},"download":{"max_hours":0,"stall_minutes":-5},"recheck_days":-1,"concurrency":99,"mode":"whatever","search":{"protocol_priority":"usnet","probe_top_n":-4},"checks":{"sync_tolerance_ms":""}}`, nil)
	c := s.Cfg.Get()
	for k, want := range map[string]float64{"after.backup_days": 7, "download.max_hours": 12, "download.stall_minutes": 10, "recheck_days": 7, "concurrency": 8, "checks.sync_tolerance_ms": 60} {
		if got := config.Float(c, k); got != want {
			t.Errorf("%s = %v, wanted %v", k, got, want)
		}
	}
	if m, p, n := config.Str(c, "mode"), config.Str(c, "search.protocol_priority"), config.Float(c, "search.probe_top_n"); m != "semi" || p != "arr" || n != 0 {
		t.Errorf("a word or a number that means nothing was accepted: %s %s %v", m, p, n)
	}
	if l, _ := config.At(c, "after.cleanup_dirs").([]any); len(l) != 0 {
		t.Errorf("the folders to clean cannot be given by the page: %v", l)
	}
}
