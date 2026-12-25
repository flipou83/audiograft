//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
)

func TestBazarrIsDriven(t *testing.T) {
	c, _ := newTestCtx(t)
	on := []string{"opensubtitlescom", "embeddedsubtitles"}
	knows := []string{"opensubtitlescom", "embeddedsubtitles", "soustitreseu", "yifysubtitles", "subtitlecat"}
	status := map[string]string{}
	profiles := []map[string]any{{"profileId": 3, "name": "English", "cutoff": nil, "items": []any{map[string]any{"id": 1, "language": "en", "forced": "False", "hi": "False"}}, "mustContain": []any{"x"}, "groups": nil}}
	sync, given := false, map[string]string{}
	var log []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-KEY") != "k" {
			w.WriteHeader(401)
			return
		}
		_ = r.ParseForm()
		send := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		switch p := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api/"); p {
		case "GET system/status":
			send(map[string]any{"data": map[string]any{"bazarr_version": "1.6"}})
		case "GET system/settings":
			send(map[string]any{"general": map[string]any{"enabled_providers": on}, "subsync": map[string]any{"use_subsync": sync}, "opensubtitlescom": map[string]any{"username": "me", "password": "SECRET"}, "subdl": map[string]any{"api_key": ""}})
		case "POST system/settings":
			if l := r.Form["settings-general-enabled_providers"]; l != nil {
				on = l
				log = append(log, "sites")
			}
			if r.Form.Get("settings-subsync-use_subsync") == "true" {
				sync = true
			}
			if s := r.Form.Get("languages-profiles"); s != "" {
				_ = json.Unmarshal([]byte(s), &profiles)
				log = append(log, fmt.Sprint("profile ", r.Form["languages-enabled"]))
			}
			w.WriteHeader(204)
		case "GET providers":
			l := []any{}
			for _, n := range on {
				if slices.Contains(knows, n) {
					l = append(l, map[string]any{"name": n, "status": map[bool]string{true: status[n], false: "Good"}[status[n] != ""], "retry": "-"})
				}
			}
			send(map[string]any{"data": l})
		case "GET system/languages/profiles":
			send(profiles)
		case "GET system/languages":
			send([]any{map[string]any{"code2": "en", "enabled": true}, map[string]any{"code2": "de", "enabled": true}, map[string]any{"code2": "fr", "enabled": false}})
		case "GET movies":
			send(map[string]any{"data": []any{map[string]any{"radarrId": 1, "profileId": 3}, map[string]any{"radarrId": 2, "profileId": nil}}})
		case "GET series":
			send(map[string]any{"data": []any{}})
		case "POST movies":
			for i, id := range r.Form["radarrid"] {
				given[id] = r.Form["profileid"][i]
			}
			w.WriteHeader(204)
		case "GET movies/wanted":
			send(map[string]any{"data": []any{map[string]any{"missing_subtitles": []any{map[string]any{"code2": "fr"}, map[string]any{"code2": "en"}}}, map[string]any{"missing_subtitles": []any{map[string]any{"code2": "fr"}}}}})
		case "GET episodes/wanted":
			send(map[string]any{"data": []any{}})
		case "PATCH movies":
			log = append(log, r.Form.Get("action")+" "+r.Form.Get("radarrid"))
			w.WriteHeader(204)
		default:
			t.Error(p)
		}
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"bazarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}, "clean": config.Map{"subtitle_languages": []any{"fr", "en"}}})
	w := NewWorker(c, Hooks{})
	s := c.SubsState()
	if err := w.subsRound(&s); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(on, " "); got != "opensubtitlescom embeddedsubtitles soustitreseu yifysubtitles subtitlecat" {
		t.Fatal("the free ones it knows are added, yours stay:", got)
	}
	if !sync || len(profiles) != 2 || fmt.Sprint(profiles[0]["mustContain"]) != "[x]" || given["2"] != "4" || given["1"] != "" || !slices.Contains(log, "profile [fr en de]") {
		t.Fatal(sync, profiles, given, log)
	}
	if s.Movies["fr"] != 2 || s.Movies["en"] != 1 || strings.Join(s.Offers, " ") != "SubDL SubSource BetaSeries" {
		t.Fatalf("%+v", s)
	}
	c.DB.KVSet(subsKey, s)
	if b, _ := json.Marshal(c.SubsState()); strings.Contains(string(b)+c.SubsText(), "SECRET") {
		t.Fatal("your accounts are never kept")
	}
	// one stays broken: out; one that you take out yourself: respected; yours broken: left alone
	status["yifysubtitles"], status["opensubtitlescom"] = "Throttled", "Bad password"
	on = slices.DeleteFunc(on, func(x string) bool { return x == "subtitlecat" })
	_ = w.subsRound(&s)
	s.Broken["yifysubtitles"] -= 6 * 86400
	_ = w.subsRound(&s)
	if got := strings.Join(on, " "); got != "opensubtitlescom embeddedsubtitles soustitreseu" || len(profiles) != 2 {
		t.Fatal(got)
	}
	// a file just made is searched once
	log = nil
	c.DB.UpsertItem("radarr-9", F{"app": "radarr", "arr_id": 9, "title": "F (2000)", "path": "/x", "status": "done", "last_modified": Now() - 3600})
	w.subsAfter(&s)
	w.subsAfter(&s)
	if strings.Join(log, " | ") != "sync 9 | scan-disk 9 | search-missing 9" {
		t.Fatal(log)
	}
	profiles = []map[string]any{{"profileId": 1, "groups": []any{}, "items": []any{}}}
	if err := w.subsRound(&s); err == nil {
		t.Fatal("a profile of the new kind is never sent back simplified")
	}
}

