//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
)

type lineArr struct {
	mu    sync.Mutex
	queue []map[string]any
	files map[string][]map[string]any // download -> files of the manual import
	says  map[string]any              // download -> what the second look answers
	log   []string
	busy  bool
	cards map[string]map[string]any // "series/5" -> the whole card
}

func (f *lineArr) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, _ := io.ReadAll(r.Body)
	send := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	p := strings.TrimPrefix(r.URL.Path, "/api/v3/")
	q := r.URL.Query()
	switch {
	case p == "command" && r.Method == "GET":
		if f.busy {
			send([]any{map[string]any{"name": "ManualImport", "status": "started"}})
		} else {
			send([]any{})
		}
	case strings.HasPrefix(p, "movie/") || strings.HasPrefix(p, "series/"):
		if card := f.cards[p]; card != nil {
			send(card)
			return
		}
		send(map[string]any{})
	case p == "queue":
		send(map[string]any{"records": f.queue})
	case strings.HasPrefix(p, "queue/") && r.Method == "DELETE":
		f.log = append(f.log, "drop "+p[6:]+" block="+q.Get("blocklist"))
		for i, x := range f.queue {
			if fmt.Sprint(x["id"]) == p[6:] {
				f.queue = append(f.queue[:i:i], f.queue[i+1:]...)
				break
			}
		}
		send(map[string]any{})
	case p == "manualimport" && r.Method == "GET":
		send(f.files[q.Get("downloadId")])
	case p == "manualimport":
		var l []map[string]any
		_ = json.Unmarshal(b, &l)
		send([]any{f.says[jstr(l[0], "downloadId")]})
	case p == "command":
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		s := jstr(m, "name")
		if l, ok := m["files"].([]any); ok {
			x := l[0].(map[string]any)
			s += fmt.Sprintf(" %v movie=%v episodes=%v", x["path"], x["movieId"], x["episodeIds"])
		}
		f.log = append(f.log, s)
		send(map[string]any{"id": 1})
	default:
		send([]any{})
	}
}

