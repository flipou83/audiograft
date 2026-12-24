//go:build cgo

package engine

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
)

// fakeTorrents is a tiny qBittorrent: it lists the torrents it was given and remembers what was deleted.
func fakeTorrents(t *testing.T, hashes ...string) (url string, deleted func() []string) {
	t.Helper()
	var mu sync.Mutex
	var gone []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/app/version":
			w.Write([]byte("v5.0"))
		case "/api/v2/torrents/info":
			var l []string
			for _, h := range hashes {
				l = append(l, `{"hash":"`+h+`","name":"`+h+`","category":"audiograft","completion_on":1000,"progress":1}`)
			}
			w.Write([]byte("[" + strings.Join(l, ",") + "]"))
		case "/api/v2/torrents/delete":
			r.ParseForm()
			mu.Lock()
			gone = append(gone, r.Form.Get("hashes")+" files="+r.Form.Get("deleteFiles"))
			mu.Unlock()
		default:
			w.Write([]byte("Ok."))
		}
	}))
	t.Cleanup(s.Close)
	return s.URL, func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), gone...) }
}

func setClients(t *testing.T, c *Ctx, main, backup string) {
	t.Helper()
	if err := c.Cfg.Update(config.Map{"qbittorrent": config.Map{"url": main}, "qbittorrent2": config.Map{"url": backup}}); err != nil {
		t.Fatal(err)
	}
}

func TestTorrentBackupTakesOverAndDeletesFiles(t *testing.T) {
	c, _ := newTestCtx(t)
	main, _ := fakeTorrents(t)
	backup, deleted := fakeTorrents(t)

	setClients(t, c, main, backup)
	if got, err := c.pickTorrentClient(); err != nil || got != torrentMain {
		t.Fatalf("the main client comes first: %q %v", got, err)
	}
	setClients(t, c, "http://127.0.0.1:1", backup)
	if got, err := c.pickTorrentClient(); err != nil || got != torrentBackup {
		t.Fatalf("the backup takes over when the main one is silent: %q %v", got, err)
	}
	if left := c.DeleteDownloads([]Handle{{Client: torrentBackup, ID: "abc"}}, "test"); len(left) != 0 {
		t.Fatal("delete failed")
	}
	if d := deleted(); len(d) != 1 || d[0] != "abc files=true" {
		t.Fatalf("the torrent and its files must go: %v", d)
	}
	setClients(t, c, "http://127.0.0.1:1", "http://127.0.0.1:2")
	if _, err := c.pickTorrentClient(); !errors.Is(err, errNoTorrentClient) {
		t.Fatalf("no client: %v", err)
	}
	// the same address twice is one client, not two
	setClients(t, c, main, main+"/api/v2")
	if l := TorrentClients(c.Config()); len(l) != 1 {
		t.Fatalf("one client expected, got %v", l)
	}
}

func TestTorrentLineHasItsOwnPlaces(t *testing.T) {
	c, _ := newTestCtx(t)
	a := c.takeTorrentSlot(false, func() { t.Fatal("first place is free") })
	b := c.takeTorrentSlot(false, func() { t.Fatal("second place is free") })
	waited := 0
	third := c.takeTorrentSlot(false, func() {
		waited++
		a()
		a() // giving a place back twice must not free two places
	})
	if waited != 1 || c.torrents.used != 2 {
		t.Fatalf("waited %d, used %d", waited, c.torrents.used)
	}
	b()
	third()
	if c.torrents.used != 0 {
		t.Fatalf("all places must be free, used %d", c.torrents.used)
	}

	w := NewWorker(c, Hooks{})
	base := w.downloadLimit()
	for i, k := range []string{"a", "b", "c", "d", "e", "f"} {
		w.running[tag{"process", k}] = true
		done := w.Downloading(k, true)
		if want := base + min(i+1, 4); w.downloadLimit() != want { // bounded to twice the torrent places
			t.Fatalf("limit %d, want %d", w.downloadLimit(), want)
		}
		defer done()
	}
	// a file that also downloads from Usenet keeps its Usenet place
	for _, k := range []string{"a", "b", "c", "d", "e", "f"} {
		defer w.Downloading(k, false)()
	}
	if w.downloadLimit() != base {
		t.Fatalf("limit %d, want %d", w.downloadLimit(), base)
	}
}

func TestCleanupKeepsATorrentNotedUnderTheOtherClient(t *testing.T) {
	c, _ := newTestCtx(t)
	backup, deleted := fakeTorrents(t, "NEEDED", "LEFTOVER")
	setClients(t, c, "", backup)
	// noted when this qBittorrent was still the main one, and still needed by a waiting plan
	c.DB.DlAdd(torrentMain, "NEEDED", "radarr:1", "needed", 1, "g1")
	c.DB.DlAdd(torrentMain, "LEFTOVER", "radarr:2", "leftover", 1, "g2")
	c.DB.DlRelease(torrentMain, "LEFTOVER")
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "A", "path": "/a.mkv", "status": "awaiting_approval",
		"plan": `{"downloads":[{"guid":"g1","handle":{"client":"qbit","id":"NEEDED"}}]}`})
	c.Sweep(false, true, false)
	time.Sleep(10 * time.Millisecond)
	for _, d := range deleted() {
		if strings.HasPrefix(d, "NEEDED") {
			t.Fatal("a needed torrent was deleted")
		}
	}
	if d := deleted(); len(d) != 1 || d[0] != "LEFTOVER files=true" {
		t.Fatalf("the leftover and its files must go: %v", d)
	}
}
