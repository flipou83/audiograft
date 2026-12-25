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
	"sync"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
)

func lineWorld(t *testing.T) (*Ctx, *lineArr, *Worker) {
	c, _ := newTestCtx(t)
	f := &lineArr{files: map[string][]map[string]any{}, says: map[string]any{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	_ = c.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
	return c, f, NewWorker(c, Hooks{})
}
func later(c *Ctx, h float64) {
	q := c.QueueState()
	for _, k := range q.Known {
		k.Since -= h * 3600
		k.Moved -= h * 3600
		k.Asked = 0
	}
	c.DB.KVSet(queueKey, q)
}

// unknown film: a download the person added in the category
func TestUnknownDownloadIsLeftToThePerson(t *testing.T) {
	c, f, w := lineWorld(t)
	f.queue = []map[string]any{{"id": 1, "downloadId": "U", "title": "Home.Video.2010", "status": "completed", "protocol": "torrent", "sizeleft": 0,
		"statusMessages": []any{map[string]any{"title": "Home.Video.2010", "messages": []any{"Movie title mismatch, automatic import is not possible. Manual Import required."}}}}}
	for i := 0; i < 6; i++ {
		w.queueRound()
		if i < 5 {
			later(c, 1)
		}
	}
	if len(f.log) != 0 || len(c.QueueLeft()) != 1 {
		t.Fatal(f.log, c.QueueLeft())
	}
}

// disk full: import by hand must wait
func TestAnImportThatMustWaitIsNotThrownAway(t *testing.T) {
	c, f, w := lineWorld(t)
	movie := map[string]any{"id": 7, "title": "Amelie", "year": 2001}
	f.queue = []map[string]any{{"id": 1, "downloadId": "U", "title": "Amelie.2001.1080p", "status": "completed", "protocol": "torrent", "sizeleft": 0, "movie": movie,
		"statusMessages": []any{map[string]any{"title": "x", "messages": []any{"release was matched to movie by ID. Manual Import required."}}}}}
	f.files["U"] = []map[string]any{{"id": 1, "path": "/d/Amelie.2001.1080p.mkv", "size": 8e9}}
	f.says["U"] = map[string]any{"customFormatScore": 100, "rejections": []any{map[string]any{"reason": "Not enough free space"}}}
	for i := 0; i < 6; i++ {
		w.queueRound()
		if i < 5 {
			later(c, 1)
		}
	}
	if len(f.log) != 0 || len(c.QueueLeft()) != 1 {
		t.Fatal("not enough space: it waits", f.log)
	}
	// accepted each time, but stays (import is slow)
	c, f, w = lineWorld(t)
	f.queue = []map[string]any{{"id": 1, "downloadId": "U", "title": "Amelie.2001.1080p", "status": "completed", "protocol": "torrent", "sizeleft": 0, "movie": movie,
		"statusMessages": []any{map[string]any{"title": "x", "messages": []any{"release was matched to movie by ID. Manual Import required."}}}}}
	f.files["U"] = []map[string]any{{"id": 1, "path": "/d/Amelie.2001.1080p.mkv", "size": 8e9}}
	f.says["U"] = map[string]any{"customFormatScore": 100, "rejections": []any{}}
	for i := 0; i < 6; i++ {
		w.queueRound()
		later(c, 1)
	}
	if got := strings.Join(f.log, " "); strings.Contains(got, "drop") || strings.Count(got, "ManualImport") != queueImportTry {
		t.Fatal("asked, never thrown away:", got)
	}
}

func TestAFolderThatIsAwayIsNoReasonToDelete(t *testing.T) {
	c, f, w := lineWorld(t)
	f.queue = []map[string]any{{"id": 1, "downloadId": "U", "title": "Amelie.2001.1080p", "status": "completed", "protocol": "usenet", "sizeleft": 0, "movie": map[string]any{"id": 7, "title": "Amelie", "year": 2001},
		"statusMessages": []any{map[string]any{"title": "Amelie.2001.1080p", "messages": []any{"No files found are eligible for import in /downloads/complete/radarr/Amelie.2001.1080p"}}}}}
	w.queueRound()
	later(c, .1)
	w.queueRound()
	if len(f.log) != 0 || len(c.QueueLeft()) != 1 {
		t.Fatal(f.log)
	}
}

func TestOneTitleManyWritings(t *testing.T) {
	for _, x := range [][3]string{{"radarr", "Un cœur en hiver", "Un.Coeur.En.Hiver.1992.FRENCH.1080p"}, {"radarr", "L'année dernière à Marienbad", "L.Annee.Derniere.A.Marienbad.1992.1080p"},
		{"radarr", "L'année dernière à Marienbad", "LAnnee.Derniere.A.Marienbad.1992.1080p"}, {"radarr", "Fast & Furious", "Fast.Furious.1992.1080p"}, {"radarr", "Smørrebrød", "Smorrebrod.1992.1080p"}, {"radarr", "Heat", "Heat.1080p.BluRay"}} {
		if got := nameSays(x[0], map[string]any{"title": x[1], "year": 1992.0}, x[2]); got != 1 {
			t.Error(x, got)
		}
	}
	for _, x := range [][3]string{{"sonarr", "One Piece", "[Group] One Piece - 1071 [1080p]"}, {"radarr", "Heat", "Red.Heat.1080p"}} {
		if got := nameSays(x[0], map[string]any{"title": x[1], "year": 1992.0}, x[2]); got != 0 {
			t.Error("it does not say:", x, got)
		}
	}
	if nameSays("radarr", map[string]any{"title": "Heat", "year": 1992.0}, "Red.Heat.1992.1080p") != -1 {
		t.Error("another film")
	}
}

// off for 12 h with speed measure open
func TestTimeOffIsNotSlowness(t *testing.T) {
	c, f, w := lineWorld(t)
	left := 9e9
	qb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "auth/login"):
			fmt.Fprint(w, "Ok.")
		case strings.HasSuffix(r.URL.Path, "torrents/info"):
			fmt.Fprint(w, `[{"hash":"aabb","state":"downloading","category":"radarr","availability":0.9,"num_complete":0}]`)
		case strings.HasSuffix(r.URL.Path, "torrents/files"):
			fmt.Fprint(w, `[{"name":"a.mkv","priority":1}]`)
		case strings.HasSuffix(r.URL.Path, "transfer/info"):
			fmt.Fprint(w, `{"connection_status":"connected"}`)
		default:
			fmt.Fprint(w, "0")
		}
	}))
	defer qb.Close()
	_ = c.Cfg.Update(config.Map{"qbittorrent": config.Map{"url": qb.URL, "username": "u", "password": "p"}})
	put := func() {
		f.queue = []map[string]any{{"id": 1, "downloadId": "AABB", "title": "Film.2001", "status": "downloading", "protocol": "torrent", "sizeleft": left, "movie": map[string]any{"id": 7, "title": "Film", "year": 2001, "hasFile": true}}}
	}
	put()
	w.queueRound()
	// ten minutes at 500 kB/s (5 h for the rest), then the server is switched off for 24 h
	q := c.QueueState()
	q.Seen["radarr"] -= 24 * 3600
	for _, k := range q.Known {
		k.Moved -= 24 * 3600
		k.From -= 24*3600 + 600
		k.First -= 24 * 3600
	}
	c.DB.KVSet(queueKey, q)
	left -= 500e3 * 600
	put()
	w.queueRound()
	if len(f.log) != 0 {
		t.Fatal(f.log)
	}
	left = 0
	q = c.QueueState()
	put()
	f.queue[0]["status"] = "completed"
	w.queueRound()
	if took := c.QueueState().Learned.Took; len(took) != 1 || took[0] > 1 {
		t.Fatal(took)
	}
}

