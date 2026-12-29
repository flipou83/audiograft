//go:build cgo

package engine

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
)

// The drive fills up: what downloads is paused (not what is shared, nor what its owner paused), then starts again.
func TestTorrentsArePausedWhenTheDriveIsNearlyFull(t *testing.T) {
	c, dir := newTestCtx(t)
	dl := filepath.Join(dir, "downloads", "audiograft")
	_ = os.MkdirAll(dl, 0o755)
	free := 300.0
	c.disk.stat = func(string) (float64, float64, bool) { return free, 1800, true }
	states := map[string]string{"a1": "downloading", "b2": "stalledDL", "c3": "uploading", "d4": "stoppedDL"}
	qb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		set := func(s string) {
			for _, h := range strings.Split(r.Form.Get("hashes"), "|") {
				states[h] = s
			}
		}
		switch p := r.URL.Path; {
		case strings.HasSuffix(p, "auth/login"):
			fmt.Fprint(w, "Ok.")
		case strings.HasSuffix(p, "torrents/stop"):
			set("stoppedDL")
		case strings.HasSuffix(p, "torrents/start"):
			set("downloading")
		case strings.HasSuffix(p, "torrents/info"):
			var l []string
			for h, s := range states {
				done := 0.4
				if s == "uploading" {
					done = 1
				}
				l = append(l, fmt.Sprintf(`{"hash":%q,"state":%q,"progress":%v}`, h, s, done))
			}
			fmt.Fprint(w, "["+strings.Join(l, ",")+"]")
		case strings.HasSuffix(p, "sync/maindata"):
			fmt.Fprintf(w, `{"server_state":{"free_space_on_disk":%.0f}}`, free*GB)
		}
	}))
	defer qb.Close()
	_ = c.Cfg.Update(config.Map{"after": config.Map{"cleanup_dirs": []any{dl}}, "qbittorrent": config.Map{"url": qb.URL, "username": "u", "password": "p"}})
	look := func(gb float64, want string) {
		t.Helper()
		free = gb
		c.checkDisk()
		c.torrentsForRoom()
		if got := states["a1"] + " " + states["b2"] + " " + states["c3"] + " " + states["d4"]; got != want {
			t.Fatalf("%.0f GB free: %s", gb, got)
		}
	}
	look(150, "downloading stalledDL uploading stoppedDL") // under 200: nothing new starts, what is there goes on
	look(90, "stoppedDL stoppedDL uploading stoppedDL")
	look(110, "stoppedDL stoppedDL uploading stoppedDL")
	states["a1"] = "downloading" // started again by hand: it is left alone
	look(90, "downloading stoppedDL uploading stoppedDL")
	look(130, "downloading downloading uploading stoppedDL")
	if c.DB.KVGet(kvTorrentsPaused, &map[string][]string{}) {
		t.Fatal("nothing is left to start again")
	}
}

// The films whose picture is over the limit are looked at again, once.
func TestHeavyFilesAreLookedAtAgainOnce(t *testing.T) {
	c, _ := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"preferences": config.Map{"video": config.Map{"remux_cap": config.Map{"enabled": true, "percent": 50.0}}}})
	for k, kbps := range map[string]int{"radarr-1": 21000, "radarr-2": 13000} {
		c.DB.UpsertItem(k, F{"app": "radarr", "title": "F", "status": "done", "checked": Now(), "current": fmt.Sprintf(`{"duration":9000,"video":{"kbps":%d,"res":"1080p"}}`, kbps)})
		c.DB.SaveRelease(k, Rel{GUID: "g" + k, Title: "F.2009.1080p.BluRay.REMUX.AVC-X", Size: int64(43 * GB)})
	}
	for i := 0; i < 2; i++ {
		c.lookAgainAtShares(c.Config())
		a, b := c.DB.GetItem("radarr-1").Checked, c.DB.GetItem("radarr-2").Checked
		if (a == 0) != (i == 0) || b == 0 {
			t.Fatalf("round %d: %v %v", i, a, b)
		}
		c.DB.UpdateItem("radarr-1", F{"checked": Now()})
	}
}

// Those outside the shares of the Remux go back in line, before the others, once; an AV1 needs less.
func TestFilesOutsideTheSharesAreLookedAtAgainFirst(t *testing.T) {
	c, _ := newTestCtx(t)
	w := NewWorker(c, Hooks{})
	add := func(k, codec, res string, kbps int) {
		c.DB.UpsertItem(k, F{"app": "radarr", "title": k, "status": "done", "checked": Now(), "current": fmt.Sprintf(`{"duration":9000,"video":{"kbps":%d,"res":%q,"codec":%q}}`, kbps, res, codec)})
		c.DB.SaveRelease(k, Rel{GUID: "g" + k, Title: "F.2009." + res + ".BluRay.REMUX.HEVC-X", Size: int64(60 * GB)}) // about 52 Mbps
	}
	add("radarr-1", "hevc", "2160p", 4000)  // 8 %
	add("radarr-2", "hevc", "2160p", 18000) // 35 %
	add("radarr-3", "av1", "2160p", 12000)  // 23 %
	add("radarr-4", "av1", "2160p", 4000)
	add("radarr-6", "hevc", "2160p", 40000) // 77 %
	add("radarr-7", "hevc", "1080p", 24000) // 46 %: too much for HEVC in 1080p
	add("radarr-8", "hevc", "2160p", 29000) // 56 %: fine in 4K
	c.DB.UpsertItem("radarr-5", F{"app": "radarr", "title": "never looked at", "status": "wanted", "checked": 0})
	if s := c.LighterText(); !strings.HasPrefix(s, "OUTSIDE THE SHARES OF THE REMUX: 2 under, 2 over; 0 still") {
		t.Fatal(s)
	}
	c.lookAgainAtShares(c.Config())
	var got []string
	for _, it := range w.order(c.DB.DueItems(Now()-86400), true) {
		got = append(got, it.Key)
	}
	slices.Sort(got[:4])
	if fmt.Sprint(got) != "[radarr-1 radarr-4 radarr-6 radarr-7 radarr-5]" {
		t.Fatal(got)
	}
	c.DB.UpdateItem("radarr-1", F{"checked": Now()})
	c.lookAgainAtShares(c.Config())
	if c.DB.GetItem("radarr-1").Checked == 0 {
		t.Fatal("only once")
	}
	c.measureShares()
	v := c.Shares()
	if v.Films["2160p"] != 6 || v.Films["1080p"] != 1 || v.Kbps["2160p"] < 45000 || v.Kbps["2160p"] > 58000 || v.Minutes != 150 || v.Files["2160p"]["hevc"][8] != 1 || len(v.Files["1080p"]["hevc"]) != 101 {
		t.Fatalf("%+v", v)
	}
	_ = c.Cfg.Update(config.Map{"preferences": config.Map{"video": config.Map{"remux_cap": config.Map{"shares": config.Map{"2160p": config.Map{"hevc": config.Map{"min": 40.0}}}}}}})
	if c.lookAgainAtShares(c.Config()); c.DB.GetItem("radarr-1").Checked != 0 || c.DB.GetItem("radarr-2").Checked != 0 || c.DB.GetItem("radarr-3").Checked == 0 {
		t.Fatal("the least was raised")
	}
}
