//go:build cgo

package engine

import (
	"cmp"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/usenet"
)

// What the real programs answer (SABnzbd 4.5.5 and 5.2.0, qBittorrent 4.6.3, 5.1.2 and 5.3.1), seen by running them.

// realSab is a SABnzbd whose queue and history the test chooses.
func realSab(t *testing.T, answer func(q map[string]string) (int, any)) *Ctx {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		q := map[string]string{}
		for k := range r.Form {
			q[k] = r.Form.Get(k)
		}
		code, a := answer(q)
		w.WriteHeader(code)
		if s, ok := a.(string); ok {
			_, _ = w.Write([]byte(s))
			return
		}
		_ = json.NewEncoder(w).Encode(a)
	}))
	t.Cleanup(srv.Close)
	c, _ := newTestCtx(t)
	c.Sleep = func(time.Duration) { time.Sleep(time.Millisecond) }
	_ = c.Cfg.Update(config.Map{"sabnzbd": config.Map{"enabled": true, "url": srv.URL, "api_key": "k", "category": "audiograft"}})
	return c
}

func sabQueue(speed string, slots ...map[string]any) (int, any) {
	return 200, map[string]any{"queue": map[string]any{"status": "Downloading", "paused": false, "kbpersec": speed, "slots": slots}}
}

func sabHistory(slots ...map[string]any) (int, any) {
	return 200, map[string]any{"history": map[string]any{"slots": slots}}
}

// SABnzbd says "Downloading" for every job of its queue. A film that waits behind another one is not a stalled download.
func TestWaitingBehindAnotherJobIsNotAStall(t *testing.T) {
	film := filepath.Join(t.TempDir(), "Film", "Film.mkv")
	_ = os.MkdirAll(filepath.Dir(film), 0o755)
	_ = os.WriteFile(film, []byte("x"), 0o644)
	looks := 0
	c := realSab(t, func(q map[string]string) (int, any) {
		if q["mode"] == "queue" {
			if looks++; looks > 100 {
				return sabQueue("0.00")
			}
			return sabQueue("90000.00",
				map[string]any{"nzo_id": "other", "status": "Downloading", "percentage": "13", "mb": "60000.00", "mbleft": "50000.00"},
				map[string]any{"nzo_id": "ours", "status": "Downloading", "percentage": "0", "mb": "9000.00", "mbleft": "9000.00"})
		}
		return sabHistory(map[string]any{"nzo_id": "ours", "status": "Completed", "storage": filepath.Dir(film)})
	})
	first := ""
	p, err := c.WaitDone(Handle{Client: "sab", ID: "ours"}, Item{}, func(_ float64, s string) {
		if first == "" {
			first = s
		}
	}, 30*time.Millisecond, time.Hour)
	if err != nil || p != film {
		t.Fatalf("%q %v", p, err)
	}
	if first != StepQueued {
		t.Fatalf("the page said %q", first)
	}
}

// ...but when nothing arrives any more, for anybody, the wait still ends.
func TestAJobBehindASilentOneStillEnds(t *testing.T) {
	c := realSab(t, func(q map[string]string) (int, any) {
		return sabQueue("0.00",
			map[string]any{"nzo_id": "other", "status": "Downloading", "percentage": "13", "mb": "60000.00", "mbleft": "50000.00"},
			map[string]any{"nzo_id": "ours", "status": "Downloading", "percentage": "0", "mb": "9000.00", "mbleft": "9000.00"})
	})
	if _, err := c.WaitDone(Handle{Client: "sab", ID: "ours"}, Item{}, func(float64, string) {}, 30*time.Millisecond, time.Hour); err == nil {
		t.Fatal("no end")
	}
}

// A key that is no longer the right one: SABnzbd answers 403. No version is to blame, and the service is not back
// because it gives its version (it gives it to anybody).
func TestRefusedSabKeyIsAwayNotABadVersion(t *testing.T) {
	c := realSab(t, func(q map[string]string) (int, any) {
		if q["mode"] == "version" {
			return 200, map[string]any{"version": "5.2.0"}
		}
		return 403, "API Key Incorrect"
	})
	rel := Rel{Protocol: "usenet", DownloadURL: "http://indexer/1.nzb", GUID: "g"}
	if _, err := c.StartDownload(rel, Item{Key: "radarr-1"}, "Film", "t", "g"); !AsAway(err) {
		t.Fatalf("by its address: %v", err)
	}
	if _, err := c.sab().AddNZB([]byte("<nzb/>"), "audiograft", "Film"); !AsAway(awayOr("SABnzbd", err)) {
		t.Fatalf("by its file: %v", err)
	}
	if c.ping("SABnzbd") {
		t.Fatal("it is said to be back")
	}
}

