//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
)

func TestNothingIsReplacedWhileItIsWatched(t *testing.T) {
	for _, kind := range []string{"jellyfin", "title", "plex"} {
		c, dir := newTestCtx(t)
		answeringRadarr(t, c, "radarr", nil)
		target, rel := filepath.Join(dir, "lib", "Film (2000).mkv"), filepath.Join(dir, "dl", "rel.mkv")
		makeFilm(t, target, "10", "1")
		makeFilm(t, rel, "10", "1")
		watching := true
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Emby-Token") != "k" {
				w.WriteHeader(401)
				return
			}
			item := `{"NowPlayingItem":{"Path":"/films/Film (2000).mkv","Name":"x"}},{"UserName":"idle"}`
			if kind == "title" {
				item = `{"NowPlayingItem":{"Name":"Film","ProductionYear":2000}}`
			}
			switch {
			case kind == "plex" && r.URL.Path == "/status/sessions" && watching:
				_, _ = fmt.Fprint(w, `{"MediaContainer":{"Metadata":[{"Media":[{"Part":[{"file":"/films/Film (2000).mkv"}]}]}]}}`)
			case kind == "plex" && r.URL.Path == "/status/sessions":
				_, _ = fmt.Fprint(w, `{"MediaContainer":{"size":0}}`)
			case kind != "plex" && r.URL.Path == "/Sessions" && watching:
				_, _ = fmt.Fprint(w, "["+item+"]")
			case kind != "plex" && r.URL.Path == "/Sessions":
				_, _ = fmt.Fprint(w, `[]`)
			default:
				w.WriteHeader(404)
			}
		}))
		// three players at the same time: one says yes, one never answers, one shows something else
		other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = fmt.Fprint(w, `[{"NowPlayingItem":{"Path":"/films/Another.mkv","Name":"Another"}}]`)
		}))
		defer other.Close()
		sec := func(u string) config.Map { return config.Map{"enabled": true, "url": u, "api_key": "k"} }
		_ = c.Cfg.Update(config.Map{"jellyfin": sec(other.URL), "emby": sec(srv.URL)})
		sp := &StoredPlan{Keep: []int{0}, Downloads: []PlanDownload{{GUID: "g", Handle: Handle{Client: "stash", ID: rel}}}}
		sp.Base.ID, sp.Base.Path = "g", rel
		storePlan(t, c, "radarr-1", "radarr", target, sp)
		c.DB.UpdateItem("radarr-1", F{"title": "Film (2000)"})
		before, _ := fileCareID(target)
		waits := 0
		c.Sleep = func(d time.Duration) {
			if d != time.Minute {
				return
			}
			if now, _ := fileCareID(target); now != before {
				t.Error(kind, "replaced while somebody was watching")
			}
			if waits++; waits == 3 {
				watching = false
			}
		}
		c.RunGuarded("radarr-1", c.Finalize)
		if it := c.DB.GetItem("radarr-1"); waits != 3 || it.Status != "done" {
			t.Error(kind, waits, it.Status, it.Note)
		}
		srv.Close()
		c.Sleep = func(time.Duration) {}
		// a player that does not answer holds nothing back for long
		if err := c.waitWatched(*c.DB.GetItem("radarr-1"), target); err != nil {
			t.Error(kind, err)
		}
	}
}

// One player that is switched off for good costs ten minutes once, not at every film; the others are still listened to.
func TestASilentPlayerDoesNotHoldEveryFilm(t *testing.T) {
	c, _ := newTestCtx(t)
	on := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = fmt.Fprint(w, "["+on+"]") }))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"jellyfin": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}, "plex": config.Map{"enabled": true, "url": "http://127.0.0.1:1", "api_key": "k"}})
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film (2000)", "path": "/films/Film (2000).mkv"})
	it, waits := *c.DB.GetItem("radarr-1"), 0
	c.Sleep = func(time.Duration) { waits++; on = "" }
	for _, want := range []int{10, 0} {
		if waits = 0; c.waitWatched(it, it.Path) != nil || waits != want {
			t.Error(waits, want)
		}
	}
	on, waits = `{"NowPlayingItem":{"Path":"/x/Film (2000).mkv"}}`, 0
	if c.waitWatched(it, it.Path) != nil || waits != 1 {
		t.Error("somebody watches on the one that answers", waits)
	}
}

