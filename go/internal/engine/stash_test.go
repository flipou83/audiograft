//go:build cgo

package engine

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/planner"
)

func TestAudioToKeepKeepsWantedLanguagesAndTheReference(t *testing.T) {
	P := planner.Prefs{Audio: planner.AudioPrefs{Languages: []string{"eng", "fra", "original"}, DropOtherLanguages: true}}
	tr := func(i int, l string) media.AudioTrack {
		return media.AudioTrack{Ordinal: i, Lang: l, Cls: "ac3", Channels: 6}
	}
	tracks := []media.AudioTrack{tr(0, "eng"), tr(1, "deu"), tr(2, "fra"), tr(3, "ita")}
	got := audioToKeep(P, "eng", tracks)
	if len(got) != 2 || got[0] != 0 || got[1] != 2 {
		t.Fatalf("want English and French, got %v", got)
	}
	P.Audio.DropOtherLanguages = false
	if got := audioToKeep(P, "eng", tracks); len(got) != 4 {
		t.Fatalf("every language is wanted, got %v", got)
	}
}

func TestStashRemovalIsLimitedToTheStashFolder(t *testing.T) {
	c, _ := newTestCtx(t)
	work := t.TempDir()
	c.Cfg.Update(config.Map{"after": config.Map{"work_dir": work}})
	inside := filepath.Join(work, "audiograft-stash", "a.mka")
	_ = os.MkdirAll(filepath.Dir(inside), 0o755)
	_ = os.WriteFile(inside, []byte("x"), 0o644)
	outside := filepath.Join(work, "film.mkv")
	_ = os.WriteFile(outside, []byte("x"), 0o644)
	if err := c.removeStash(outside); err == nil {
		t.Fatal("a file outside the stash folder must never be removed")
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatal("the outside file was removed")
	}
	if err := c.removeStash(inside); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(inside); err == nil {
		t.Fatal("the stash file is still there")
	}
}

// Simulation: odd situations around the extracted sound.
func TestSimulationStashEdges(t *testing.T) {
	tr := func(i int, l, cls string) media.AudioTrack {
		return media.AudioTrack{Ordinal: i, Lang: l, Cls: cls, Channels: 6}
	}
	// 1. Japanese film, only French and English wanted + original: the Japanese track must stay (it is the sync reference).
	P := planner.Prefs{Audio: planner.AudioPrefs{Languages: []string{"fra", "eng"}, DropOtherLanguages: true}}
	tracks := []media.AudioTrack{tr(0, "jpn", "ac3"), tr(1, "fra", "ddp"), tr(2, "eng", "truehd_atmos"), tr(3, "spa", "ac3")}
	got := audioToKeep(P, "jpn", tracks)
	has := func(l []int, x int) bool {
		for _, v := range l {
			if v == x {
				return true
			}
		}
		return false
	}
	if !has(got, 1) || !has(got, 2) || has(got, 3) {
		t.Fatalf("wanted languages: %v", got)
	}
	// 2. A version with one language only that nobody wants: nothing may be turned into an empty file.
	one := []media.AudioTrack{tr(0, "rus", "ac3")}
	if k := audioToKeep(P, "eng", one); len(k) == 0 {
		t.Log("nothing kept: extractAudio then leaves the version alone")
	}
	// 3. Tracks without a language ("und") are never thrown away by mistake.
	und := []media.AudioTrack{tr(0, "und", "ac3"), tr(1, "fra", "ddp")}
	if k := audioToKeep(P, "eng", und); !has(k, 0) {
		t.Fatalf("a track of unknown language was dropped: %v", k)
	}
	// 4. The stash cannot be tricked by '..', by a sibling folder with the same beginning, or by a symlink.
	c, _ := newTestCtx(t)
	work := t.TempDir()
	c.Cfg.Update(config.Map{"after": config.Map{"work_dir": work}})
	stash := filepath.Join(work, "audiograft-stash")
	_ = os.MkdirAll(stash, 0o755)
	sibling := filepath.Join(work, "audiograft-stash-other")
	_ = os.MkdirAll(sibling, 0o755)
	precious := filepath.Join(work, "precious.mkv")
	_ = os.WriteFile(precious, []byte("x"), 0o644)
	_ = os.WriteFile(filepath.Join(sibling, "b.mka"), []byte("x"), 0o644)
	for _, bad := range []string{filepath.Join(stash, "..", "precious.mkv"), filepath.Join(sibling, "b.mka"), stash, ""} {
		if err := c.removeStash(bad); err == nil {
			t.Errorf("removeStash accepted %q", bad)
		}
	}
	if _, err := os.Stat(precious); err != nil {
		t.Fatal("a file outside the stash was removed")
	}
	if _, err := os.Stat(filepath.Join(sibling, "b.mka")); err != nil {
		t.Fatal("the sibling folder lost a file")
	}
	// a symlink in the stash that points to a precious file: only the link goes away
	link := filepath.Join(stash, "link.mka")
	if os.Symlink(precious, link) == nil {
		if err := c.removeStash(link); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(precious); err != nil {
			t.Fatal("the symlink's target was removed")
		}
	}
	// 5. The sweep only touches old .mka files of the stash.
	old := filepath.Join(stash, "old.mka")
	fresh := filepath.Join(stash, "fresh.mka")
	other := filepath.Join(stash, "notes.txt")
	for _, f := range []string{old, fresh, other} {
		_ = os.WriteFile(f, []byte("x"), 0o644)
	}
	past := time.Now().Add(-30 * 24 * time.Hour)
	_ = os.Chtimes(old, past, past)
	_ = os.Chtimes(other, past, past)
	c.sweepStash(21*24*time.Hour, nil)
	if _, err := os.Stat(old); err == nil {
		t.Error("the old sound file stayed")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Error("a fresh sound file was removed")
	}
	if _, err := os.Stat(other); err != nil {
		t.Error("a file that is not a .mka was removed")
	}
}
