//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
)

func addFilm(t *testing.T, c *Ctx, f *libRadarr, dir string, id, year int, title, imdb, status, dur, size string) map[string]any {
	p := film(t, fmt.Sprintf("%s/%s (%d)/%s.%d.mkv", dir, title, year, title, year), size, dur, "440")
	m := map[string]any{"id": float64(id), "tmdbId": float64(1000 + id), "title": title, "year": float64(year), "imdbId": imdb, "status": status, "path": filepath.Dir(p),
		"hasFile": true, "qualityProfileId": 4.0, "monitored": false, "sizeOnDisk": 2e9, "movieFile": map[string]any{"id": float64(id * 10), "path": p}}
	c.DB.UpsertItem(fmt.Sprintf("radarr-%d", id), F{"app": "radarr", "arr_id": id, "title": fmt.Sprintf("%s (%d)", title, year), "path": p, "orig_lang": "eng", "status": "done"})
	f.movies = append(f.movies, m)
	return m
}
func filmPath(m map[string]any) string { return jstr(m["movieFile"].(map[string]any), "path") }

func TestAFilmThatIsBackIsKept(t *testing.T) {
	c, w, f, d := library(t)
	m := addFilm(t, c, f, d, 2, 2020, "Lost", "tt2", "deleted", "12", "320x240")
	// the metadata server knows the film again under its OLD number
	f.online = append(f.online, map[string]any{"tmdbId": 1002.0, "title": "Lost", "year": 2020.0, "imdbId": "tt2", "status": "released"})
	tt := c.TidyState()
	tt.Seen["2"] = Now() - goneWait - 1
	w.tidyGone(&tt)
	if !exists(filmPath(m)) {
		t.Fatal("film deleted though tmdb:<old> answers", f.log)
	}
}

func TestNoAnswerIsNoProof(t *testing.T) {
	c, w, f, d := library(t)
	m := addFilm(t, c, f, d, 2, 2020, "Lost", "tt2", "deleted", "12", "320x240")
	f.online = append(f.online, map[string]any{"tmdbId": 7000.0, "title": "Renamed", "year": 2020.0, "imdbId": "tt2", "status": "released"})
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Query().Get("term"), "imdb:") {
			rw.WriteHeader(503)
			return
		}
		f.ServeHTTP(rw, r)
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"radarr": config.Map{"url": srv.URL}})
	tt := c.TidyState()
	tt.Seen["2"] = Now() - goneWait - 1
	w.tidyGone(&tt)
	if !exists(filmPath(m)) {
		t.Fatal("imdb lookup in error, film deleted", f.log)
	}
}

func TestTwoFilmsOfOneTitleAreKept(t *testing.T) {
	c, w, f, d := library(t)
	a := addFilm(t, c, f, d, 5, 2016, "Promise", "", "deleted", "10", "320x240")
	b := addFilm(t, c, f, d, 6, 2017, "Promise", "tt6", "released", "24", "640x360")
	f.online = append(f.online, map[string]any{"tmdbId": 1006.0, "title": "Promise", "year": 2017.0, "imdbId": "tt6", "status": "released"})
	tt := c.TidyState()
	w.tidyGone(&tt)
	if !exists(filmPath(a)) || !exists(filmPath(b)) {
		t.Fatal("another film deleted on FIRST look, durations 10 vs 24 s", f.log)
	}
}

func TestOneFileSeenTwiceIsKept(t *testing.T) {
	c, w, f, d := library(t)
	a := addFilm(t, c, f, d+"/films", 5, 2020, "Twin", "tt5", "deleted", "12", "320x240")
	if err := os.Symlink(d+"/films", d+"/share"); err != nil {
		t.Fatal(err)
	}
	b := deepCopy(a)
	b["id"], b["tmdbId"], b["status"] = 6.0, 1006.0, "released"
	b["path"] = strings.Replace(jstr(a, "path"), "/films/", "/share/", 1)
	b["movieFile"] = map[string]any{"id": 60.0, "path": strings.Replace(filmPath(a), "/films/", "/share/", 1)}
	f.movies = append(f.movies, b)
	f.online = append(f.online, map[string]any{"tmdbId": 1006.0, "title": "Twin", "year": 2020.0, "imdbId": "tt5", "status": "released"})
	tt := c.TidyState()
	w.tidyGone(&tt)
	if !exists(filmPath(b)) {
		t.Fatal("the only copy is deleted", f.log)
	}
}

