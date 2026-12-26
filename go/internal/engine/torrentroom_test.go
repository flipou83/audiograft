//go:build cgo

package engine

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
	for k, kbps := range map[string]int{"radarr-1": 21000, "radarr-2": 9000} {
		c.DB.UpsertItem(k, F{"app": "radarr", "title": "F", "status": "done", "checked": Now(), "current": fmt.Sprintf(`{"duration":9000,"video":{"kbps":%d,"res":"1080p"}}`, kbps)})
		c.DB.SaveRelease(k, Rel{GUID: "g" + k, Title: "F.2009.1080p.BluRay.REMUX.AVC-X", Size: int64(43 * GB)})
	}
	for i := 0; i < 2; i++ {
		c.lookAgainAtHeavy(c.Config())
		a, b := c.DB.GetItem("radarr-1").Checked, c.DB.GetItem("radarr-2").Checked
		if (a == 0) != (i == 0) || b == 0 {
			t.Fatalf("round %d: %v %v", i, a, b)
		}
		c.DB.UpdateItem("radarr-1", F{"checked": Now()})
	}
}