func TestTheWaitingLineEmptiesItself(t *testing.T) {
	c, _ := newTestCtx(t)
	f := &lineArr{files: map[string][]map[string]any{}, says: map[string]any{}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
	w := NewWorker(c, Hooks{})
	movie := map[string]any{"id": 7, "title": "Amelie", "originalTitle": "Le fabuleux destin d'Amélie Poulain", "year": 2001, "alternateTitles": []any{}}
	add := func(id int, download, title, status string, left float64, says string) {
		x := map[string]any{"id": id, "downloadId": download, "title": title, "status": status, "protocol": "torrent", "sizeleft": left, "movie": movie}
		if says != "" {
			x["statusMessages"] = []any{map[string]any{"title": title, "messages": []any{says}}}
		}
		f.queue = append(f.queue, x)
	}
	// a round, then the same line later (the problem has lasted)
	twice := func(hours float64) string {
		f.log = nil
		w.queueRound()
		if len(f.log) != 0 {
			t.Fatal("nothing at the first look", f.log)
		}
		q := c.QueueState()
		for _, k := range q.Known {
			k.Since -= hours * 3600
			k.Moved -= hours * 3600
			k.Asked = 0
		}
		c.DB.KVSet(queueKey, q)
		w.queueRound()
		out := strings.Join(f.log, " | ")
		f.queue, f.log = nil, nil
		w.queueRound()
		return out
	}

	add(1, "AA", "Amelie.2001.1080p", "warning", 5e9, "")
	if got := twice(3); got != "drop 1 block=true | MoviesSearch" {
		t.Fatal("a torrent that does not advance:", got)
	}
	add(2, "AB", "Amelie.2001.1080p", "paused", 5e9, "")
	add(3, "AC", "Amelie.2001.720p", "warning", 5e9, "")
	f.queue[1]["sizeleft"] = 4e9
	if got := twice(1); got != "" {
		t.Fatal("paused, or stopped for an hour only: left alone:", got)
	}
	add(4, "AD", "Amelie.2001.x", "completed", 0, "Not a Custom Format upgrade for existing movie file(s). New: [] (10) do not improve on Existing: [] (20)")
	if got := twice(1); got != "drop 4 block=true | MoviesSearch" {
		t.Fatal("not an upgrade:", got)
	}
	add(5, "AE", "Access.Denied.2001", "completed", 0, "[/x] is not a valid local path. You may need a Remote Path Mapping.")
	w.queueRound()
	if got := twice(1); got != "" {
		t.Fatal("only the person can solve it:", got)
	}

	byID := "Found matching movie via grab history, but release was matched to movie by ID. Manual Import required."
	file := func(d, path string) {
		f.files[d] = []map[string]any{{"id": 1, "path": path, "size": 8e9, "quality": map[string]any{}}, {"id": 2, "path": "/d/sample.mkv", "size": 6e7}}
	}
	add(6, "AF", "Le.Fabuleux.Destin.dAmelie.Poulain.2001.1080p", "completed", 0, byID)
	file("AF", "/d/Le.Fabuleux.Destin.d'Amelie.Poulain.2001.1080p.mkv")
	f.says["AF"] = map[string]any{"customFormatScore": 120, "rejections": []any{}}
	if got := twice(1); got != "ManualImport /d/Le.Fabuleux.Destin.d'Amelie.Poulain.2001.1080p.mkv movie=7 episodes=<nil>" {
		t.Fatal("the right film, a good score: imported:", got)
	}
	add(7, "AG", "Amelie.2001.1080p", "completed", 0, byID)
	file("AG", "/d/abcdef0123456789.mkv")
	f.says["AG"] = map[string]any{"customFormatScore": -50, "rejections": []any{}}
	if got := twice(1); got != "drop 7 block=true | MoviesSearch" {
		t.Fatal("a negative score:", got)
	}
	add(8, "AH", "Heat.1995.1080p", "completed", 0, byID)
	file("AH", "/d/Heat.1995.1080p.mkv")
	if got := twice(1); got != "drop 8 block=true | MoviesSearch" {
		t.Fatal("another film:", got)
	}
	add(9, "AI", "Amelie.2001.1080p", "completed", 0, byID)
	file("AI", "/d/Amelie.2001.1080p.mkv")
	f.says["AI"] = map[string]any{"customFormatScore": 50, "rejections": []any{map[string]any{"reason": "Not an upgrade for existing movie file. Existing quality: A. New Quality B."}}}
	if got := twice(1); got != "drop 9 block=true | MoviesSearch" {
		t.Fatal("the right film, but no better:", got)
	}
	add(11, "AK", "Amelie.2001.1080p", "completed", 0, byID)
	f.busy = true
	if got := twice(1); got != "" {
		t.Fatal("Radarr is moving files: left alone:", got)
	}
	f.busy = false
	add(12, "AL", "Amelie.2001.1080p", "completed", 0, "Episode has a TBA title and recently aired")
	if got := twice(1); got != "" {
		t.Fatal("it solves itself:", got)
	}
	add(13, "AM", "Amelie.2001.1080p", "warning", 5e9, "")
	w.queueRound()
	q0 := c.QueueState()
	q0.Seen["radarr"] -= 5 * 3600 // the program was off for five hours
	q0.Known["radarr|AM"].Moved -= 5 * 3600
	q0.Known["radarr|AM"].From = Now() - 5*3600
	c.DB.KVSet(queueKey, q0)
	w.queueRound()
	if len(f.log) != 0 {
		t.Fatal("the time it was off does not count", f.log)
	}
	f.queue = nil
	w.queueRound()
	q := c.QueueState()
	if q.Imported != 1 || q.Stalled != 1 || q.Refused != 4 || len(q.Searched["radarr|7"]) != 5 || !strings.Contains(c.QueueText(), "1 imported, 4 refused") {
		t.Fatalf("%+v\n%s", q, c.QueueText())
	}
	for range 5 {
		q.Searched["radarr|7"] = append(q.Searched["radarr|7"], Now())
	}
	c.DB.KVSet(queueKey, q)
	add(10, "AJ", "Amelie.2001.x", "completed", 0, "Not an upgrade for existing movie file.")
	if got := twice(1); got != "drop 10 block=true" {
		t.Fatal("ten searches in a week are enough:", got)
	}
}

// qBittorrent answers but its VPN is down, or it does not answer at all: nothing is held against the torrents.
func TestTorrentsAreNotBlamedForTheVPN(t *testing.T) {
	c, _ := newTestCtx(t)
	f := &lineArr{files: map[string][]map[string]any{}, says: map[string]any{}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	link, state := "connected", "stalledDL"
	qb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case link == "":
			w.WriteHeader(500)
		case strings.HasSuffix(r.URL.Path, "auth/login"):
			fmt.Fprint(w, "Ok.")
		case strings.HasSuffix(r.URL.Path, "torrents/info"):
			if _, asked := r.URL.Query()["category"]; asked {
				fmt.Fprint(w, "[]") // an empty category means "without a category"
				return
			}
			fmt.Fprintf(w, `[{"hash":"aabb","state":%q,"category":"radarr"}]`, state)
		case strings.HasSuffix(r.URL.Path, "transfer/info"):
			fmt.Fprintf(w, `{"connection_status":%q}`, link)
		}
	}))
	defer qb.Close()
	_ = c.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}, "qbittorrent": config.Map{"url": qb.URL, "username": "u", "password": "p"}})
	w := NewWorker(c, Hooks{})
	try := func() string {
		status := "warning"
		if link == "" {
			status = "downloadClientUnavailable" // what Radarr says then
		}
		left := 5e9
		if state == "metaDL" {
			left = 0 // its size is not known yet
		}
		f.log, f.queue = nil, []map[string]any{{"id": 1, "downloadId": "AABB", "title": "Film.2001", "status": status, "protocol": "torrent", "sizeleft": left, "movie": map[string]any{"id": 7, "title": "Film", "year": 2001}}}
		w.queueRound()
		q := c.QueueState()
		for _, k := range q.Known {
			k.Moved -= 3 * 3600
		}
		c.DB.KVSet(queueKey, q)
		w.queueRound()
		return strings.Join(f.log, " | ")
	}
	for _, x := range [][3]string{{"disconnected", "stalledDL", ""}, {"", "stalledDL", ""}, {"connected", "queuedDL", ""}, {"connected", "stoppedDL", ""}, {"firewalled", "stalledDL", "drop 1 block=true | MoviesSearch"}, {"connected", "metaDL", "drop 1 block=true | MoviesSearch"}} {
		link, state = x[0], x[1]
		if got := try(); got != x[2] {
			t.Errorf("%s, %s: %q", link, state, got)
		}
	}
}

