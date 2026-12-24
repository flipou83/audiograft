//go:build cgo

package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
)

func names(dir string) string {
	var l []string
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		l = append(l, e.Name())
	}
	return strings.Join(l, " | ")
}

func TestASwapStoppedInTheMiddle(t *testing.T) {
	for _, x := range []struct{ name, files, want string }{
		{"between the two renames", "Film.mkv.audiograft-old New.mkv.audiograft-tmp Film-trailer.mkv Other.mkv", "Film-trailer.mkv | Film.mkv | Other.mkv"},
		{"the new film is in place", "Film.mkv.audiograft-old New.mkv Film.fr.srt", "New.fr.srt | New.mkv"},
		{"nothing had moved", "Film.mkv New.mkv.audiograft-tmp", "Film.mkv"},
	} {
		c, dir := newTestCtx(t)
		lib := filepath.Join(dir, "lib")
		for _, f := range strings.Fields(x.files) {
			write(t, filepath.Join(lib, f), "x")
		}
		c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film", "path": filepath.Join(lib, "Film.mkv"), "status": "wanted"})
		c.DB.KVSet(swapKey+"radarr-1", swapNote{Target: filepath.Join(lib, "Film.mkv"), Final: filepath.Join(lib, "New.mkv"),
			Backup: filepath.Join(lib, "Film.mkv.audiograft-old"), Tmp: filepath.Join(lib, "New.mkv.audiograft-tmp")})
		c.RecoverInterruptedSwaps()
		if got := names(lib); got != x.want {
			t.Errorf("%s: %s, wanted %s", x.name, got, x.want)
		}
		if len(c.DB.KVPrefix(swapKey)) != 0 {
			t.Errorf("%s: the note must go", x.name)
		}
		if it := c.DB.GetItem("radarr-1"); x.name == "the new film is in place" && filepath.Base(it.Path) != "New.mkv" {
			t.Errorf("path %s", it.Path)
		}
	}
}

func TestReplaceTakesTheSubtitlesAlong(t *testing.T) {
	c, dir := newTestCtx(t)
	lib := filepath.Join(dir, "lib")
	for _, f := range []string{"Film (2000).mkv", "Film (2000).fr.srt", "Film (2000).en.forced.ass", "Film (2000).nfo", "Film (2000)-poster.jpg", "Film (2000) 2.srt", "folder.jpg", "new.tmp"} {
		write(t, filepath.Join(lib, f), "x")
	}
	target, final := filepath.Join(lib, "Film (2000).mkv"), filepath.Join(lib, "Film.2000.AudioGraft.mkv")
	if _, err := c.replace("k", target, filepath.Join(lib, "new.tmp"), c.Config(), final, false); err != nil {
		t.Fatal(err)
	}
	if got, want := names(lib), "Film (2000) 2.srt | Film.2000.AudioGraft-poster.jpg | Film.2000.AudioGraft.en.forced.ass | Film.2000.AudioGraft.fr.srt | Film.2000.AudioGraft.mkv | Film.2000.AudioGraft.nfo | folder.jpg"; got != want {
		t.Fatalf("%s", got)
	}
}

func TestLongNamesHaveAShortWorkingFile(t *testing.T) {
	long := "/lib/" + strings.Repeat("é", 122) + ".mkv"
	a := beside(long, ".audiograft-tmp")
	if len(filepath.Base(a)) > 255 || a != beside(long, ".audiograft-tmp") || a == beside("/lib/"+strings.Repeat("é", 121)+"e.mkv", ".audiograft-tmp") {
		t.Fatal(a)
	}
	if beside("/lib/a.mkv", ".audiograft-old") != "/lib/a.mkv.audiograft-old" {
		t.Fatal("short names do not change")
	}
}

func TestTheOnlyCopyIsNotCleaned(t *testing.T) {
	c, dir := newTestCtx(t)
	lib := filepath.Join(dir, "lib", "Film")
	bak := filepath.Join(lib, "Film.mkv.audiograft-bak")
	write(t, bak, "x")
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film", "path": filepath.Join(lib, "Film.mkv"), "status": "failed"})
	c.DB.AddBackup(bak)
	_ = c.DB.x("UPDATE backups SET ts=?", Now()-30*86400)
	c.Housekeeping()
	if !exists(bak) {
		t.Fatal("the film is not there: its backup was the only copy")
	}
	write(t, filepath.Join(lib, "Film.mkv"), "x")
	c.Housekeeping()
	if exists(bak) {
		t.Fatal("an old backup beside its film goes")
	}
}

func TestALibraryThatIsAwayIsNotForgotten(t *testing.T) {
	c, dir := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"radarr": config.Map{"url": "http://127.0.0.1:9"}})
	if s := c.HealMissing(Item{Key: "k", App: "radarr", Path: filepath.Join(dir, "disk", "Film", "a.mkv")}); s != "missing" {
		t.Fatal(s)
	}
	_ = time.Now()
}