func TestHalvesAndCutsAreKept(t *testing.T) {
	c, w, _, d := library(t)
	mk := func(p, src string, dur string) string {
		film(t, p, "320x240", dur, "440")
		return p
	}
	a := mk(d+"/Ben (1959)/Ben.1959.1of2.mkv", "", "24")
	b := mk(d+"/Ben (1959)/Ben.1959.2of2.mkv", "", "23")
	x := mk(d+"/Cut (2001)/Cut.2001.Theatrical.mkv", "", "20")
	y := mk(d+"/Cut (2001)/Cut.2001.Extended.mkv", "", "30")
	q := mk(d+"/Fr (2001)/Fr.2001.Disque1.mkv", "", "20")
	r := mk(d+"/Fr (2001)/Fr.2001.Disque2.mkv", "", "20")
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "arr_id": 1, "title": "Ben (1959)", "path": a, "orig_lang": "eng", "status": "done"})
	c.DB.UpsertItem("radarr-2", F{"app": "radarr", "arr_id": 2, "title": "Cut (2001)", "path": x, "orig_lang": "eng", "status": "done"})
	c.DB.UpsertItem("radarr-3", F{"app": "radarr", "arr_id": 3, "title": "Fr (2001)", "path": q, "orig_lang": "eng", "status": "done"})
	tt := c.TidyState()
	w.tidyDoubles(&tt)
	for _, p := range []string{a, b, x, y, q, r} {
		if !exists(p) {
			t.Error("deleted:", filepath.Base(p))
		}
	}
}

func TestAFilmIsNotAddedTwice(t *testing.T) {
	c, w, f, d := library(t)
	addFilm(t, c, f, d, 5, 2020, "Moved", "tt5", "deleted", "4", "320x240")
	addFilm(t, c, f, d, 6, 2020, "Moved", "tt5", "deleted", "4", "320x240")
	f.online = append(f.online, map[string]any{"tmdbId": 7000.0, "title": "Moved", "year": 2020.0, "imdbId": "tt5", "status": "released"})
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { // as Radarr: one entry per number
		if r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/movie") {
			f.mu.Lock()
			for _, m := range f.movies {
				if jint(m, "tmdbId") == 7000 {
					f.mu.Unlock()
					rw.WriteHeader(400)
					return
				}
			}
			f.mu.Unlock()
		}
		f.ServeHTTP(rw, r)
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"radarr": config.Map{"url": srv.URL}})
	tt := c.TidyState()
	for range 3 {
		w.tidyGone(&tt)
	}
	if len(tt.Pending) != 0 {
		t.Fatal("pending for ever; radarr has", len(f.movies), "entries, pending", len(tt.Pending))
	}
}

func TestSitesOfBazarrAreNeverWiped(t *testing.T) {
	c, _ := newTestCtx(t)
	on := []string{"opensubtitlescom", "addic7ed"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		switch r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api/") {
		case "GET system/status":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"bazarr_version": "1.6"}})
		case "GET system/settings":
			_, _ = w.Write([]byte(`{}`))
		case "POST system/settings":
			if l := r.Form["settings-general-enabled_providers"]; l != nil {
				on = l
			}
			w.WriteHeader(204)
		}
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"bazarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
	s := c.SubsState()
	err := NewWorker(c, Hooks{}).subsRound(&s)
	if !strings.Contains(strings.Join(on, " "), "opensubtitlescom") {
		t.Fatal("the owner's sites are gone:", on, err)
	}
}

func TestAnotherIndexerWithALongerName(t *testing.T) {
	c, _ := newTestCtx(t)
	mk := func(id int, name string) map[string]any {
		return map[string]any{"id": float64(id), "name": name, "definitionName": strings.ToLower(name), "enable": true, "privacy": "public", "indexerUrls": []any{"https://x"},
			"fields": []any{map[string]any{"name": "baseUrl", "value": "https://x"}}}
	}
	list := []map[string]any{mk(1, "Galaxy"), mk(2, "GalaxyClone")}
	var log []string
	next := 10
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		send := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		p := strings.TrimPrefix(r.URL.Path, "/api/v1/")
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		switch {
		case p == "indexer" && r.Method == "GET":
			send(list)
		case p == "indexer/schema":
			send([]any{mk(0, "Galaxy")}) // the clone has no new definition: it stays in the health message
		case p == "health":
			send([]any{map[string]any{"source": "OutdatedDefinitionCheck", "message": "Indexers are obsolete or have been updated: GalaxyClone. Please remove and (or) re-add to Prowlarr"}})
		case p == "indexer" && r.Method == "POST":
			next++
			m["id"] = float64(next)
			list = append(list, m)
			log = append(log, "add "+jstr(m, "name"))
			send(m)
		case strings.HasPrefix(p, "indexer/") && r.Method != "POST":
			for i, x := range list {
				if fmt.Sprint(x["id"]) == p[8:] {
					if r.Method == "DELETE" {
						list = append(list[:i:i], list[i+1:]...)
						log = append(log, "delete "+jstr(x, "name"))
					} else {
						list[i] = m
					}
					break
				}
			}
			send(map[string]any{})
		case p == "indexer/test":
			send(map[string]any{})
		default:
			send([]any{})
		}
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"prowlarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}, "indexers": config.Map{"offers": false}})
	w := NewWorker(c, Hooks{})
	s := c.IndexerCareState()
	for range 3 {
		_ = w.indexerRound(&s)
	}
	if len(log) > 0 {
		t.Fatal("nothing to do:", log)
	}
}

