//go:build cgo

package engine

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
)

// After a restart, a version already downloaded to be measured is used as it is: SABnzbd is not asked for it again.
func TestMeasuringAfterARestartDoesNotDownloadAgain(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	c, dir := newTestCtx(t)
	file := filepath.Join(dir, "a", "b", "audiograft", "Film", "Film.mkv")
	write(t, file, "")
	if out, err := exec.Command("ffmpeg", "-y", "-v", "error", "-f", "lavfi", "-i", "color=s=64x36:d=1", "-f", "lavfi", "-i", "sine=d=1",
		"-c:v", "mpeg4", "-c:a", "ac3", file).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	added := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case q.Get("mode") == "addurl":
			added++
			_, _ = w.Write([]byte(`{"status":true,"nzo_ids":["new"]}`))
		case q.Get("mode") == "history":
			fmt.Fprintf(w, `{"history":{"slots":[{"nzo_id":"first","status":"Completed","category":"audiograft","storage":%q}]}}`, file)
		default:
			_, _ = w.Write([]byte(`{"queue":{"slots":[]}}`))
		}
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"sabnzbd": config.Map{"enabled": true, "url": srv.URL, "api_key": "k", "category": "audiograft"},
		"download": config.Map{"keep_versions": true}})
	item := Item{Key: "radarr:1", App: "radarr", Title: "Film"}
	c.DB.DlAdd("sab", "first", "radarr:1", "Film", 1, "guid-1") // written down before the restart
	row := Release{Guid: "guid-1", Title: "Film", Protocol: "usenet", Raw: `{"downloadUrl":"http://x/nzb"}`, Size: 1000}
	view, err := c.ScanReleaseFull("radarr:1", item, row)
	if err != nil {
		t.Fatal(err)
	}
	if added != 0 {
		t.Fatalf("asked SABnzbd for it again (%d times)", added)
	}
	if view.Cache == nil || view.Cache.Path != file {
		t.Fatalf("the finished file must be the one kept: %+v", view.Cache)
	}
}
