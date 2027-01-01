//go:build cgo

package engine

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
)

// The real programs (see clients/real_test.go), through the engine: AG_REAL says where they are.
func TestRealLoaders(t *testing.T) {
	if os.Getenv("AG_REAL") == "" {
		t.Skip("only by hand")
	}
	c, _ := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"clients": config.Map{
		"t_a": config.Map{"kind": "transmission", "url": "http://127.0.0.1:19192", "username": "me", "password": "pw", "category": "audiograft"},
		"t_b": config.Map{"kind": "deluge", "url": "http://127.0.0.1:18112", "password": "deluge", "category": "audiograft"},
		"t_c": config.Map{"kind": "rtorrent", "url": "scgi://127.0.0.1:15000", "category": "audiograft"},
		"u_a": config.Map{"kind": "nzbget", "url": "http://127.0.0.1:16789", "username": "nz", "password": "p w", "category": "audiograft"}}})
	for _, torrents := range []bool{true, false} {
		for _, l := range loaders(c.Config(), torrents) {
			m, err := c.LoaderLive(l)
			t.Log(l.Name, m, err)
			if err != nil {
				t.Error(err)
			}
		}
	}
	id, err := c.pickUsenet()
	h, err2 := c.pickTorrentClient()
	t.Log(id, err, h, err2)
	c.watchClients()
	t.Log("\n" + c.loaderLines())
	for _, r := range c.Audit() {
		t.Log(r)
	}
	c.Sweep(false, false, true)
	// one film through each of them, from the link to the file, then deleted
	root := os.Getenv("AG_REAL")
	srv := httptest.NewServer(http.FileServer(http.Dir(root)))
	defer srv.Close()
	for _, id := range []string{"t_a", "t_b", "t_c", "u_a"} {
		dir := filepath.Join(root, "dl", "eng-"+id)
		_ = os.MkdirAll(dir, 0o777)
		rest := config.Map{}
		for _, x := range []string{"t_a", "t_b", "t_c"} {
			rest[x] = config.Map{"rest": x != id, "save_path": dir}
		}
		_ = c.Cfg.Update(config.Map{"clients": rest})
		raw := Rel{GUID: "g" + id, Title: "Film One (2020) 1080p", Protocol: "torrent", Size: 1 << 20, DownloadURL: srv.URL + "/Film.torrent"}
		if id == "u_a" {
			raw.Protocol, raw.DownloadURL = "usenet", srv.URL+"/good.nzb"
		}
		item := Item{Key: "radarr-1", App: "radarr", Title: "Film One"}
		h, err := c.StartDownload(raw, item, raw.Title, "tag", raw.GUID)
		if err != nil || h.Client != id {
			t.Error(id, h, err)
			continue
		}
		if back := c.Reattach(item, raw.GUID); back == nil || back.ID != h.ID {
			t.Error(id, "after a restart:", back)
		}
		f, err := c.WaitDone(h, item, func(float64, string) {}, time.Minute, 2*time.Minute)
		st, e := os.Stat(f)
		t.Log(id, f, err, e)
		if err != nil || e != nil || st.Size() == 0 {
			t.Error(id)
		}
		if left := c.DeleteDownloads([]Handle{h}, "test"); len(left) != 0 {
			t.Error(id, left)
		}
		time.Sleep(time.Second)
		if _, e := os.Stat(f); e == nil {
			t.Error(id, "the file stayed")
		}
		t.Logf("%+v", c.loaderNote(id))
	}
}
