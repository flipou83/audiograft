package engine

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
)

// A folder of Audiograft's own download directory that the database does not know and nothing needs is removed;
// a recent one, and a folder in another directory, stay.
func TestSweepRemovesUnknownLeftovers(t *testing.T) {
	c, dir := newTestCtx(t)
	cat := filepath.Join(dir, "a", "b", "audiograft")
	_ = c.Cfg.Update(config.Map{"sabnzbd": config.Map{"category": "audiograft"}})
	write(t, filepath.Join(cat, "known", "x.mkv"), "x")
	write(t, filepath.Join(cat, "old-leftover", "y.mkv"), "y")
	write(t, filepath.Join(cat, "fresh", "z.mkv"), "z")
	other := filepath.Join(dir, "a", "b", "radarr-stuff", "keep")
	write(t, filepath.Join(other, "k.mkv"), "k")
	c.DB.DlAdd("sab", "id1", "radarr:1", "known", 1, "g")
	c.DB.DlRoot("sab", "id1", filepath.Join(cat, "known"))
	old := time.Now().Add(-2 * time.Hour)
	for _, p := range []string{filepath.Join(cat, "known"), filepath.Join(cat, "old-leftover")} {
		_ = os.Chtimes(p, old, old)
	}
	c.DB.DlRelease("sab", "id1")
	got := c.Sweep(false, false, false)
	if _, err := os.Stat(filepath.Join(cat, "old-leftover")); err == nil {
		t.Fatalf("leftover still there, sweep said %v", got)
	}
	if _, err := os.Stat(filepath.Join(cat, "fresh")); err != nil {
		t.Fatal("a recent folder must stay")
	}
	if _, err := os.Stat(filepath.Join(other, "k.mkv")); err != nil {
		t.Fatal("a folder outside Audiograft's own directory must stay")
	}
}
