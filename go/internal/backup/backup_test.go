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
		p, err := Make(st, bdir, 3, t0.Add(time.Duration(i)*24*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		last = p
	}
	for i := 0; i < 9; i++ { // a bad day: nine restarts, each with its copy, must not push out the days before
		p, err := Make(st, bdir, 3, t0.Add(4*24*time.Hour+time.Duration(i+1)*time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		last = p
	}
	days := map[string]bool{}
	ents, _ := os.ReadDir(bdir)
	for _, e := range ents {
		days[e.Name()[:19]] = true
	}
	if len(days) < 3 || len(ents) > 6 {
		t.Fatalf("%d copies of %d days", len(ents), len(days))
	}
	if Newest(bdir).IsZero() {
		t.Fatal("the newest copy has a date")
	}
	cp, err := store.Open(last) // the copy is a real database with the same content
	if err != nil {
		t.Fatal(err)
	}
	defer cp.Close()
	if _, ok := cp.Get("radarr:1"); !ok {
		t.Fatal("the entry is missing from the copy")
	}
}