// the replacement comes from Usenet
func TestTheReplacementMayComeFromUsenet(t *testing.T) {
	c, f, w := lineWorld(t)
	q := c.QueueState()
	q.Learned.Swaps = map[string]float64{"radarr|7": Now()}
	c.DB.KVSet(queueKey, q)
	f.queue = []map[string]any{{"id": 1, "downloadId": "nzo", "title": "Film.2001", "status": "completed", "protocol": "usenet", "sizeleft": 0, "movie": map[string]any{"id": 7, "title": "Film", "year": 2001}}}
	w.queueRound()
	if q = c.QueueState(); len(q.Learned.Swaps) != 0 || len(q.Learned.Swapped) != 1 || !q.Learned.Swapped[0] {
		t.Fatal(q.Learned)
	}
	q.Learned.Swaps["radarr|7"] -= 8 * 86400
	c.DB.KVSet(queueKey, q)
	w.queueRound()
	t.Log("8 days:", c.QueueState().Learned.Swapped)
}

func TestNotesFollowTheirFile(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("sonarr:1", F{"app": "sonarr", "title": "x"})
	c.DB.KVSet(atlasPrefix+"sonarr:1", AtlasRow{At: 1})
	c.DB.KVSet(rescueKey+"sonarr:1", 1)
	c.DB.Rekey("sonarr:1", "sonarr:2")
	if _, ok := c.atlasGet("sonarr:2"); !ok || !c.onRescue("sonarr:2") {
		t.Fatal("they follow the file")
	}
	c.DB.DeleteItem("sonarr:2")
	c.DB.Prune(30, 1000)
	if n := len(c.DB.KVPrefix(atlasPrefix)) + len(c.DB.KVPrefix(rescueKey)); n != 0 {
		t.Fatal(n)
	}
}