func TestThePlayerOfThe215FindsItsPlace(t *testing.T) {
	c, _ := newTestCtx(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			w.WriteHeader(404)
			return
		}
		_, _ = fmt.Fprint(w, `{"MediaContainer":{"version":"1.41"}}`)
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"player": config.Map{"enabled": true, "url": srv.URL, "api_key": "secret"}})
	c.movePlayer()
	cfg := c.Config()
	if config.Str(cfg, "plex.url") != srv.URL || config.Str(cfg, "plex.api_key") != "secret" || !config.Bool(cfg, "plex.enabled") || config.Str(cfg, "player.url") != "" || len(c.players()) != 1 {
		t.Fatal(cfg["plex"], cfg["player"])
	}
}

func TestAProblemReportedIsRepaired(t *testing.T) {
	c, dir := newTestCtx(t)
	target := filepath.Join(dir, "lib", "Film.mkv")
	makeFilm(t, target, "5", "1")
	var said []string
	open := `[{"id":7,"issueType":1,"media":{"mediaType":"movie","externalServiceId":1}},{"id":8,"issueType":4,"media":{"mediaType":"movie","externalServiceId":1}},{"id":9,"issueType":2,"problemSeason":1,"problemEpisode":0,"media":{"mediaType":"tv","externalServiceId":3}}]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "k" {
			w.WriteHeader(403)
			return
		}
		if r.Method == "GET" {
			_, _ = fmt.Fprint(w, `{"results":`+open+`}`)
			return
		}
		var b map[string]string
		_ = json.NewDecoder(r.Body).Decode(&b)
		said = append(said, strings.TrimPrefix(r.URL.Path, "/api/v1/")+" "+b["message"])
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"seerr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}, "preferences": config.Map{"audio": config.Map{"languages": []any{"fra", "eng"}}}})
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "arr_id": 1, "title": "Film", "path": target, "status": "done", "last_modified": Now() - 9999})
	for i := 0; i < 2; i++ {
		if err := c.reportsRound(); err != nil {
			t.Fatal(err)
		}
	}
	it := c.DB.GetItem("radarr-1")
	if it.Status != "wanted" || c.replaceAsked(*it) != whyReported || len(said) != 1 || !strings.Contains(said[0], "issue/7/comment Audiograft cherche") {
		t.Fatal(it.Status, said)
	}
	c.DB.UpdateItem("radarr-1", F{"status": "done", "last_modified": Now() + 1})
	_ = c.reportsRound()
	if len(said) != 3 || said[2] != "issue/7/resolved " {
		t.Fatal(said)
	}
	open = `[]`
	_ = c.reportsRound()
	var book map[string]Report
	if c.DB.KVGet(reportsKey, &book); len(book) != 0 {
		t.Error(book)
	}
}

func TestWhisperIsTakenOutAgain(t *testing.T) {
	c, _ := newTestCtx(t)
	var posts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		posts = append(posts, fmt.Sprint(r.URL.Path, r.Form["settings-general-enabled_providers"]))
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"bazarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
	s := c.SubsState()
	mine := []string{"yifysubtitles", "whisperai"}
	if on, err := c.noWhisper(c.bazarr(), &s, mine); err != nil || len(on) != 2 || len(posts) != 0 {
		t.Fatal("the person's own is left alone", on, err, posts)
	}
	s.Gone["whisperai"] = Now()
	if on, err := c.noWhisper(c.bazarr(), &s, mine); err != nil || len(on) != 1 || len(posts) != 1 || posts[0] != "/api/system/settings[yifysubtitles]" {
		t.Fatal(on, err, posts)
	}
	if on, _ := c.noWhisper(c.bazarr(), &s, mine); len(on) != 2 || len(posts) != 1 {
		t.Fatal("once only", on, posts)
	}
}