// the internet of the indexers is cut (VPN down) but a local one (bitmagnet) goes on
func TestAnIndexerAtHomeProvesNothing(t *testing.T) {
	c, _ := newTestCtx(t)
	mk := func(id int, name, url, priv string) map[string]any {
		return map[string]any{"id": float64(id), "name": name, "definitionName": name, "enable": true, "privacy": priv, "fields": []any{map[string]any{"name": "baseUrl", "value": url}}}
	}
	list := []map[string]any{mk(1, "bitmagnet", "http://192.168.1.5:3333/torznab", "private"), mk(2, "A", "https://a.org", "public"), mk(3, "B", "https://b.org", "public"), mk(4, "C", "https://c.org", "public")}
	var log []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		send := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		p := strings.TrimPrefix(r.URL.Path, "/api/v1/")
		switch {
		case p == "indexer":
			send(list)
		case p == "indexerstatus":
			l := []any{}
			for _, i := range []int{2, 3, 4} {
				l = append(l, map[string]any{"indexerId": i, "disabledTill": time.Now().UTC().Add(time.Hour).Format(time.RFC3339), "mostRecentFailure": time.Now().UTC().Format(time.RFC3339)})
			}
			send(l)
		case p == "indexer/test":
			w.WriteHeader(400)
			send([]any{map[string]any{"errorMessage": "Unable to connect to indexer"}})
		case r.Method == "DELETE":
			log = append(log, p)
			send(map[string]any{})
		default:
			send([]any{})
		}
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"prowlarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}, "indexers": config.Map{"offers": false}})
	w := NewWorker(c, Hooks{})
	s := c.IndexerCareState()
	for range 14 {
		_ = w.indexerRound(&s)
	}
	if len(log) > 0 {
		t.Fatal("every public indexer deleted:", log)
	}
}

func TestTwoRootsOnOneShare(t *testing.T) {
	c, _ := newTestCtx(t)
	old := tidyMinBytes
	tidyMinBytes = 1000
	t.Cleanup(func() { tidyMinBytes = old })
	d := t.TempDir()
	bigFile(t, d+"/media/Film (2001)/Film.2001.mkv", 2000)
	bigFile(t, d+"/media/Shogun (2024)/Season 01/Shogun.S01E01.mkv", 2000)
	_ = os.Symlink(d+"/media", d+"/share")
	var log []string
	looks := 0
	film := map[string]any{"id": 1, "tmdbId": 5, "title": "Film", "year": 2001, "path": d + "/media/Film (2001)", "hasFile": true, "qualityProfileId": 4, "monitored": true, "movieFile": map[string]any{"path": d + "/media/Film (2001)/Film.2001.mkv", "size": 2000}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		send := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		switch p := strings.TrimPrefix(r.URL.Path, "/api/v3/"); {
		case p == "rootfolder":
			send([]any{map[string]any{"path": d + "/media"}, map[string]any{"path": d + "/share"}})
		case p == "movie" && r.Method == "GET":
			send([]any{film})
		case p == "movie/lookup":
			looks++
			if strings.HasPrefix(r.URL.Query().Get("term"), "shogun") {
				send([]any{map[string]any{"tmdbId": 77, "title": "Shogun", "year": 2024}})
				return
			}
			send([]any{film})
		case p == "movie":
			var m map[string]any
			_ = json.NewDecoder(r.Body).Decode(&m)
			log = append(log, "add film at "+strings.TrimPrefix(jstr(m, "path"), d))
			m["id"] = 9
			send(m)
		default:
			send(map[string]any{})
		}
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
	w := NewWorker(c, Hooks{})
	w.compareRound()
	s := c.CompareState()
	if len(log) != 0 || looks != 0 || len(s.Apps["radarr"].Double) != 0 {
		t.Fatal(log, "lookups", looks, "double", s.Apps["radarr"].Double)
	}
}
