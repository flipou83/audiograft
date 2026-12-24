//go:build cgo

package engine

import (
	"path/filepath"
	"testing"
)

func TestLibraryAwayCountsFoldersNotFiles(t *testing.T) {
	c, dir := newTestCtx(t)
	add := func(key, path string) {
		c.DB.UpsertItem(key, F{"app": "sonarr", "title": key, "path": path, "status": "wanted"})
	}
	gone := filepath.Join(dir, "lib", "Gone", "e1.mkv")
	add("a", gone)
	for _, k := range []string{"b", "c", "d", "e", "f"} { // the same deleted folder: one folder, not a lost library
		add(k, filepath.Join(dir, "lib", "Gone", k+".mkv"))
	}
	if c.libraryAway(c.Config(), *c.DB.GetItem("a")) {
		t.Fatal("one deleted folder is not a library that is away")
	}
	for _, k := range []string{"g", "h", "i"} {
		add(k, filepath.Join(dir, "lib", k, "e1.mkv"))
	}
	if !c.libraryAway(c.Config(), *c.DB.GetItem("a")) {
		t.Fatal("nothing can be reached in any folder: the library is away")
	}
	write(t, filepath.Join(dir, "lib", "i", "e1.mkv"), "x")
	if c.libraryAway(c.Config(), *c.DB.GetItem("a")) {
		t.Fatal("one file is there: the library is there")
	}
}

func TestGroupRetriesLeaveAloneWhatYouSetAside(t *testing.T) {
	c, _ := newTestCtx(t)
	cur := `{"audio":[{"lang":"eng","cls":"ac3","channels":6}]}`
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film", "status": "skipped", "note": leftAlone, "current": cur, "orig_lang": "eng"})
	c.RetryForLanguages()
	c.RetryForUnwantedLanguages()
	if it := c.DB.GetItem("radarr-1"); it.Status != "skipped" || it.Note != leftAlone {
		t.Fatalf("put back in line: %s %q", it.Status, it.Note)
	}
}
