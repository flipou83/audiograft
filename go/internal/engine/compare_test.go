//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
)

func bigFile(t *testing.T, p string, size int) string {
	t.Helper()
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
	ago := time.Now().Add(-5 * time.Hour)
	_ = os.Chtimes(p, ago, ago)
	return p
}

func quality(id int) map[string]any { return map[string]any{"quality": map[string]any{"id": id}} }

func TestTheDiskIsComparedWithRadarr(t *testing.T) {
	c, _ := newTestCtx(t)
	old := tidyMinBytes
	tidyMinBytes = 1000
	t.Cleanup(func() { tidyMinBytes = old })
	d := t.TempDir()
	mk := func(id int, title string, year int, file string, size int, has bool) map[string]any {
		m := map[string]any{"id": id, "tmdbId": 100 + id, "title": title, "year": year, "path": fmt.Sprintf("%s/%s (%d)", d, title, year), "hasFile": has, "qualityProfileId": 4, "monitored": false, "minimumAvailability": "released"}
		if has {
			m["movieFile"] = map[string]any{"id": id, "path": fmt.Sprintf("%s/%s (%d)/%s", d, title, year, file), "size": size}
		}
		return m
	}
	movies := []map[string]any{mk(1, "Fine", 2001, "a.mkv", 2000, true), mk(2, "Lost", 2002, "b.mkv", 2000, true), mk(3, "Changed", 2003, "c.mkv", 2000, true), mk(4, "Unseen", 2004, "", 0, false),
		mk(5, "Really Missing", 2005, "", 0, false), mk(6, "Renamed", 2006, "", 0, false), mk(7, "Working", 2007, "w.mkv", 2000, true)}
	bigFile(t, d+"/Fine (2001)/a.mkv", 2000)
	_ = os.MkdirAll(d+"/Lost (2002)", 0o755)
	bigFile(t, d+"/Changed (2003)/c.mkv", 3000)
	unseen := bigFile(t, d+"/Unseen (2004)/Unseen.2004.1080p.mkv", 2000)
	bigFile(t, d+"/Renamed 2006 [1080p]/r.mkv", 2000)
	bigFile(t, d+"/Newcomer (2010) {tmdb-900}/n.mkv", 2000)
	bigFile(t, d+"/By.Its.Name.2011.1080p/n.mkv", 2000)
	bigFile(t, d+"/Holiday videos/n.mkv", 2000)
	bigFile(t, d+"/Fine 2001 copy/n.mkv", 2000)
	bigFile(t, d+"/Papers/readme.txt", 5000)
	c.DB.UpsertItem("radarr-7", F{"app": "radarr", "arr_id": 7, "title": "Working (2007)", "path": "x", "status": "running"})
	online := []map[string]any{{"tmdbId": 900, "title": "Newcomer", "year": 2010}, {"tmdbId": 901, "title": "By Its Name", "year": 2011}, {"tmdbId": 106, "title": "Renamed", "year": 2006}, {"tmdbId": 101, "title": "Fine", "year": 2001}}
	var log []string
	root := d
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		send := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		switch p := strings.TrimPrefix(r.URL.Path, "/api/v3/"); {
		case p == "rootfolder":
			send([]any{map[string]any{"path": root + "/"}})
		case p == "movie" && r.Method == "GET":
			send(movies)
		case p == "movie":
			log = append(log, fmt.Sprintf("add %v %s profile=%v watched=%v search=%v", m["title"], filepath.Base(jstr(m, "path")), m["qualityProfileId"], m["monitored"], m["addOptions"]))
			m["id"], m["hasFile"] = 50+len(log), true
			m["movieFile"] = map[string]any{"path": jstr(m, "path") + "/n.mkv", "size": 2000}
			movies = append(movies, m)
			send(m)
		case p == "movie/lookup":
			l := []any{}
			for _, x := range online {
				if q := r.URL.Query().Get("term"); q == fmt.Sprint("tmdb:", x["tmdbId"]) || q == newsName(fmt.Sprint(x["title"], " ", x["year"])) {
					l = append(l, x)
				}
			}
			send(l)
		case strings.HasPrefix(p, "movie/"):
			log = append(log, fmt.Sprint("path ", m["title"], " -> ", filepath.Base(jstr(m, "path"))))
			for i := range movies {
				if fmt.Sprint(movies[i]["id"]) == p[6:] {
					movies[i] = m
				}
			}
			send(m)
		case p == "manualimport" && r.Method == "GET": // as Radarr gives a file of the library it does not know: not read at all
			send([]any{map[string]any{"path": unseen, "quality": quality(0), "languages": []any{map[string]any{"id": 0}}}})
		case p == "manualimport":
			send([]any{map[string]any{"path": unseen, "quality": quality(7), "languages": []any{map[string]any{"id": 1}}}})
		case p == "command":
			if l, ok := m["files"].([]any); ok {
				x := l[0].(map[string]any)
				log = append(log, fmt.Sprint("import ", filepath.Base(jstr(x, "path")), " ", x["movieId"], " ", x["quality"], x["languages"]))
			} else {
				log = append(log, fmt.Sprint("read ", m["movieId"]))
			}
			send(map[string]any{"id": 1})
		}
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
	w := NewWorker(c, Hooks{})
	round := func() string { log = nil; w.compareRound(); return strings.Join(log, " | ") }
	want := "read 2 | read 3 | read 4 | add By Its Name By.Its.Name.2011.1080p profile=4 watched=false search=map[searchForMovie:false] | " +
		"add Newcomer Newcomer (2010) {tmdb-900} profile=4 watched=false search=map[searchForMovie:false] | path Renamed -> Renamed 2006 [1080p] | read 6"
	if got := round(); got != want {
		t.Fatal(got)
	}
	s := c.CompareState()
	if x := s.Apps["radarr"]; x.Files != 4 || x.N != [5]int{1, 1, 1, 1, 1} || !strings.HasSuffix(x.Unknown[0], "Holiday videos") || !strings.HasSuffix(x.Double[0], "Fine 2001 copy") || s.Added != 2 {
		t.Fatalf("%+v", x)
	}
	if got := round(); got != "read 6" { // its folder is known now
		t.Fatal("asked once:", got)
	}
	s = c.CompareState()
	for k := range s.Tried {
		s.Tried[k] -= 86400
	}
	c.DB.KVSet(compareKey, s)
	if got := round(); got != "import Unseen.2004.1080p.mkv 4 map[quality:map[id:7]] [map[id:1]]" {
		t.Fatal("the day after, by hand:", got)
	}
	// Radarr has read them again: nothing is left
	movies[1]["hasFile"], movies[3]["hasFile"] = false, true
	movies[5]["hasFile"], movies[5]["movieFile"] = true, map[string]any{"path": d + "/Renamed 2006 [1080p]/r.mkv", "size": 2000}
	movies[2]["movieFile"].(map[string]any)["size"] = 3000
	movies[3]["movieFile"] = map[string]any{"path": unseen, "size": 2000}
	if got := round(); got != "" {
		t.Fatal(got)
	}
	if s = c.CompareState(); s.Fixed < 4 || len(s.Tried) != 0 || s.Apps["radarr"].N != [5]int{0, 0, 0, 1, 1} || !strings.Contains(c.CompareText(), "2 folders added") {
		t.Fatalf("%+v %s", s, c.CompareText())
	}
	// the disk is not there: nothing is said of the films
	_ = os.Rename(d, d+".away")
	defer func() { _ = os.Rename(d+".away", d) }()
	_ = os.MkdirAll(d, 0o755)
	if got := round(); got != "" || len(c.CompareState().Apps["radarr"].Away) != 1 || c.CompareState().Apps["radarr"].N[0] != 0 {
		t.Fatal("a disk that is not mounted:", got, c.CompareState().Apps["radarr"])
	}
	_ = os.Remove(d)
}

