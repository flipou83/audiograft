//go:build cgo

package backup

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/arr"
	"github.com/flipou83/audiograft/internal/store"
)

func TestBackupCopiesAndPrunes(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	st.Sync("radarr", []arr.Item{{Key: "radarr:1", App: "radarr", ArrID: 1, Title: "Film", Path: "/m/film.mkv"}})
	bdir := filepath.Join(dir, "backups")
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var last string
	for i := 0; i < 5; i++ {
		p, err := Make(st, bdir, 3, t0.Add(time.Duration(i)*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		last = p
	}
	ents, _ := os.ReadDir(bdir)
	if len(ents) != 3 {
		t.Fatalf("kept %d copies, want 3", len(ents))
	}
	cp, err := store.Open(last) // the copy is a real database with the same content
	if err != nil {
		t.Fatal(err)
	}
	defer cp.Close()
	if _, ok := cp.Get("radarr:1"); !ok {
		t.Fatal("the entry is missing from the copy")
	}
	if _, err := os.Stat(filepath.Join(bdir, "audiograft-20260101-000000.db")); err == nil {
		t.Fatal("the oldest copy should have been removed")
	}
}
