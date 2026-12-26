//go:build cgo

package engine

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
)

// Radarr stops: its films wait, the series go on. Both stopped: everything waits. Back: all goes on.
func TestRadarrAwayDoesNotStopSonarr(t *testing.T) {
	up := map[string]bool{}
	serve := func(app string) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if !up[app] {
				w.WriteHeader(503)
				return
			}
			_, _ = w.Write([]byte(`{"version":"5.1","appName":"x"}`))
		}))
		t.Cleanup(srv.Close)
		return srv.URL
	}
	c, _ := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": serve("radarr"), "api_key": "k"}, "sonarr": config.Map{"enabled": true, "url": serve("sonarr"), "api_key": "k"}})
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film", "path": "/a", "status": "running", "checked": 5})
	c.DB.UpsertItem("sonarr-1", F{"app": "sonarr", "title": "Show", "path": "/b", "status": "wanted"})
	c.RunGuarded("radarr-1", func(string) error { return &Away{"Radarr", "restarting"} })
	if it := c.DB.GetItem("radarr-1"); it.Status != "wanted" || it.FailCount != 0 {
		t.Fatalf("nothing is held against the film: %+v", it)
	}
	if s := c.WaitingFor(); s != "" {
		t.Fatal("the series must go on, waiting for", s)
	}
	keys := func() string {
		out := ""
		for _, i := range c.withoutAwayApps(c.DB.ListItems()) {
			out += i.Key + " "
		}
		return out
	}
	if k := keys(); k != "sonarr-1 " {
		t.Fatal("only the series are left:", k)
	}
	c.RunGuarded("sonarr-1", func(string) error { return &Away{"Sonarr", "restarting"} })
	if c.WaitingFor() == "" || keys() != "" {
		t.Fatal("both are away: everything waits")
	}
	up["radarr"] = true
	for _, o := range c.out.apps {
		o.until = time.Now().Add(-time.Second)
	}
	if k := keys(); k != "radarr-1 " || c.WaitingFor() != "" {
		t.Fatal("Radarr is back, Sonarr not yet:", k)
	}
}

func TestOneOfTheTwoIsEnoughToStart(t *testing.T) {
	c, _ := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": "http://127.0.0.1:1", "api_key": "k"}, "sonarr": config.Map{"enabled": true, "url": "http://127.0.0.1:1", "api_key": "k"}})
	if c.RunPreflight() {
		t.Fatal("neither answers")
	}
	if len(c.out.apps) != 0 {
		t.Fatal(c.out.apps)
	}
}

// Of two files of one film, the one that would go keeps its place when it alone has a language that is wished for.
func TestADoubleWithTheOnlyFrenchStays(t *testing.T) {
	c, _ := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"preferences": config.Map{"audio": config.Map{"languages": []any{"fr", "en"}}}})
	w := func(l ...string) worth {
		mi := &media.Info{}
		for _, x := range l {
			mi.Audio = append(mi.Audio, media.AudioTrack{Lang: x})
		}
		return worth{mi: mi}
	}
	it := Item{App: "radarr", OrigLang: "eng"}
	if l := c.onlyIn(it, w("fra", "eng"), w("eng")); l != "fra" {
		t.Errorf("%q", l)
	}
	if l := c.onlyIn(it, w("eng", "spa"), w("eng", "fra")); l != "" {
		t.Errorf("nobody asked for Spanish: %q", l)
	}
}