func TestAnIndexerThatIsDownSaysNothing(t *testing.T) {
	c, _, _ := setup(t, nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/indexer":
			fmt.Fprint(w, `[{"id":1,"name":"Spottarr","enable":true,"protocol":"usenet","fields":[{"name":"baseUrl","value":"http://192.168.1.19:8383"}]},
				{"id":3,"name":"bitmagnet","enable":true,"protocol":"torrent","fields":[{"name":"baseUrl","value":"http://bitmagnet:3333/torznab"}]}]`)
		case "/api/v1/search":
			if r.URL.Query().Get("indexerIds") == "1" {
				w.WriteHeader(500)
				return
			}
			fmt.Fprint(w, `[]`)
		default:
			fmt.Fprint(w, `[]`)
		}
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"prowlarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
	c.DB.UpdateItem("radarr:1", F{"current": `{"duration":5400,"video":{"codec":"h264"}}`})
	w := NewWorker(c, Hooks{})
	w.atlasRound(0)
	if r, ok := c.atlasGet("radarr:1"); ok {
		t.Fatal("nothing may be written down", r)
	}
}

func TestTheRescueAsksTheTorrentSites(t *testing.T) {
	c, _ := newTestCtx(t)
	var mu sync.Mutex
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/indexer":
			fmt.Fprint(w, `[{"id":1,"name":"Geek","enable":true,"protocol":"usenet","fields":[{"name":"baseUrl","value":"https://api.geek.info"}]},{"id":2,"name":"Tor","enable":true,"protocol":"torrent","fields":[{"name":"baseUrl","value":"https://tor.info"}]}]`)
		case "/api/v1/search":
			id := r.URL.Query().Get("indexerIds")
			mu.Lock()
			asked = append(asked, id+":"+r.URL.Query().Get("query"))
			mu.Unlock()
			if id == "1" {
				fmt.Fprint(w, `[{"guid":"a","title":"Show.S01E01.CAM","size":900,"protocol":"usenet","indexer":"Geek","indexerId":1,"downloadUrl":"http://x/1"}]`)
			} else {
				fmt.Fprint(w, `[{"guid":"t","title":"Show.S01E01.1080p.Atmos","size":900,"protocol":"torrent","indexer":"Tor","indexerId":2,"downloadUrl":"http://x/2"}]`)
			}
		case "/api/v3/parse":
			_ = json.NewEncoder(w).Encode(map[string]any{"customFormatScore": 1, "series": map[string]any{"id": 3}, "episodes": []any{map[string]any{"id": 9}}})
		default:
			fmt.Fprint(w, `[]`)
		}
	}))
	defer srv.Close()
	qb, _ := fakeTorrents(t)
	_ = c.Cfg.Update(config.Map{"sonarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}, "prowlarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"},
		"sabnzbd": config.Map{"enabled": true, "url": "http://127.0.0.1:1", "api_key": "k"}, "qbittorrent": config.Map{"url": qb}, "search": config.Map{"protocol_priority": "usenet"}})
	c.DB.UpsertItem("sonarr:5", F{"app": "sonarr", "arr_id": 5, "search_id": 9, "series_id": 3, "season": 1, "episode": 1, "title": "Show S01E01"})
	it := *c.DB.GetItem("sonarr:5")
	show := func(l []Rel) (s string) {
		for _, r := range l {
			s += r.Protocol + ":" + r.Title + " "
		}
		return
	}
	if got := show(c.ProwlarrReleases(it.Key, it)); !strings.HasPrefix(got, "usenet:") {
		t.Fatal(got)
	}
	c.DB.KVSet(rescueKey+it.Key, Now())
	if got := show(c.ProwlarrReleases(it.Key, it)); !strings.HasPrefix(got, "torrent:") {
		t.Fatal(got, asked)
	}
}