// A post that needs a password: SABnzbd pauses it halfway and labels it. It would be paused again each time it is started.
func TestAPostWithAPasswordIsGivenUpAtOnce(t *testing.T) {
	resumed := 0
	c := realSab(t, func(q map[string]string) (int, any) {
		if q["name"] == "resume" {
			resumed++
		}
		return sabQueue("0.00", map[string]any{"nzo_id": "ours", "status": "Paused", "percentage": "26", "mb": "60000.00", "mbleft": "44000.00", "labels": []string{"CRYPTÉ"}})
	})
	end := make(chan error, 1)
	go func() {
		_, err := c.WaitDone(Handle{Client: "sab", ID: "ours"}, Item{}, func(float64, string) {}, 20*time.Millisecond, 40*time.Millisecond)
		end <- err
	}()
	select {
	case err := <-end:
		if err == nil || AsAway(err) || resumed > 0 {
			t.Fatalf("%v, started again %d times", err, resumed)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("still waiting")
	}
}

// A post of one single file that is no video: SABnzbd gives the path of that file. The folders are not to blame.
func TestASingleFileThatIsNoVideoSaysSo(t *testing.T) {
	f := filepath.Join(t.TempDir(), "Film", "readme.pdf")
	_ = os.MkdirAll(filepath.Dir(f), 0o755)
	_ = os.WriteFile(f, []byte("x"), 0o644)
	c := realSab(t, func(q map[string]string) (int, any) {
		if q["mode"] == "queue" {
			return sabQueue("0.00")
		}
		return sabHistory(map[string]any{"nzo_id": "ours", "status": "Completed", "storage": f})
	})
	_, err := c.WaitDone(Handle{Client: "sab", ID: "ours"}, Item{}, func(float64, string) {}, time.Minute, time.Hour)
	if err == nil || err.Error() != "no video file in the download (files seen: 1; types: .pdf)" {
		t.Fatal(err)
	}
}

// The drive of SABnzbd is full: unpacking and moving fail, sometimes without a word. No version is to blame.
func TestAFullDriveIsNotHeldAgainstTheVersion(t *testing.T) {
	for _, x := range []struct {
		msg, free string
		full      bool
	}{
		{"Unpacking failed, write error or disk is full? Write error in the file /done/Film.mkv [R]etry, [A]bort ", "40.00", true},
		{"", "0.00", true},
		{"", "900.00", false},
		{"Repair failed, not enough repair blocks (122 short)", "900.00", false},
	} {
		c := realSab(t, func(q map[string]string) (int, any) {
			if q["mode"] == "queue" {
				return 200, map[string]any{"queue": map[string]any{"status": "Idle", "paused": false, "kbpersec": "0.00", "mbleft": "2000000.00",
					"diskspace1": "900.00", "diskspace2": x.free, "slots": []any{}}}
			}
			return sabHistory(map[string]any{"nzo_id": "ours", "status": "Failed", "fail_message": x.msg})
		})
		_, err := c.WaitDone(Handle{Client: "sab", ID: "ours"}, Item{}, func(float64, string) {}, time.Minute, time.Hour)
		if err == nil || AsNoSpace(err) != x.full {
			t.Errorf("%q with %s GB free: %v", x.msg, x.free, err)
		}
	}
}

// The history of SABnzbd was emptied (by hand, or by itself after each download): since 4.3 its lines go to the archive.
func TestADownloadInTheArchiveOfSabIsFound(t *testing.T) {
	film := filepath.Join(t.TempDir(), "Film", "Film.mkv")
	_ = os.MkdirAll(filepath.Dir(film), 0o755)
	_ = os.WriteFile(film, []byte("x"), 0o644)
	c := realSab(t, func(q map[string]string) (int, any) {
		switch {
		case q["mode"] == "queue":
			return sabQueue("0.00")
		case q["archive"] == "1" && q["nzo_ids"] == "ours":
			return sabHistory(map[string]any{"nzo_id": "ours", "status": "Completed", "storage": film, "archive": true})
		}
		return sabHistory()
	})
	p, err := c.WaitDone(Handle{Client: "sab", ID: "ours"}, Item{}, func(float64, string) {}, time.Minute, time.Hour)
	if err != nil || p != film {
		t.Fatalf("%q %v", p, err)
	}
	if st, _ := c.sab().Status("unknown"); st.State != "gone" {
		t.Fatalf("%+v", st)
	}
}

// realQbit is a qBittorrent with one torrent of ours; the test plays with it.
type realQbit struct {
	mu    sync.Mutex
	down  bool
	files string // the answer about its files
	free  string // bytes free
	none  bool   // it lists nothing
	added int    // the answer when a torrent is added (0: it is there already)
	info  map[string]any
	asked []string
	seen  func(path string) // called at each question
}

func (q *realQbit) start(t *testing.T) *Ctx {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q.mu.Lock()
		defer q.mu.Unlock()
		p := strings.TrimPrefix(r.URL.Path, "/api/v2/")
		q.asked = append(q.asked, p)
		if q.seen != nil {
			q.seen(p)
		}
		if q.down {
			w.WriteHeader(502)
			return
		}
		switch p {
		case "app/version":
			_, _ = w.Write([]byte("v5.3.1"))
		case "torrents/info":
			l := []any{q.info}
			if q.none {
				l = l[:0]
			}
			_ = json.NewEncoder(w).Encode(l)
		case "torrents/files":
			_, _ = w.Write([]byte(q.files))
		case "torrents/add": // it is there already
			w.WriteHeader(cmp.Or(q.added, 409))
		case "sync/maindata":
			_, _ = w.Write([]byte(`{"server_state":{"free_space_on_disk":` + cmp.Or(q.free, "900000000000") + `}}`))
		}
	}))
	t.Cleanup(srv.Close)
	c, _ := newTestCtx(t)
	c.Sleep = func(time.Duration) { time.Sleep(time.Millisecond) }
	_ = c.Cfg.Update(config.Map{"qbittorrent": config.Map{"url": srv.URL, "category": "audiograft"}, "search": config.Map{"protocol_priority": "torrent_only"}})
	return c
}

