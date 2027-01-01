//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
)

func TestMissingFilmsAreSearchedQuietly(t *testing.T) {
	c, _ := newTestCtx(t)
	ago := func(h float64) string {
		return time.Now().Add(-time.Duration(h * float64(time.Hour))).UTC().Format(time.RFC3339)
	}
	var movies, eps, grabs, line []map[string]any
	var log []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sonarr := r.Header.Get("X-Api-Key") == "s"
		send := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		switch p := strings.TrimPrefix(r.URL.Path, "/api/v3/"); p {
		case "wanted/missing":
			if r.URL.Query().Get("monitored") != "true" {
				t.Error("only what is watched")
			}
			l := movies
			if sonarr {
				l = eps
			}
			send(map[string]any{"records": l})
		case "history/since":
			send(grabs)
		case "queue":
			send(map[string]any{"records": line})
		case "command":
			b, _ := io.ReadAll(r.Body)
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			log = append(log, fmt.Sprint(m["name"], m["movieIds"], m["episodeIds"], m["seriesId"], m["seasonNumber"]))
			send(map[string]any{"id": 1})
		}
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "r"}})
	w := NewWorker(c, Hooks{})
	round := func() string { log = nil; w.seekRound(); return strings.Join(log, " | ") }
	film := func(id int, last string, out bool) map[string]any {
		return map[string]any{"id": id, "title": fmt.Sprint("F", id), "year": 2000, "isAvailable": out, "lastSearchTime": last}
	}
	movies = []map[string]any{film(1, ago(500), true), film(2, "", false), film(3, ago(900), true), film(4, ago(2), true), film(5, "", true), film(6, "", true)}
	line = []map[string]any{{"id": 1, "downloadId": "A", "sizeleft": 5, "movie": map[string]any{"id": 5}}}
	grabs = []map[string]any{{"movieId": 6, "date": ago(3)}}
	if got := round(); got != "MoviesSearch[3] <nil> <nil> <nil>" {
		t.Fatal("out, not coming, not taken today, waiting longest:", got)
	}
	if got := round(); got != "MoviesSearch[1] <nil> <nil> <nil>" {
		t.Fatal("the next one:", got)
	}
	if got := round(); got != "" {
		t.Fatal("the others rest:", got)
	}
	s := c.SeekState()
	s.Tries["radarr|3"].At -= 4 * 86400
	c.DB.KVSet(seekKey, s)
	if got := round(); got != "MoviesSearch[3] <nil> <nil> <nil>" {
		t.Fatal("three days later:", got)
	}
	s = c.SeekState()
	s.Tries["radarr|3"].At -= 4 * 86400
	c.DB.KVSet(seekKey, s)
	if got := round(); got != "" {
		t.Fatal("found twice nothing: a week now:", got)
	}
	grabs = append(grabs, map[string]any{"movieId": 3, "date": ago(0)})
	round()
	if s = c.SeekState(); s.Found != 1 || s.Asked != 3 || s.Missing["radarr"] != 5 || !strings.Contains(c.SeekText(), "3 searches, 1 brought something") {
		t.Fatalf("%+v", s)
	}

	_ = c.Cfg.Update(config.Map{"radarr": config.Map{"enabled": false}, "sonarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "s"}})
	line, grabs = nil, nil
	ep := func(id, season, n int, aired string) map[string]any {
		return map[string]any{"id": id, "seriesId": 9, "seasonNumber": season, "episodeNumber": n, "airDateUtc": aired, "series": map[string]any{"title": "S"}}
	}
	eps = []map[string]any{ep(1, 1, 1, ago(900)), ep(2, 1, 2, ago(900)), ep(3, 1, 3, ago(900)), ep(4, 1, 4, ago(900)), ep(5, 2, 1, ago(3)), ep(6, 2, 2, "")}
	if got := round(); got != "SeasonSearch<nil> <nil> 9 1" {
		t.Fatal("a whole season at once:", got)
	}
	eps = []map[string]any{ep(7, 3, 1, ago(900)), ep(8, 3, 2, ago(2))}
	if got := round(); got != "EpisodeSearch<nil> [7] <nil> <nil>" {
		t.Fatal("one episode, not the one of today:", got)
	}
}

func TestTheFilesOfATorrentAreRead(t *testing.T) {
	f := func(prio int, names ...string) (l []clients.File) {
		for _, n := range names {
			l = append(l, clients.File{Name: n, Priority: prio})
		}
		return l
	}
	for _, x := range []struct {
		l    []clients.File
		want string
	}{
		{f(1, "A/A.2020.mkv", "A/A.nfo", "A/www.site.com"), ""},
		{f(1, "A/a.rar", "A/a.r00"), ""},
		{f(1, "A.2020.mkv.lnk"), "virus"},
		{f(1, "A/A.2020.mkv", "A/codec.EXE"), "virus"},
		{f(1, "A/readme.txt"), "no film"},
		{f(0, "A/A.2020.mkv"), "is wanted"},
	} {
		if got := badFiles(x.l); (x.want == "") != (got == "") || !strings.Contains(got, x.want) {
			t.Errorf("%v: %q", x.l, got)
		}
	}
}

func TestSlowAndBrokenTorrents(t *testing.T) {
	c, _ := newTestCtx(t)
	files, slowed, resumed := `[{"name":"A.mkv","priority":1}]`, "0", 0
	qb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "auth/login"):
			fmt.Fprint(w, "Ok.")
		case strings.HasSuffix(r.URL.Path, "torrents/files"):
			fmt.Fprint(w, files)
		case strings.HasSuffix(r.URL.Path, "speedLimitsMode"):
			fmt.Fprint(w, slowed)
		case strings.HasSuffix(r.URL.Path, "torrents/start"):
			resumed++
		}
	}))
	defer qb.Close()
	_ = c.Cfg.Update(config.Map{"qbittorrent": config.Map{"url": qb.URL, "username": "u", "password": "p"}, "queue": config.Map{"adapt": false}}) // limits fixed by the person
	q := &QueueCare{}
	at := func(state string, progress float64) torrentSeen {
		return torrentSeen{clients.Torrent{Hash: "aa", State: state, Progress: progress}, "", false, state != "stoppedDL"}
	}
	have := pull{torrent: true, left: 9e9, owner: map[string]any{"hasFile": true}}
	none := pull{torrent: true, left: 9e9, owner: map[string]any{"hasFile": false}}
	// 9 GB left; 40 MB received in six hours: a month and a half
	slow := func() *queued { return &queued{Seen: true, Moved: Now(), From: Now() - 6.1*3600, Then: 9e9 + 40e6} }
	ok := func() *queued { return &queued{Seen: true, Moved: Now(), From: Now() - 6.1*3600, Then: 9e9 + 1e9} }
	long := &queued{Seen: true, Moved: Now() - 3*3600}
	for _, x := range []struct {
		say  string
		p    pull
		k    *queued
		t    torrentSeen
		want string
	}{
		{"too slow", have, slow(), at("downloading", .1), "too slow: "},
		{"fast enough", have, ok(), at("downloading", .1), ""},
		{"a slow one is better than nothing, up to a point", none, &queued{Seen: true, Moved: Now(), From: Now() - 6.1*3600, Then: 9e9 + 600e6}, at("downloading", .1), ""},
		{"the same for a film already there", have, &queued{Seen: true, Moved: Now(), From: Now() - 6.1*3600, Then: 9e9 + 600e6}, at("downloading", .1), "too slow"},
		{"nothing for three hours", have, long, at("stalledDL", .1), "received nothing for 3.0 h"},
		{"almost finished: more patience", have, long, at("stalledDL", .95), ""},
		{"no list of files", have, &queued{Moved: Now() - 1.2*3600}, at("metaDL", 0), "list of files"},
		{"paused", have, slow(), at("stoppedDL", .1), ""},
	} {
		if got := c.badTorrent(q, "radarr", x.p, x.k, x.t, true, false); (x.want == "") != (got == "") || !strings.Contains(got, x.want) {
			t.Errorf("%s: %q", x.say, got)
		}
	}
	slowed = "1"
	if got := c.badTorrent(q, "radarr", have, slow(), at("downloading", .1), true, false); got != "" {
		t.Error("slowed down on purpose:", got)
	}
	k := &queued{Seen: true, Moved: Now()}
	for i := 1; i <= 7; i++ { // three starts, then a check of what was received, two starts again
		if got := c.badTorrent(q, "radarr", have, k, at("error", .1), true, false); (got != "") != (i == 7) {
			t.Error("started again first:", i, got)
		}
	}
	if resumed != 5 {
		t.Error(resumed)
	}
	files = `[{"name":"A/A.mkv.lnk","priority":1}]`
	if got := c.badTorrent(q, "radarr", have, &queued{Moved: Now()}, at("downloading", .1), true, false); !strings.Contains(got, "virus") {
		t.Error("read before it is downloaded:", got)
	}
	_ = c.Cfg.Update(config.Map{"queue": config.Map{"ignore": []any{"mytracker", "Keep"}}})
	if !ignoredPull(c.Config(), pull{title: "A.Keep.B"}, clients.Torrent{}) || !ignoredPull(c.Config(), pull{title: "x"}, clients.Torrent{Tracker: "https://mytracker.org/a"}) || ignoredPull(c.Config(), pull{title: "x"}, clients.Torrent{Tags: "a, b"}) {
		t.Error("what must be left alone")
	}
}
