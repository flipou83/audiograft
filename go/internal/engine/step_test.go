//go:build cgo

package engine

import (
	"path/filepath"
	"testing"
)

// Looking at a download many times a minute must not rewrite the file's row each time.
func TestSetStepWritesOnlyChanges(t *testing.T) {
	db, err := OpenDB(filepath.Join(t.TempDir(), "e.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.UpsertItem("radarr:1", F{"app": "radarr", "title": "Film", "path": "/x.mkv", "status": "running"})
	at := func() float64 { return db.GetItem("radarr:1").Updated }
	mark := func() { _ = db.x("UPDATE items SET updated=? WHERE key=?", Now()-30, "radarr:1") }
	db.SetStep("radarr:1", "Downloading", 10)
	mark()
	before := at()
	db.SetStep("radarr:1", "Downloading", 10)
	if at() != before {
		t.Fatal("nothing changed: the row should not be written again")
	}
	db.SetStep("radarr:1", "Downloading", 11)
	if at() == before {
		t.Fatal("the progress moved: the row should be written")
	}
	_ = db.x("UPDATE items SET updated=? WHERE key=?", Now()-120, "radarr:1")
	old := at()
	db.SetStep("radarr:1", "Downloading", 11)
	if at() == old {
		t.Fatal("after a minute the row should be touched as a sign of life")
	}
}
