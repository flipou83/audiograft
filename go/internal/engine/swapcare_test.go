//go:build cgo

package engine

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
)

// watchedWhen is a player that shows Film (2000).mkv as long as on() says so.
func watchedWhen(t *testing.T, c *Ctx, on func() bool) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if on() {
			_, _ = fmt.Fprint(w, `[{"NowPlayingItem":{"Path":"/films/Film (2000).mkv","Name":"x"}}]`)
			return
		}
		_, _ = fmt.Fprint(w, `[]`)
	}))
	t.Cleanup(srv.Close)
	_ = c.Cfg.Update(config.Map{"jellyfin": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
}

// filmWithSubs has one sound track, French subtitles (mkvmerge's track 2) and Spanish ones.
func filmWithSubs(t *testing.T, p string) {
	t.Helper()
	bare, srt := filepath.Join(t.TempDir(), "bare.mkv"), filepath.Join(t.TempDir(), "s.srt")
	makeFilm(t, bare, "10", "1")
	write(t, srt, "1\n00:00:01,000 --> 00:00:02,000\nbonjour\n")
	write(t, p, "") // makes the folder
	if out, err := exec.Command("mkvmerge", "-q", "-o", p, bare, "--language", "0:fre", srt, "--language", "0:spa", srt).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
}

// readyToClean stores the plan that takes the Spanish subtitles out of a film.
func readyToClean(t *testing.T, c *Ctx, target string) {
	t.Helper()
	answeringRadarr(t, c, "radarr", nil)
	filmWithSubs(t, target)
	_ = c.Cfg.Update(config.Map{"clean": config.Map{"library": true, "subtitles": true, "subtitle_languages": []any{"fr", "en"}}})
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film (2000)", "path": target, "status": "done"})
	plan, err := c.planCleaning(*c.DB.GetItem("radarr-1"), target)
	if err != nil || plan == nil {
		t.Fatal(plan, err)
	}
	storePlan(t, c, "radarr-1", "radarr", target, plan)
	c.DB.UpdateItem("radarr-1", F{"title": "Film (2000)"})
}

func subsIn(t *testing.T, p string) int {
	t.Helper()
	mi, err := media.Probe(p, media.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return mi.NSub
}

// A name of 243 bytes is a good name; with ".audiograft-tmp" behind it, it is too long for a disk.
func TestCleaningAFilmWithALongName(t *testing.T) {
	c, dir := newTestCtx(t)
	target := filepath.Join(dir, "lib", strings.Repeat("é", 119)+"e.mkv")
	readyToClean(t, c, target)
	if err := c.Finalize("radarr-1"); err != nil {
		t.Fatal(err)
	}
	if n := subsIn(t, target); n != 1 {
		id, _ := fileCareID(target)
		t.Fatalf("not cleaned: %d subtitles, %+v", n, c.DB.CareGet(id))
	}
}

func TestAFilmBeingWatchedIsNotCleaned(t *testing.T) {
	c, dir := newTestCtx(t)
	target := filepath.Join(dir, "lib", "Film (2000).mkv")
	readyToClean(t, c, target)
	watching, waits := true, 0
	watchedWhen(t, c, func() bool { return watching })
	c.Sleep = func(d time.Duration) {
		if d != time.Minute {
			return
		}
		if n := subsIn(t, target); n != 2 {
			t.Error("replaced while somebody was watching")
		}
		waits++
		watching = waits < 3
	}
	if err := c.Finalize("radarr-1"); err != nil {
		t.Fatal(err)
	}
	if n := subsIn(t, target); waits != 3 || n != 1 {
		t.Fatalf("%d waits, %d subtitles", waits, n)
	}
}