func TestOwnTorrentsAreNotBlamedForTheVPN(t *testing.T) {
	c, _ := newTestCtx(t)
	qb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "torrents/info"):
			fmt.Fprint(w, `[{"hash":"h","state":"stalledDL","progress":0.5,"downloaded":500}]`)
		case strings.HasSuffix(r.URL.Path, "torrents/files"):
			fmt.Fprint(w, `[{"index":0,"name":"a.mkv","size":1000,"progress":0.5}]`)
		case strings.HasSuffix(r.URL.Path, "transfer/info"):
			fmt.Fprint(w, `{"connection_status":"disconnected"}`)
		default:
			fmt.Fprint(w, "Ok.")
		}
	}))
	defer qb.Close()
	looks := 0
	c.Sleep = func(time.Duration) {
		time.Sleep(20 * time.Millisecond)
		if looks++; looks > 100 {
			panic("still waiting")
		}
	}
	defer func() {
		if r := recover(); r != "still waiting" {
			t.Fatal("two seconds without its VPN, and it was given up:", r)
		}
	}()
	_ = c.Cfg.Update(config.Map{"qbittorrent": config.Map{"url": qb.URL}, "download": config.Map{"torrent_stall_hours": 0.0002}})
	_, err := c.WaitDone(Handle{Client: "qbit", ID: "h", File: &DlFile{0, "a.mkv", 1000}}, Item{Key: "k"}, func(float64, string) {}, time.Hour, time.Hour)
	t.Fatalf("%T %v", err, err)
}

func TestDownloadsOfOthersAreNoOrphans(t *testing.T) {
	c, _ := newTestCtx(t)
	root := t.TempDir()
	put := func(p string) string {
		p = filepath.Join(root, p)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, make([]byte, 2000), 0o644)
		at := time.Now().Add(-10 * 24 * time.Hour)
		_ = os.Chtimes(p, at, at)
		_ = os.Chtimes(filepath.Dir(p), at, at)
		return p
	}
	job, mine := put("complete/Job.2020/a.mkv"), put("complete/My.Own.Download/a.mkv")
	music := put("complete/music/Album/a.flac")
	at := time.Now().Add(-10 * 24 * time.Hour)
	_ = os.Chtimes(root+"/complete/music", at, at)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch p := r.URL.Path; {
		case p == "/api/v3/downloadclient":
			fmt.Fprint(w, `[{"enable":true,"implementation":"Sabnzbd","fields":[{"name":"movieCategory","value":"movies"}]}]`)
		case p == "/api/v3/queue":
			fmt.Fprint(w, `{"records":[]}`)
		case p == "/api/v3/rootfolder":
			fmt.Fprint(w, `[]`)
		case q.Get("mode") == "get_cats":
			fmt.Fprint(w, `{"categories":["*","movies","music"]}`)
		case q.Get("mode") == "queue":
			fmt.Fprint(w, `{"queue":{"slots":[]}}`)
		case q.Get("mode") == "history":
			fmt.Fprintf(w, `{"history":{"slots":[{"nzo_id":"1","name":"Job.2020","category":"movies","storage":%q,"completed":%d},{"nzo_id":"2","name":"My.Own.Download","category":"*","storage":%q,"completed":%d}]}}`, filepath.Dir(job), time.Now().Unix()-3600, filepath.Dir(mine), time.Now().Unix()-864000)
		default:
			fmt.Fprint(w, `{}`)
		}
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}, "sabnzbd": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}, "orphans": config.Map{"on": true}})
	w := NewWorker(c, Hooks{})
	w.orphanRound()
	if !exists(mine) || !exists(music) {
		t.Fatal(c.OrphanText(), "mine still there:", exists(mine), "music still there:", exists(music))
	}
	// the drive's folder is the parent: nothing is looked at
	c.disk.st = DiskState{Path: root + "/complete"}
	o := c.OrphanState()
	l, err := c.findOrphans(&o)
	if err != nil || len(o.Dirs) != 1 || len(l) != 0 {
		t.Fatal("with only the folder above known:", l, err, o.Dirs)
	}
}