func (q *realQbit) set(f func()) { q.mu.Lock(); f(); q.mu.Unlock() }

const oneFilm = `[{"index":0,"name":"Film.mkv","size":1000,"priority":1,"progress":1}]`

// Audiograft and qBittorrent start together, Audiograft first; or the torrent is a magnet that has not received its list
// of files yet. The torrent is waited for: asking for it again would be refused, and the version set aside for good.
func TestATorrentUnderWayIsPickedUpBeforeQbitAnswers(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "Film.mkv"), []byte("x"), 0o644)
	for _, down := range []bool{true, false} {
		q := &realQbit{down: down, files: "[]", info: map[string]any{"hash": "aa", "name": "Film", "state": "metaDL", "save_path": dir, "progress": 0}}
		c := q.start(t)
		it := Item{Key: "radarr-1", App: "radarr"}
		c.note(Handle{Client: torrentMain, ID: "aa"}, &it, "Film", Rel{}, "g")
		h := c.Reattach(it, "g")
		if h == nil {
			t.Errorf("down %v: the torrent is forgotten", down)
			continue
		}
		q.set(func() {
			more := len(q.asked) + 10
			q.seen = func(string) {
				if len(q.asked) > more {
					q.down, q.files, q.info["state"] = false, oneFilm, "stalledUP"
				}
			}
		})
		if p, err := c.WaitDone(*h, it, func(float64, string) {}, time.Minute, time.Hour); err != nil || p != filepath.Join(dir, "Film.mkv") {
			t.Errorf("down %v: %q %v", down, p, err)
		}
	}
}

// A magnet link without peers yet is given the time written in the settings (15 minutes), not three minutes.
func TestAMagnetWithoutItsListIsWaitedFor(t *testing.T) {
	q := &realQbit{files: "[]", info: map[string]any{"hash": "aa", "name": "Film", "state": "metaDL", "save_path": "/", "progress": 0}}
	c := q.start(t)
	magnetWait = 5 * time.Millisecond
	defer func() { magnetWait = 3 * time.Minute }()
	q.set(func() { q.added = 202 })
	h, err := c.StartDownload(Rel{Protocol: "torrent", MagnetURL: "magnet:?xt=urn:btih:aa"}, Item{Key: "radarr-1"}, "Film", "t", "g")
	if err != nil || h.ID != "aa" || h.File != nil {
		t.Fatalf("%+v %v", h, err)
	}
}

