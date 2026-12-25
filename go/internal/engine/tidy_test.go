//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
)

// A Radarr with films, a search in TheMovieDB, and what it was asked.
type libRadarr struct {
	mu     sync.Mutex
	movies []map[string]any
	online []map[string]any // what TheMovieDB answers
	down   bool             // TheMovieDB does not answer
	refuse bool             // new films are refused
	log    []string
}

func (f *libRadarr) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, _ := io.ReadAll(r.Body)
	send := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	p := strings.TrimPrefix(r.URL.Path, "/api/v3/")
	q := r.URL.Query()
	if r.Method != "GET" && p != "command" {
		f.log = append(f.log, strings.TrimSpace(r.Method+" "+p+" "+q.Get("deleteFiles")))
	}
	switch {
	case p == "movie" && r.Method == "GET":
		send(f.movies)
	case p == "movie" && r.Method == "POST":
		if f.refuse {
			w.WriteHeader(400)
			return
		}
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		m["id"], m["hasFile"] = 99.0, true
		f.movies = append(f.movies, m)
		send(m)
	case p == "movie/lookup":
		if f.down {
			w.WriteHeader(503)
			return
		}
		l := []any{}
		for _, m := range f.online {
			t := q.Get("term")
			if t == fmt.Sprintf("tmdb:%v", m["tmdbId"]) || t == "imdb:"+jstr(m, "imdbId") || strings.HasPrefix(t, jstr(m, "title")) {
				l = append(l, m)
			}
		}
		send(l)
	case strings.HasPrefix(p, "movie/") && r.Method == "DELETE":
		id, _ := strconv.Atoi(strings.TrimPrefix(p, "movie/"))
		for i, m := range f.movies {
			if jint(m, "id") == id {
				if mf, ok := m["movieFile"].(map[string]any); ok && q.Get("deleteFiles") == "true" {
					_ = os.Remove(jstr(mf, "path"))
				}
				f.movies = append(f.movies[:i:i], f.movies[i+1:]...)
				break
			}
		}
		send(map[string]any{})
	case strings.HasPrefix(p, "movie/"):
		send(map[string]any{})
	case p == "command" || strings.HasPrefix(p, "command/"):
		send(map[string]any{"id": 1, "status": "completed"})
	case p == "config/mediamanagement":
		send(map[string]any{})
	case p == "parse":
		send(map[string]any{"customFormatScore": 0})
	default:
		send([]any{})
	}
}

func library(t *testing.T) (*Ctx, *Worker, *libRadarr, string) {
	c, _ := newTestCtx(t)
	f := &libRadarr{online: []map[string]any{{"tmdbId": 603.0, "title": "The Matrix", "year": 1999.0}}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	_ = c.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}, "clean": config.Map{"doubles": true, "gone": true}})
	c.setPreflight(Preflight{State: "ok"})
	old := tidyMinBytes
	tidyMinBytes = 1000
	t.Cleanup(func() { tidyMinBytes = old })
	return c, NewWorker(c, Hooks{}), f, t.TempDir()
}

func film(t *testing.T, p, size, dur, tone string) string {
	t.Helper()
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	out, err := exec.Command("ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc=size=640x360:rate=10:duration="+dur+",scale="+strings.ReplaceAll(size, "x", ":"), "-f", "lavfi",
		"-i", "sine=frequency="+tone+":duration="+dur, "-c:v", "libx264", "-g", "10", "-c:a", "ac3", "-metadata:s:a:0", "language=eng", p).CombinedOutput()
	if err != nil {
		t.Fatal(string(out))
	}
	ago := time.Now().Add(-5 * time.Hour)
	_ = os.Chtimes(p, ago, ago)
	return p
}

func TestOneFilePerFilm(t *testing.T) {
	c, w, _, d := library(t)
	good := film(t, d+"/A (2020)/A.2020.1080p.mkv", "1920x1080", "24", "440")
	bad := film(t, d+"/A (2020)/A (2020) DVD.mkv", "640x360", "24", "440")
	trailer := film(t, d+"/A (2020)/A (2020)-trailer.mkv", "640x360", "24", "440")
	extra := film(t, d+"/A (2020)/A 2020 short bonus film.mkv", "640x360", "6", "440")
	cd1 := film(t, d+"/B (2020)/B.2020.cd1.mkv", "640x360", "24", "440")
	cd2 := film(t, d+"/B (2020)/B.2020.cd2.mkv", "640x360", "24", "440")
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "arr_id": 1, "title": "A (2020)", "path": bad, "orig_lang": "eng", "status": "done"})
	c.DB.UpsertItem("radarr-2", F{"app": "radarr", "arr_id": 2, "title": "B (2020)", "path": cd1, "orig_lang": "eng", "status": "done"})
	// episodes: the same one twice, and two different ones
	e1 := film(t, d+"/S/Season 1/S.S01E01.720p.mkv", "1280x720", "24", "440")
	e1b := film(t, d+"/S/Season 1/S - S01E01.mkv", "640x360", "24", "440")
	e2 := film(t, d+"/S/Season 1/S.S01E02.mkv", "640x360", "24", "440")
	c.DB.UpsertItem("sonarr-1", F{"app": "sonarr", "arr_id": 1, "title": "S S01E01", "path": e1, "orig_lang": "eng", "status": "done"})
	tt := c.TidyState()
	w.tidyRound(&tt)
	for p, want := range map[string]bool{good: true, bad: false, trailer: true, extra: true, cd1: true, cd2: true, e1: true, e1b: false, e2: true} {
		if exists(p) != want {
			t.Errorf("%s: there=%v", filepath.Base(p), !want)
		}
	}
	if s := c.TidyState(); s.Doubles != 2 || s.GB <= 0 || len(s.Lines) != 2 || s.Last == 0 || !strings.Contains(c.TidyText(), "2 second files") {
		t.Fatalf("%+v", s)
	}
	if c.DB.GetItem("radarr-1").Path != good {
		t.Fatal("Radarr's file is now the good one", c.DB.GetItem("radarr-1").Path)
	}
	// the best one cannot be read: nothing goes
	broken := film(t, d+"/C (2020)/C.2020.1080p.mkv", "1920x1080", "24", "440")
	ok := film(t, d+"/C (2020)/C.2020.mkv", "640x360", "24", "440")
	c.DB.UpsertItem("radarr-3", F{"app": "radarr", "arr_id": 3, "title": "C (2020)", "path": broken, "orig_lang": "eng", "status": "done"})
	fi, _ := os.Stat(broken)
	c.DB.CareSet(CareRow{ID: careID(fi.Size(), float64(fi.ModTime().Unix())), Key: "radarr-3", State: "damaged"})
	w.tidyDoubles(&tt)
	if exists(broken) || !exists(ok) {
		t.Fatal("the damaged one goes, the sound one stays")
	}
}

