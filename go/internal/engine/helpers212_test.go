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
		_ = c.Cfg.Update(config.Map{"player": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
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

func TestWhisperWritesWhatNoSiteHas(t *testing.T) {
	c, _ := newTestCtx(t)
	missing := `{"title":"Film","radarrId":5,"missing_subtitles":[{"code2":"en"},{"code2":"fr"}]}`
	var posts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		switch p := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api/"); p {
		case "GET movies/wanted":
			_, _ = fmt.Fprint(w, `{"data":[`+missing+`]}`)
		case "GET episodes/wanted":
			_, _ = fmt.Fprint(w, `{"data":[]}`)
		case "GET providers/movies":
			_, _ = fmt.Fprint(w, `{"data":[{"provider":"yifysubtitles","language":"en","subtitle":"no"},{"provider":"whisperai","language":"en","subtitle":"tok","forced":"False","hearing_impaired":"False"}]}`)
		case "POST providers/movies":
			posts = append(posts, r.Form.Get("radarrid")+r.Form.Get("provider")+r.Form.Get("subtitle"))
			w.WriteHeader(204)
		case "POST system/settings":
			posts = append(posts, fmt.Sprint(r.Form["settings-general-enabled_providers"], r.Form.Get("settings-whisperai-endpoint")))
		default:
			t.Error(p)
		}
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"bazarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}, "clean": config.Map{"subtitle_languages": []any{"fr", "en"}}})
	s := c.SubsState()
	find := findWhisper
	defer func() { findWhisper = find }()
	findWhisper = func(string) string { return "http://10.0.0.5:9000" }
	on, err := c.whisperSet(c.bazarr(), &s, []string{"yifysubtitles"}, whisperPlain)
	if err != nil || len(on) != 2 || !s.Whisper.On || posts[0] != "[yifysubtitles whisperai]http://10.0.0.5:9000" {
		t.Fatal(on, err, posts)
	}
	if on, _ = c.whisperSet(c.bazarr(), &s, []string{"yifysubtitles"}, whisperPlain); len(on) != 1 || s.Whisper.On {
		t.Fatal("taken out by the person: not switched on again")
	}
	posts = nil
	if _, _ = c.whisperSet(c.bazarr(), &s, []string{"whisperai"}, "http://mine:9100"); !s.Whisper.On || s.Whisper.URL != "http://mine:9100" || len(posts) > 0 {
		t.Fatal("the one already set up is used as it is", s.Whisper)
	}
	round := func(calm bool) {
		if err := c.whisperRound(&s, calm); err != nil {
			t.Fatal(err)
		}
	}
	round(true)
	if len(posts) != 0 {
		t.Fatal("the sites first, for three days")
	}
	s.Whisper.Since["movies5en"] -= 4 * 86400
	round(true)
	round(true)
	if len(posts) != 1 || posts[0] != "5whisperaitok" || s.Whisper.Title != "Film (en)" {
		t.Fatal(posts, s.Whisper)
	}
	missing = `{"title":"Film","radarrId":5,"missing_subtitles":[{"code2":"fr"}]}`
	round(false)
	if s.Whisper.Made != 1 || s.Whisper.Now != "" || len(posts) != 1 {
		t.Fatalf("written, and French only when asked: %+v", s.Whisper)
	}
	_ = c.Cfg.Update(config.Map{"bazarr": config.Map{"whisper": false}})
	missing = `{"title":"B","radarrId":6,"missing_subtitles":[{"code2":"en"}]}`
	s.Whisper.Since["movies6en"] = 1
	round(true)
	if len(posts) != 1 {
		t.Fatal("switched off")
	}
}
