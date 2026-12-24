//go:build cgo

package engine

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
)

// SABnzbd gives the file itself (not its folder) for a single-file job: the folder around a file that is still needed
// must not be swept as a leftover. It was, and the same release was then downloaded a second time.
func TestSweepKeepsTheFolderOfANeededFile(t *testing.T) {
	c, dir := newTestCtx(t)
	cat := filepath.Join(dir, "a", "b", "audiograft")
	_ = c.Cfg.Update(config.Map{"sabnzbd": config.Map{"category": "audiograft"}})
	file := filepath.Join(cat, "Film.2019.REMUX", "Film.2019.REMUX.mkv")
	other := filepath.Join(cat, "other", "o.mkv")
	write(t, file, "x")
	write(t, other, "o")
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "Film", "path": "/x.mkv", "status": "running"})
	c.DB.DlAdd("sab", "id1", "radarr:1", "Film", 1, "g")
	c.DB.DlRoot("sab", "id1", file)
	c.DB.DlAdd("sab", "id2", "radarr:2", "other", 1, "g2") // only there to make the category folder known
	c.DB.DlRoot("sab", "id2", filepath.Join(cat, "other"))
	c.DB.DlRelease("sab", "id2")
	c.holdDownload("radarr:1", Handle{Client: "sab", ID: "id1"})
	old := time.Now().Add(-2 * time.Hour)
	_ = os.Chtimes(filepath.Dir(file), old, old)
	got := c.Sweep(false, false, false)
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("the needed file was removed: %v", got)
	}
}

// The same release fetched again lands at the same place: the older, released line must not delete the new file.
func TestSweepKeepsAPlaceUsedAgain(t *testing.T) {
	c, dir := newTestCtx(t)
	folder := filepath.Join(dir, "a", "b", "audiograft", "Film")
	write(t, filepath.Join(folder, "f.mkv"), "x")
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "Film", "path": "/x.mkv", "status": "running"})
	c.DB.DlAdd("sab", "old", "radarr:1", "Film", 1, "g")
	c.DB.DlRoot("sab", "old", folder)
	c.DB.DlRelease("sab", "old")
	c.DB.DlAdd("sab", "new", "radarr:1", "Film", 1, "g")
	c.DB.DlRoot("sab", "new", filepath.Join(folder, "f.mkv"))
	c.holdDownload("radarr:1", Handle{Client: "sab", ID: "new"})
	got := c.Sweep(false, false, false)
	if _, err := os.Stat(filepath.Join(folder, "f.mkv")); err != nil {
		t.Fatalf("the new file was removed: %v", got)
	}
}

// A folder SABnzbd still lists is left alone even when nothing is written down about it, and when SABnzbd does not
// answer, no unknown folder is removed at all.
func TestSweepAsksSABnzbdBeforeRemovingFolders(t *testing.T) {
	c, dir := newTestCtx(t)
	cat := filepath.Join(dir, "a", "b", "audiograft")
	listed := filepath.Join(cat, "listed", "l.mkv")
	unknown := filepath.Join(cat, "unknown", "u.mkv")
	write(t, listed, "l")
	write(t, unknown, "u")
	down := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case down:
			w.WriteHeader(500)
		case r.URL.Query().Get("mode") == "history":
			fmt.Fprintf(w, `{"history":{"slots":[{"nzo_id":"j","category":"audiograft","name":"listed","completed":%d,"storage":%q}]}}`, time.Now().Unix(), listed)
		default:
			_, _ = w.Write([]byte(`{"queue":{"slots":[]}}`))
		}
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"sabnzbd": config.Map{"enabled": true, "url": srv.URL, "api_key": "k", "category": "audiograft"}, "after": config.Map{"cleanup_dirs": []any{cat}}})
	old := time.Now().Add(-2 * time.Hour)
	_ = os.Chtimes(filepath.Dir(listed), old, old)
	_ = os.Chtimes(filepath.Dir(unknown), old, old)
	down = true
	c.Sweep(false, false, false)
	if _, err := os.Stat(unknown); err != nil {
		t.Fatal("with SABnzbd silent nothing unknown is removed")
	}
	down = false
	c.Sweep(false, false, false)
	if _, err := os.Stat(listed); err != nil {
		t.Fatal("a folder SABnzbd lists must stay")
	}
	if _, err := os.Stat(unknown); err == nil {
		t.Fatal("a real leftover goes")
	}
}