// qBittorrent may keep what is not finished in another folder: save_path is then where the file will be, content_path
// where it is.
func TestAnUnfinishedTorrentIsFoundWhereItIs(t *testing.T) {
	tmp := t.TempDir()
	for name, x := range map[string][2]string{"single file": {"Film.mkv", "Film.mkv.!qB"}, "folder": {"Film", "Film/a.mkv"}} {
		f := filepath.Join(tmp, x[1])
		_ = os.MkdirAll(filepath.Dir(f), 0o755)
		_ = os.WriteFile(f, []byte("x"), 0o644)
		q := &realQbit{info: map[string]any{"hash": "aa", "save_path": "/nowhere", "content_path": filepath.Join(tmp, x[0])}}
		c := q.start(t)
		if p := c.qbitPath(c.torrentFor(torrentMain), "aa", strings.TrimSuffix(x[1], ".!qB"), true); p != f {
			t.Errorf("%s: %q, not %q", name, p, f)
		}
		if p := c.qbitPath(c.torrentFor(torrentMain), "aa", "Film.mkv", false); p != "/nowhere/Film.mkv" {
			t.Errorf("%s: a finished film is taken where it is about to leave: %q", name, p)
		}
	}
}

// A torrent stops on an error when its drive or its network share is away for a moment, or full: neither is the fault of
// the version.
func TestATorrentStoppedOnAnErrorIsStartedAgain(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "Film.mkv"), []byte("x"), 0o644)
	it := Item{Key: "radarr-1", App: "radarr"}
	h := Handle{Client: torrentMain, ID: "aa", File: &DlFile{0, "Film.mkv", 1000}}
	for _, x := range []struct {
		name  string
		free  string
		heals bool
	}{{"the share comes back", "900000000000", true}, {"it never works", "900000000000", false}, {"full", "1000000", false}} {
		q := &realQbit{free: x.free, files: strings.Replace(oneFilm, `"progress":1`, `"progress":0.5`, 1), info: map[string]any{"hash": "aa", "state": "missingFiles", "save_path": dir}}
		started := 0
		q.seen = func(p string) {
			if p == "torrents/start" {
				if started++; x.heals {
					q.files, q.info["state"] = oneFilm, "stalledUP"
				}
			}
		}
		_, err := q.start(t).WaitDone(h, it, func(float64, string) {}, time.Minute, time.Hour)
		if (err == nil) != x.heals || AsNoSpace(err) != (x.name == "full") || (x.name == "it never works") != (started == 3) {
			t.Errorf("%s: %v, started %d times", x.name, err, started)
		}
	}
}

// Prowlarr answers 429 while an indexer asks to wait or has reached its limit per day (NewznabController.GetDownload), and
// 500 when the site behind it does not answer. The version is good: it is asked for again later.
func TestATorrentLinkThatSaysWaitIsAskedAgainLater(t *testing.T) {
	code := 429
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) }))
	defer site.Close()
	c := (&realQbit{}).start(t)
	for code = range map[int]bool{429: true, 500: true, 503: true, 404: false, 410: false} {
		_, err := c.StartDownload(Rel{Protocol: "torrent", DownloadURL: site.URL + "/1.torrent"}, Item{Key: "radarr-1"}, "Film", "t", "g")
		if err == nil || AsFetchWait(err) != (code == 429 || code >= 500) {
			t.Errorf("%d: %v", code, err)
		}
	}
}

// Prowlarr is stopped: the link is handed to qBittorrent, which accepts it, cannot reach it either, and never lists it.
func TestATorrentLinkNobodyReachesIsAskedAgainLater(t *testing.T) {
	q := &realQbit{none: true, added: 200}
	c := q.start(t)
	listedWait = time.Millisecond
	defer func() { listedWait = 2 * time.Minute }()
	_, err := c.StartDownload(Rel{Protocol: "torrent", DownloadURL: "http://127.0.0.1:1/1.torrent"}, Item{Key: "radarr-1"}, "Film", "t", "g")
	if !AsFetchWait(err) {
		t.Fatal(err)
	}
}

// The password of a post may only be given by the site: SABnzbd reads it in the headers when it fetches the NZB itself.
func TestThePasswordGivenByTheSiteIsNotLost(t *testing.T) {
	for name, head := range map[string][2]string{"header": {"X-DNZB-Password", "s&cret"}, "file name": {"Content-Disposition", `attachment; filename="Film {{s&cret}}.nzb"`}} {
		site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set(head[0], head[1])
			_, _ = w.Write([]byte(`<?xml version="1.0"?><nzb xmlns="http://www.newzbin.com/DTD/2003/nzb"><file subject="a"><segments><segment number="1" bytes="1">a@b</segment></segments></file></nzb>`))
		}))
		b, err := fetchNZB(site.URL + "/1")
		site.Close()
		if err != nil {
			t.Fatal(err)
		}
		if z, err := usenet.ParseNZB(b); err != nil || !z.Password() || z.Meta[0].Value != "s&cret" {
			t.Errorf("%s: %v %s", name, err, b)
		}
	}
}