func TestEpisodesAreImportedByHandToo(t *testing.T) {
	c, _ := newTestCtx(t)
	f := &lineArr{files: map[string][]map[string]any{}, says: map[string]any{}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"sonarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
	series := map[string]any{"id": 3, "title": "The Office (US)", "year": 2005, "alternateTitles": []any{map[string]any{"title": "The Office"}}}
	p := pull{id: 1, download: "S1", title: "The.Office.S02E05.1080p", owner: series, episodes: []map[string]any{{"id": 55.0, "seasonNumber": 2.0, "episodeNumber": 5.0}}}
	f.files["S1"] = []map[string]any{{"id": 1, "path": "/d/The.Office.S02E05.1080p.mkv", "size": 1e9}}
	f.says["S1"] = map[string]any{"customFormatScore": 0, "rejections": []any{}}
	series["id"], series["year"] = 3.0, 2005.0
	if ok, why := c.importByHand("sonarr", p); !ok || f.log[0] != "ManualImport /d/The.Office.S02E05.1080p.mkv movie=<nil> episodes=[55]" {
		t.Fatal(ok, why, f.log)
	}
	// a season: the good file goes in, the bad one does not stop it
	p2 := p
	p2.download, p2.episodes = "S2", append(p.episodes, map[string]any{"id": 56.0, "seasonNumber": 2.0, "episodeNumber": 6.0})
	f.files["S2"] = []map[string]any{{"id": 1, "path": "/d/Other.Show.S02E05.mkv", "size": 1e9}, {"id": 2, "path": "/d/The.Office.S02E06.mkv", "size": 1e9}}
	f.says["S2"], f.log = map[string]any{"customFormatScore": 0, "rejections": []any{}}, nil
	if ok, why := c.importByHand("sonarr", p2); !ok || f.log[0] != "ManualImport /d/The.Office.S02E06.mkv movie=<nil> episodes=[56]" {
		t.Fatal(ok, why, f.log)
	}
	// two episodes in one file
	f.files["S2"], f.log = []map[string]any{{"id": 1, "path": "/d/The.Office.S02E05E06.mkv", "size": 1e9}}, nil
	if ok, why := c.importByHand("sonarr", p2); !ok || f.log[0] != "ManualImport /d/The.Office.S02E05E06.mkv movie=<nil> episodes=[55 56]" {
		t.Fatal(ok, why, f.log)
	}
	f.says["S1"] = map[string]any{"customFormatScore": 0, "rejections": []any{map[string]any{"reason": "Sample"}}}
	if ok, why := c.importByHand("sonarr", p); ok || why != "it is only a sample" {
		t.Fatal(ok, why)
	}
	f.files["S1"][0]["path"] = "/d/The.Office.S02E06.1080p.mkv"
	if ok, why := c.importByHand("sonarr", p); ok || !strings.Contains(why, "not the episode") {
		t.Fatal(ok, why)
	}
}

// The card of a line has one title only: a version named by another of its titles is imported, not blocked.
func TestAnotherNameOfTheSeriesIsNotAnotherSeries(t *testing.T) {
	for _, x := range [][2]string{{"Fighting Spirit", "Hajime.no.Ippo.2000.S01E02.1080p.WEB-DL"},
		{"One Night in Idaho: The College Murders", "One.Night.in.Idaho.S01E02.1080p.WEB"}, {"Life", "BBC.Life.S01E02.1080p.BluRay"}} {
		c, f, w := lineWorld(t)
		_ = c.Cfg.Update(config.Map{"radarr": config.Map{"enabled": false}, "sonarr": config.Map{"enabled": true, "url": c.Config()["radarr"].(map[string]any)["url"], "api_key": "k"}})
		f.cards = map[string]map[string]any{"series/5": {"id": 5, "title": x[0], "alternateTitles": []any{map[string]any{"title": "Hajime no Ippo"}}}}
		f.queue = []map[string]any{{"id": 1, "downloadId": "U", "title": x[1], "status": "completed", "protocol": "usenet", "sizeleft": 0,
			"series": map[string]any{"id": 5, "title": x[0]}, "episode": map[string]any{"id": 11, "seasonNumber": 1, "episodeNumber": 2},
			"statusMessages": []any{map[string]any{"title": x[1], "messages": []any{"Found matching series via grab history, but release was matched to series by ID"}}}}}
		f.files["U"] = []map[string]any{{"path": "/d/" + x[1] + ".mkv", "size": 2e9}}
		f.says["U"] = map[string]any{"customFormatScore": 10}
		w.queueRound()
		later(c, .1)
		w.queueRound()
		got := strings.Join(f.log, " ")
		if strings.Contains(got, "drop") || !strings.Contains(got, "ManualImport /d/"+x[1]) {
			t.Error(x, got)
		}
	}
	ice := map[string]any{"title": "The Ramparts of Ice", "alternateTitles": []any{map[string]any{"title": "Koori no Jouheki"}}}
	if nameSays("sonarr", ice, "Koori.no.Jyouheki.S02E02.Stop.and.Go.1080p") != 1 || nameSays("sonarr", ice, "Koori.no.Hana.S02E02.1080p") != -1 {
		t.Error("the same Japanese title in other letters")
	}
	if got := nameSays("sonarr", map[string]any{"title": "Life"}, "Still.Life.S01E02"); got != -1 {
		t.Error("another series", got)
	}
}

// Radarr has a torrent in each qBittorrent; the VPN of the first one comes and goes. The torrents of both are judged.
func TestTheWaitingLineSeesBothTorrentClients(t *testing.T) {
	c, _ := newTestCtx(t)
	f := &lineArr{files: map[string][]map[string]any{}, says: map[string]any{}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	link := "disconnected"
	client := func(hash string, link *string) string {
		return fakeQbit(t, func(p string, r *http.Request) string {
			switch p {
			case "torrents/info":
				return fmt.Sprintf(`[{"hash":%q,"state":"stalledDL","category":"radarr"}]`, hash)
			case "transfer/info":
				return fmt.Sprintf(`{"connection_status":%q}`, *link)
			}
			return "v5"
		})
	}
	good := "connected"
	setClients(t, c, client("aa", &link), client("bb", &good))
	_ = c.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
	w := NewWorker(c, Hooks{})
	one := func(id int, hash string) {
		f.log, f.queue = nil, []map[string]any{{"id": id, "downloadId": hash, "title": "Film.2001", "status": "warning", "protocol": "torrent", "sizeleft": 5e9, "movie": map[string]any{"id": id, "title": "Film", "year": 2001}}}
		w.queueRound()
	}
	later := func(moved, cut float64) string {
		q := c.QueueState()
		for _, k := range q.Known {
			k.Moved -= moved * 3600
			k.Look -= 300
			k.Cut += cut * 3600
		}
		c.DB.KVSet(queueKey, q)
		w.queueRound()
		return strings.Join(f.log, " | ")
	}
	one(1, "BB")
	if got := later(5, 0); got != "drop 1 block=true | MoviesSearch" {
		t.Fatal("the second client works, its torrent is silent:", got)
	}
	one(2, "AA")
	if got := later(1, 0); got != "" {
		t.Fatal("no Internet:", got)
	}
	if k := c.QueueState().Known["radarr|AA"]; Now()-k.Moved < 3500-300 || k.Cut < 290 {
		t.Fatal("the clock stops, it does not start again:", *k)
	}
	link = "connected"
	if got := later(4, 0); got != "drop 2 block=true | MoviesSearch" {
		t.Fatal("back, and silent for hours in all:", got)
	}
	link = "disconnected"
	one(3, "AA")
	if got := later(0, 7); got != "drop 3 block=true | MoviesSearch" {
		t.Fatal("not one byte in seven hours without Internet:", got)
	}
}
