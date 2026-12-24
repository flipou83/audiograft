package web_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/arr"
	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/jobs"
	"github.com/flipou83/audiograft/internal/scoring"
	"github.com/flipou83/audiograft/internal/store"
	"github.com/flipou83/audiograft/internal/web"
)

// fakeRadarr answers like Radarr v5 with one custom format "Upscaled" (-10000) and a profile that uses it.
func fakeRadarr(t *testing.T, hits *int) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "good-key" {
			http.Error(w, "no", 401)
			return
		}
		*hits++
		w.Header().Set("Content-Type", "application/json")
		switch strings.TrimPrefix(r.URL.Path, "/api/v3/") {
		case "system/status":
			io.WriteString(w, `{"appName":"Radarr","version":"5.1.0"}`)
		case "customformat":
			io.WriteString(w, `[{"id":1,"name":"Upscaled","specifications":[{"name":"x","implementation":"ReleaseTitleSpecification","negate":false,"required":false,"fields":[{"name":"value","value":"\\bupscal(e|ed)\\b"}]}]},
			 {"id":2,"name":"Remux","specifications":[{"name":"m","implementation":"QualityModifierSpecification","negate":false,"required":true,"fields":[{"name":"value","value":5}]}]}]`)
		case "qualityprofile":
			io.WriteString(w, `[{"id":7,"name":"Ultra","minFormatScore":0,"cutoffFormatScore":100,"formatItems":[{"format":1,"name":"Upscaled","score":-10000},{"format":2,"name":"Remux","score":500}]}]`)
		case "language":
			io.WriteString(w, `[{"id":1,"name":"English"}]`)
		case "movie":
			io.WriteString(w, `[{"id":10,"title":"Film","year":2013,"hasFile":true,"qualityProfileId":7,"originalLanguage":{"name":"English"},
			 "movieFile":{"id":100,"path":"/media/Film.mkv","size":123,"customFormatScore":500}}]`)
		default:
			http.NotFound(w, r)
		}
	}))
}

func setup(t *testing.T) (*web.Server, *httptest.Server, *int) {
	dir := t.TempDir()
	hits := 0
	fake := fakeRadarr(t, &hits)
	t.Cleanup(fake.Close)
	cfg := config.Open(filepath.Join(dir, "settings.json"))
	st, err := store.Open(filepath.Join(dir, "audiograft-go.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	sc := &scoring.Store{Path: filepath.Join(dir, "scoring.json")}
	return web.New(cfg, st, sc, jobs.New(cfg, st, sc)), fake, &hits
}

func call(t *testing.T, h http.Handler, method, path, body string) (int, map[string]any) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var m map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &m)
	return rec.Code, m
}

