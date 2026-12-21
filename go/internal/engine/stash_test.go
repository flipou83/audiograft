//go:build cgo

package engine

import (
	"os"
	"path/filepath"
	"testing"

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