// Prowlarr forgets a release half an hour after the search (SearchController: 404, "not in cache"). Its link still works.
func TestAReleaseProwlarrForgotIsTakenByItsLink(t *testing.T) {
	asked := ""
	c := realSab(t, func(q map[string]string) (int, any) {
		if q["mode"] == "addurl" {
			asked = q["name"]
			return 200, map[string]any{"status": true, "nzo_ids": []string{"n1"}}
		}
		return 404, `{"message":"Couldn't find requested release in cache, try searching again"}` // (Prowlarr is at the same address here)
	})
	_ = c.Cfg.Update(config.Map{"search": config.Map{"grab_via": "auto"}, "prowlarr": config.Map{"enabled": true, "url": config.Str(c.Config(), "sabnzbd.url"), "api_key": "k"}})
	id := 3
	h, err := c.StartDownload(Rel{GUID: "x", IndexerID: &id, Prowlarr: true, Protocol: "usenet", DownloadURL: "http://prowlarr/3/download?x"}, Item{Key: "radarr-1"}, "Film", "t", "g")
	if err != nil || h.ID != "n1" || asked != "http://prowlarr/3/download?x" {
		t.Fatalf("%+v %v %q", h, err, asked)
	}
}

// The same for what Radarr/Sonarr download: while the drive is full, nothing is blocked for having failed.
func TestAFullDriveBlocksNothingInTheWaitingLine(t *testing.T) {
	q := &realQbit{free: "1000000", info: map[string]any{"hash": "aa"}}
	c := q.start(t)
	st, k := c.QueueState(), &queued{Moved: Now(), Seen: true}
	tr := torrentSeen{clients.Torrent{Hash: "aa", State: "error", SavePath: t.TempDir()}, "", false, true}
	for range 8 {
		if why := c.badTorrent(&st, "radarr", pull{download: "AA", torrent: true, left: 5e9}, k, tr, true, false); why != "" {
			t.Fatal(why)
		}
	}
	if got := (pull{status: "failed", says: "Unpacking failed, write error or disk is full?"}).problem(); got != "yours" {
		t.Fatal(got)
	}
}

// "Free Samples" (2012) is a film.
func TestAFilmCalledSampleIsNotASample(t *testing.T) {
	files := []clients.File{{Name: "Free.Samples.2012.1080p/Free.Samples.2012.1080p.mkv", Size: 9e9}, {Name: "Free.Samples.2012.1080p/Sample/s.mkv", Size: 5e7}}
	if f, err := PickFile(files, Item{App: "radarr", Title: "Free Samples"}); err != nil || f.Size != 9e9 {
		t.Fatal(f, err)
	}
	if _, err := PickFile(files[1:], Item{App: "radarr", Title: "Heat"}); err == nil {
		t.Fatal("a sample was taken for the film")
	}
}

// While SABnzbd repairs and unpacks, its history gives the job "completed": now. The folder it is writing in must stay,
// however long that takes.
func TestTheCleanupLeavesWhatSabIsUnpacking(t *testing.T) {
	cat := filepath.Join(t.TempDir(), "downloads", "audiograft")
	dir := filepath.Join(cat, "_UNPACK_Film")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "Film.mkv"), []byte("x"), 0o644)
	old := time.Now().Add(-2 * time.Hour)
	_ = os.Chtimes(dir, old, old)
	c := realSab(t, func(q map[string]string) (int, any) {
		if q["mode"] == "queue" {
			return sabQueue("0.00")
		}
		return sabHistory(map[string]any{"nzo_id": "ours", "name": "Film", "category": "audiograft", "status": "Extracting", "completed": time.Now().Unix(), "storage": ""})
	})
	_ = c.Cfg.Update(config.Map{"after": config.Map{"cleanup_dirs": []any{cat}}})
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film", "status": "running"})
	c.DB.DlAdd("sab", "ours", "radarr-1", "Film", 50, "g")
	c.Sweep(false, true, false)
	if !exists(filepath.Join(dir, "Film.mkv")) {
		t.Fatal("the film being unpacked was deleted")
	}
}