func waitFor(t *testing.T, what string, ok func() bool) {
	for i := 0; i < 100; i++ {
		if ok() {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestTestButtonConnectsAndCopiesScoring(t *testing.T) {
	s, fake, _ := setup(t)
	h := s.Handler()
	// wrong key: a sentence a person can act on
	_, m := call(t, h, "POST", "/api/test/radarr", `{"url":"`+fake.URL+`","api_key":"bad"}`)
	if m["ok"] != false || !strings.Contains(m["message"].(string), "API key") {
		t.Fatalf("wrong key should say so: %v", m)
	}
	// right key: connected, and the scoring system is copied right away
	_, m = call(t, h, "POST", "/api/test/radarr", `{"url":"`+fake.URL+`","api_key":"good-key"}`)
	if m["ok"] != true || !strings.Contains(m["message"].(string), "Radarr 5.1.0") {
		t.Fatalf("test failed: %v", m)
	}
	waitFor(t, "the copy", func() bool { return s.Scoring.Load().Radarr != nil })
	got, ok := scoring.LocalScore(s.Scoring.Load().Radarr, "radarr", 7, scoring.Release{Title: "Film.2013.Upscale.2160p.BluRay.REMUX-GRP"})
	if !ok || got.Score != -9500 {
		t.Fatalf("local score = %+v ok=%v, want -9500", got, ok)
	}
	waitFor(t, "the end of the import", func() bool { return !s.Jobs.ScoringBusy() })
}

func TestStartupRefreshScanAndStatus(t *testing.T) {
	s, fake, hits := setup(t)
	if err := s.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": fake.URL, "api_key": "good-key"}}); err != nil {
		t.Fatal(err)
	}
	s.Jobs.Start() // the scheduler must copy the scoring system by itself, without any click
	defer s.Jobs.Stop()
	waitFor(t, "the start-up copy", func() bool { return s.Scoring.Load().Radarr != nil })
	h := s.Handler()
	if code, _ := call(t, h, "POST", "/api/scan", ""); code != 200 {
		t.Fatal("scan refused")
	}
	waitFor(t, "the scan", func() bool { return !s.Jobs.ScanState().Running && len(s.Store.List("radarr")) == 1 })
	waitFor(t, "the end of the import", func() bool { return !s.Jobs.ScoringBusy() })
	_, st := call(t, h, "GET", "/api/scoring", "")
	apps := st["apps"].([]any)
	if len(apps) != 1 {
		t.Fatalf("status: %v", st)
	}
	p := apps[0].(map[string]any)["profiles"].([]any)[0].(map[string]any)
	pen := p["penalties"].([]any)[0].(map[string]any)
	if p["media"].(float64) != 1 || pen["name"] != "Upscaled" || pen["score"].(float64) != -10000 || pen["blocked"] != true {
		t.Fatalf("profile status: %v", p)
	}
	_, pe := call(t, h, "GET", "/api/penalties", "")
	if pe["block_at"].(float64) != -1000 {
		t.Fatalf("penalties: %v", pe)
	}
	if *hits == 0 {
		t.Fatal("fake Radarr was never asked")
	}
}

func TestSettingsMaskedAndAuth(t *testing.T) {
	s, _, _ := setup(t)
	h := s.Handler()
	call(t, h, "POST", "/api/settings", `{"radarr":{"api_key":"s3cret"},"auth":{"username":"u","password":"long-enough"}}`)
	// auth is on now
	req := httptest.NewRequest("GET", "/api/settings", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatalf("without a password: %d", rec.Code)
	}
	req.SetBasicAuth("u", "long-enough")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "s3cret") || !strings.Contains(rec.Body.String(), config.Mask) {
		t.Fatalf("keys must be masked: %d %s", rec.Code, rec.Body.String()[:80])
	}
	// the health route stays open (Docker health checks)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/health", nil))
	if rec.Code != 200 {
		t.Fatal("health must not need a password")
	}
	// the page itself is served (placeholder until the Svelte build is embedded)
	req = httptest.NewRequest("GET", "/some/page", nil)
	req.SetBasicAuth("u", "long-enough")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Audiograft") {
		t.Fatalf("page: %d", rec.Code)
	}
}

func TestEventsStreamPushesChanges(t *testing.T) {
	srv, _, _ := setup(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/api/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	rd := bufio.NewReader(resp.Body)
	readEvent := func() string {
		var data string
		for {
			line, err := rd.ReadString('\n')
			if err != nil {
				t.Fatalf("stream ended: %v", err)
			}
			if strings.HasPrefix(line, "data: ") {
				data = strings.TrimSpace(strings.TrimPrefix(line, "data: "))
			}
			if line == "\n" && data != "" {
				return data
			}
		}
	}
	first := readEvent()
	if !strings.Contains(first, `"engine":"go"`) {
		t.Fatalf("first event: %s", first)
	}
	// a change in the state must be pushed without the page asking
	srv.Store.Sync("radarr", []arr.Item{{Key: "radarr:1", App: "radarr", Title: "Pushed", Path: "/x.mkv", Size: 1}})
	second := readEvent()
	if !strings.Contains(second, `"items":1`) {
		t.Fatalf("change not pushed: %s", second)
	}
}