func TestTheDiskIsComparedWithSonarr(t *testing.T) {
	c, _ := newTestCtx(t)
	old := tidyMinBytes
	tidyMinBytes = 1000
	t.Cleanup(func() { tidyMinBytes = old })
	d := t.TempDir()
	good := bigFile(t, d+"/Show/Season 1/Show.S01E01.mkv", 2000)
	bigFile(t, d+"/Show/Season 1/Show.S01E02.mkv", 2000)    // not seen
	bigFile(t, d+"/Show/Season 1/Show.S01E01.720p.mkv", 20) // too small to be an episode
	bigFile(t, d+"/New Show (2015) [tvdbid-77]/Season 1/New.Show.S01E01.mkv", 2000)
	var log []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		send := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		switch p := strings.TrimPrefix(r.URL.Path, "/api/v3/"); {
		case p == "rootfolder":
			send([]any{map[string]any{"path": d}})
		case p == "series" && r.Method == "GET":
			send([]any{map[string]any{"id": 1, "tvdbId": 5, "title": "Show", "year": 2000, "path": d + "/Show", "qualityProfileId": 2, "monitored": true, "seasonFolder": true, "statistics": map[string]any{"episodeFileCount": 2}}})
		case p == "series":
			log = append(log, fmt.Sprint("add ", m["title"], " ", m["qualityProfileId"], m["seasonFolder"], m["addOptions"]))
			m["id"] = 9
			send(m)
		case p == "series/lookup":
			send([]any{map[string]any{"tvdbId": 77, "title": "New Show", "year": 2015}})
		case p == "episodefile":
			send([]any{map[string]any{"id": 1, "path": good, "size": 2000}, map[string]any{"id": 2, "path": d + "/Show/Season 1/gone.mkv", "size": 5}})
		case p == "episode":
			send([]any{map[string]any{"id": 11, "seasonNumber": 1, "episodeNumber": 1, "hasFile": true}, map[string]any{"id": 12, "seasonNumber": 1, "episodeNumber": 2, "hasFile": false}, map[string]any{"id": 13, "seasonNumber": 1, "episodeNumber": 3, "hasFile": true}})
		case p == "manualimport" && r.Method == "POST":
			send([]any{map[string]any{"quality": quality(3), "languages": []any{}}})
		case p == "manualimport":
			if !strings.HasSuffix(r.URL.Query().Get("folder"), "/Show/Season 1") {
				t.Error(r.URL.RawQuery)
			}
			send([]any{map[string]any{"path": d + "/Show/Season 1/Show.S01E02.mkv"}})
		case p == "command":
			if l, ok := m["files"].([]any); ok {
				log = append(log, fmt.Sprint("import ", l[0].(map[string]any)["episodeIds"], l[0].(map[string]any)["quality"]))
			} else {
				log = append(log, fmt.Sprint("read ", m["seriesId"]))
			}
			send(map[string]any{"id": 1})
		}
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"sonarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
	w := NewWorker(c, Hooks{})
	w.compareRound()
	if got := strings.Join(log, " | "); got != "read 1 | read 1 | add New Show 2 true map[monitor:existing searchForCutoffUnmetEpisodes:false searchForMissingEpisodes:false]" {
		t.Fatal(got)
	}
	if x := c.CompareState().Apps["sonarr"]; x.N != [5]int{1, 1, 0, 0, 0} || x.Files != 2 {
		t.Fatalf("%+v", x)
	}
	s := c.CompareState()
	for k := range s.Tried {
		s.Tried[k] -= 86400
	}
	c.DB.KVSet(compareKey, s)
	log = nil
	w.compareRound()
	if !strings.Contains(strings.Join(log, "|"), "import [12] map[quality:map[id:3]]") {
		t.Fatal(log)
	}
}