func TestFilmsRemovedFromTheMovieDB(t *testing.T) {
	c, w, f, d := library(t)
	mk := func(id int, title, imdb, status string) map[string]any {
		p := film(t, fmt.Sprintf("%s/%s (2020)/%s.2020.mkv", d, title, title), "640x360", "24", "440")
		m := map[string]any{"id": float64(id), "tmdbId": float64(1000 + id), "title": title, "year": 2020.0, "imdbId": imdb, "status": status, "path": filepath.Dir(p),
			"hasFile": true, "qualityProfileId": 4.0, "monitored": false, "sizeOnDisk": 2e9, "movieFile": map[string]any{"id": float64(id * 10), "path": p}}
		c.DB.UpsertItem(fmt.Sprintf("radarr-%d", id), F{"app": "radarr", "arr_id": id, "title": title + " (2020)", "path": p, "orig_lang": "eng", "status": "done"})
		f.movies = append(f.movies, m)
		return m
	}
	path := func(m map[string]any) string { return jstr(m["movieFile"].(map[string]any), "path") }
	moved := mk(1, "Moved", "tt1", "deleted")
	lost := mk(2, "Lost", "", "deleted")
	fine := mk(3, "Fine", "tt3", "released")
	f.online = append(f.online, map[string]any{"tmdbId": 5001.0, "title": "Moved again", "year": 2020.0, "imdbId": "tt1", "status": "released"},
		map[string]any{"tmdbId": 5002.0, "title": "Lost", "year": 1985.0, "imdbId": "tt9", "status": "released"}) // another film of the same name

	f.down = true
	tt := c.TidyState()
	w.tidyGone(&tt)
	if len(f.log) != 0 {
		t.Fatal("TheMovieDB does not answer: nothing is done", f.log)
	}
	f.down, f.refuse = false, true
	w.tidyGone(&tt)
	if strings.Join(f.log, "|") != "DELETE movie/1 false|POST movie" || !exists(path(moved)) || !exists(path(lost)) {
		t.Fatal(f.log)
	}
	if p := c.TidyState().Pending; len(p) != 1 || p[0]["path"] != moved["path"] || p[0]["monitored"] != false || p[0]["qualityProfileId"] != 4.0 {
		t.Fatalf("never forgotten: %+v", p)
	}
	f.refuse, f.log = false, nil
	tt = c.TidyState()
	w.tidyGone(&tt)
	if strings.Join(f.log, "|") != "POST movie" || len(c.TidyState().Pending) != 0 || !exists(path(moved)) {
		t.Fatal(f.log)
	}
	if it := c.DB.GetItem("radarr-99"); it == nil || it.Status != "done" || it.ArrID != 99 || c.DB.GetItem("radarr-1") != nil {
		t.Fatal("what is known of the film follows it")
	}
	if !exists(path(lost)) {
		t.Fatal("not on the first look")
	}
	tt.Seen["2"] = Now() - goneWait - 1
	f.log = nil
	w.tidyGone(&tt)
	if strings.Join(f.log, "|") != "DELETE movie/2 true" || exists(path(lost)) || !exists(path(fine)) || c.TidyState().Gone != 1 {
		t.Fatal(f.log)
	}

	// two entries of the same film, both with a file: the best one stays
	twinOld := mk(5, "Twin", "tt5", "deleted")
	twinNew := mk(6, "Twin", "tt5", "released")
	better := film(t, d+"/Twin new (2020)/Twin.2020.1080p.mkv", "1920x1080", "24", "440")
	twinNew["movieFile"], twinNew["path"] = map[string]any{"id": 60.0, "path": better}, filepath.Dir(better)
	f.online = append(f.online, map[string]any{"tmdbId": 1006.0, "title": "Twin", "year": 2020.0, "imdbId": "tt5", "status": "released"})
	f.log = nil
	w.tidyGone(&tt)
	if len(f.log) != 0 {
		t.Fatal("nothing is deleted at the first look", f.log)
	}
	tt.Seen["5"] = Now() - goneWait - 1
	w.tidyGone(&tt)
	if strings.Join(f.log, "|") != "DELETE movie/5 true" || exists(path(twinOld)) || !exists(better) || c.TidyState().Doubles != 1 {
		t.Fatal(f.log)
	}
}
