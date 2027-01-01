package clients

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestRealTorrentPrograms drives the real programs when AG_REAL is the folder where they run: each one downloads the same
// film from a seeder on this machine. Skipped everywhere else.
func TestRealTorrentPrograms(t *testing.T) {
	root := os.Getenv("AG_REAL")
	if root == "" {
		t.Skip("no real programs here")
	}
	pack, _ := os.ReadFile(filepath.Join(root, "Film.torrent"))
	one, _ := os.ReadFile(filepath.Join(root, "Sing.torrent"))
	want, _ := os.ReadFile(filepath.Join(root, "src", "Film One (2020) 1080p", "Film One.mkv"))
	all := map[string]TorrentClient{
		"transmission": NewTorrent("transmission", "127.0.0.1:19192/transmission/web/", "me", "pw"),
		"deluge":       NewTorrent("deluge", "http://127.0.0.1:18112/", "", "deluge"),
		"rtorrent":     NewTorrent("rtorrent", "scgi://127.0.0.1:15000", "", ""),
	}
	for name, c := range all {
		t.Run(name, func(t *testing.T) {
			if r, ok := c.(*RTorrent); ok {
				r.Erase = os.RemoveAll
			}
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			v, err := c.Version()
			must(err)
			dir, err := c.DefaultSavePath()
			must(err)
			free := c.FreeGB()
			_, err = c.Settings()
			must(err)
			_, err = c.Troubles()
			must(err)
			_, err = c.Speed()
			must(err)
			t.Log(v, dir, free != nil, "connected", c.Connected(), "slowed", c.Slowed())
			save := filepath.Join(root, "dl", name)
			_ = os.MkdirAll(save, 0o777)
			_ = os.Chmod(save, 0o777)
			must(c.AddFile(pack, "audiograft", "tag-"+name, save))
			h, err := c.WaitHash("tag-"+name, 20*time.Second)
			must(err)
			if h != TorrentHash(pack) {
				t.Fatal("number", h, TorrentHash(pack))
			}
			if c.AddFile(pack, "audiograft", "again-"+name, save) == nil {
				t.Error("the same torrent twice: an error is expected")
			}
			files, err := c.WaitFiles(h, 20*time.Second)
			must(err)
			keep := -1
			for _, f := range files {
				if strings.HasSuffix(f.Name, "Film One.mkv") {
					keep = f.Index
					if f.Name != "Film One (2020) 1080p/Film One.mkv" || f.Size != int64(len(want)) {
						t.Fatalf("%+v", f)
					}
				}
			}
			must(c.OnlyFile(h, files, keep))
			if got, err := c.FindByName(func(n string) bool { return strings.HasPrefix(n, "Film One") }, float64(time.Now().Unix()-60), 5*time.Second); err != nil || got != h {
				t.Fatal("by name:", got, err)
			}
			seen := map[string]bool{}
			var x *Torrent
			for end := time.Now().Add(60 * time.Second); ; time.Sleep(200 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatalf("never complete: %+v", x)
				}
				x, err = c.One(h)
				must(err)
				if x == nil {
					continue
				}
				seen[x.State] = true
				fs, err := c.Files(h)
				must(err)
				if len(fs) == 3 && fs[keep].Progress >= 1 {
					for _, f := range fs {
						if (f.Index == keep) != (f.Priority > 0) {
							t.Errorf("wanted: %+v", f)
						}
					}
					break
				}
			}
			t.Logf("%v %+v", seen, *x)
			if x.Category != "audiograft" || x.SavePath != save || x.ContentPath != filepath.Join(save, "Film One (2020) 1080p") || x.AddedOn < float64(time.Now().Unix()-120) || x.Size <= 0 {
				t.Errorf("%+v", *x)
			}
			time.Sleep(time.Second)
			got, _ := os.ReadFile(filepath.Join(save, "Film One (2020) 1080p", "Film One.mkv"))
			if string(got) != string(want) {
				t.Errorf("the film is not the one sent: %d bytes", len(got))
			}
			l, err := c.Torrents("audiograft")
			must(err)
			if len(l) != 1 {
				t.Error("of its category:", len(l))
			}
			if l, err = c.Torrents("radarr"); err != nil || len(l) != 0 {
				t.Error("of another:", l, err)
			}
			cats, err := c.Categories()
			if must(err); !strings.Contains(strings.Join(cats, " "), "audiograft") {
				t.Error(cats)
			}
			must(c.Pause([]string{h, "", "all"}))
			state := func(ok ...string) {
				t.Helper()
				for range 100 {
					if x, _ := c.One(h); x != nil {
						for _, s := range ok {
							if strings.HasPrefix(x.State, s) {
								return
							}
						}
					}
					time.Sleep(100 * time.Millisecond)
				}
				x, _ := c.One(h)
				t.Errorf("state %+v, not %v", x, ok)
			}
			state("stopped", "paused")
			must(c.Recheck(h))
			time.Sleep(time.Second)
			must(c.Resume(h))
			state("uploading", "stalledUP", "stalledDL", "downloading", "queuedUP", "forcedUP")
			// a magnet link, one single file
			must(c.Add("magnet:?xt=urn:btih:"+TorrentHash(one)+"&dn=x&tr=http%3A%2F%2F10.9.0.1%3A6969%2Fannounce&x.pe=10.9.0.1:51000", "audiograft", "mag-"+name, save))
			m, err := c.WaitHash("mag-"+name, 20*time.Second)
			must(err)
			if m != TorrentHash(one) {
				t.Error("magnet", m)
			}
			if fs, err := c.WaitFiles(m, 45*time.Second); err != nil || len(fs) != 1 || fs[0].Name != "Single & Film.mkv" {
				t.Errorf("files of the magnet: %v %v", fs, err)
			}
			_ = os.WriteFile(filepath.Join(save, "not ours.txt"), []byte("x"), 0o666)
			must(c.Delete(h, true))
			must(c.Delete(m, true))
			for range 100 {
				a, _ := c.One(h)
				if left, _ := os.ReadDir(save); a == nil && len(left) == 1 {
					break
				}
				time.Sleep(100 * time.Millisecond)
			}
			left, _ := os.ReadDir(save)
			if x, err := c.One(h); x != nil || err != nil || len(left) != 1 {
				t.Errorf("after the deletion: %+v %v, files left %v", x, err, left)
			}
			must(c.Delete(h, true)) // twice does no harm
			must(c.Delete("", true))
		})
	}
}