// Bazarr forgets a film whose file is away for a moment (it is being replaced), and takes it back as a new one, without its profile.
func TestAFilmBazarrTookBackHasItsProfileAgain(t *testing.T) {
	c, _ := newTestCtx(t)
	born, profile := map[string]string{"1": "10:00", "2": "10:00"}, map[string]any{"1": nil, "2": nil}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Method == "POST" {
			for i, id := range r.Form["radarrid"] {
				profile[id] = r.Form["profileid"][i]
			}
			return
		}
		l := []any{}
		if strings.HasSuffix(r.URL.Path, "movies") {
			for _, id := range []string{"1", "2"} {
				l = append(l, map[string]any{"radarrId": json.Number(id), "profileId": profile[id], "created_at_timestamp": born[id]})
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": l})
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"bazarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
	s := c.SubsState()
	round := func() {
		if err := c.subAssign(c.bazarr(), &s, 4); err != nil {
			t.Fatal(err)
		}
	}
	round()
	profile["1"], profile["2"], born["2"] = nil, nil, "12:00" // you took it away from the first; the second was replaced
	round()
	if profile["1"] != nil || profile["2"] != "4" {
		t.Fatal(profile)
	}
}

func TestOneFileBazarrCannotReadDoesNotHoldTheOthers(t *testing.T) {
	c, _ := newTestCtx(t)
	var log []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, id := r.FormValue("action"), r.FormValue("radarrid")
		log = append(log, a+" "+id)
		if a == "sync" { // Bazarr before 1.5
			w.WriteHeader(400)
		} else if a == "search-missing" && id == "1" {
			w.WriteHeader(500) // "Movie file not found. Path mapping issue?"
		}
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"bazarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
	for i := 1; i < 3; i++ {
		c.DB.UpsertItem(fmt.Sprintf("radarr-%d", i), F{"app": "radarr", "arr_id": i, "title": fmt.Sprint("Film ", i), "path": "/x", "status": "done", "last_modified": Now() - 3600})
	}
	w, s := NewWorker(c, Hooks{}), c.SubsState()
	w.subsAfter(&s)
	w.subsAfter(&s)
	if got := strings.Join(log, ", "); got != "sync 1, scan-disk 1, search-missing 1, sync 2, scan-disk 2, search-missing 2" {
		t.Fatal(got)
	}
}

func TestTheLastSiteCanBeSwitchedOff(t *testing.T) {
	c, _ := newTestCtx(t)
	on := []string{"yifysubtitles"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if l, there := r.PostForm["settings-general-enabled_providers"]; there { // as Bazarr reads it: [""] = none, nothing sent = nothing changed
			on = slices.DeleteFunc(l, func(x string) bool { return x == "" })
		}
		_, _ = fmt.Fprint(w, `{"data":[{"name":"yifysubtitles","status":"Throttled","retry":"-"}]}`)
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"bazarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k", "free_sites": false}})
	s := c.SubsState()
	s.Added["yifysubtitles"], s.Broken["yifysubtitles"] = Now()-9*86400, Now()-6*86400
	if err := c.subSites(c.bazarr(), &s, on, []string{"fr"}); err != nil || len(on) != 0 {
		t.Fatal(err, on)
	}
}

func TestAProfileOfForcedSubtitlesIsNotAProfileOfThatLanguage(t *testing.T) {
	c, _ := newTestCtx(t)
	forced := `{"id":1,"language":"fr","forced":"True","hi":"False","audio_exclude":"False"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "profiles") {
			_, _ = fmt.Fprintf(w, `[{"profileId":1,"name":"forced","cutoff":null,"items":[%s,{"id":2,"language":"en","forced":"False","hi":"False"}]},
				{"profileId":2,"name":"both","cutoff":null,"items":[%s,{"id":2,"language":"en","forced":"False","hi":"False"},{"id":3,"language":"fr","forced":"False","hi":"False"}]}]`, forced, forced)
		}
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"bazarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
	s := c.SubsState()
	if id, err := c.subProfile(c.bazarr(), &s, []string{"fr", "en"}); err != nil || id != 2 {
		t.Fatal(id, err)
	}
}
