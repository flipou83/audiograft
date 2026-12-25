//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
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

// Killed right after the swap (kill -9 at each system call showed it): the film had its new name, the list the old one.
func TestTheNewNameIsKnownBeforeTheSwapIsForgotten(t *testing.T) {
	c, dir := newTestCtx(t)
	lib := filepath.Join(dir, "lib")
	target, final := filepath.Join(lib, "Film.mkv"), filepath.Join(lib, "New.mkv")
	write(t, target, "OLD")
	write(t, target+".audiograft-tmp", "NEW")
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film", "path": target, "status": "running"})
	if _, err := c.replace("radarr-1", target, target+".audiograft-tmp", c.Config(), final, false); err != nil {
		t.Fatal(err)
	}
	if p := c.DB.GetItem("radarr-1").Path; len(c.DB.KVPrefix(swapKey)) == 0 && p != final {
		t.Fatalf("the note is gone and the film is looked for at %s", p)
	}
}

// Stopped while the original was copied to a backup folder on another disk.
func TestHalfABackupIsNotLeftBehind(t *testing.T) {
	for _, whole := range []bool{false, true} {
		c, dir := newTestCtx(t)
		target, backup := filepath.Join(dir, "lib", "Film.mkv"), filepath.Join(dir, "bak", "radarr-1-Film.mkv")
		write(t, target, "OLD")
		write(t, target+".audiograft-tmp", "NEW")
		if whole {
			write(t, backup, "OLD")
		} else {
			write(t, backup+partName, "OL")
		}
		c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film", "path": target, "status": "queued"})
		c.DB.KVSet(swapKey+"radarr-1", swapNote{Target: target, Final: target, Backup: backup, Tmp: target + ".audiograft-tmp"})
		c.RecoverInterruptedSwaps()
		if names(filepath.Dir(target)) != "Film.mkv" || read(t, target) != "OLD" || exists(backup+partName) {
			t.Error(whole, names(filepath.Dir(target)), names(filepath.Dir(backup)))
		}
		if l := c.DB.OldBackups(-1); whole != (len(l) == 1) {
			t.Error("a whole copy goes away with the old backups", whole, l)
		}
	}
}

func TestALongNameCrossesTheDisks(t *testing.T) {
	other, err := os.MkdirTemp("/dev/shm", "ag")
	if err != nil || sameDev(other, t.TempDir()) {
		t.Skip("one disk only")
	}
	defer os.RemoveAll(other)
	name := strings.Repeat("a", 250) + ".mkv"
	src, dst := filepath.Join(other, name), filepath.Join(t.TempDir(), name)
	write(t, src, "FILM")
	if err := moveFile(src, dst); err != nil || read(t, dst) != "FILM" || exists(src) {
		t.Fatal(err)
	}
}

// swapReady stores a plan that takes the whole of another version (same length, same sound).
func swapReady(t *testing.T, c *Ctx, dir, title string) (target string) {
	t.Helper()
	answeringRadarr(t, c, "radarr", nil)
	target = filepath.Join(dir, "lib", "Film (2000).mkv")
	rel := filepath.Join(dir, "dl", "rel.mkv")
	makeFilm(t, target, "10", "1")
	makeFilm(t, rel, "10", "1")
	sp := &StoredPlan{Keep: []int{0}, NewTitle: title}
	sp.Base.ID, sp.Base.Path = "g", rel
	storePlan(t, c, "radarr-1", "radarr", target, sp)
	c.DB.UpdateItem("radarr-1", F{"title": "Film (2000)"})
	return target
}

// A copy from the work folder takes minutes: nobody asked again whether the film was being watched.
func TestWhoWatchesIsAskedAfterTheCopy(t *testing.T) {
	work, err := os.MkdirTemp("/dev/shm", "ag")
	if err != nil || sameDev(work, t.TempDir()) {
		t.Skip("one disk only")
	}
	defer os.RemoveAll(work)
	c, dir := newTestCtx(t)
	target, asked := swapReady(t, c, dir, ""), 0
	_ = c.Cfg.Update(config.Map{"after": config.Map{"work_dir": work}})
	watchedWhen(t, c, func() bool {
		if asked++; !strings.Contains(names(filepath.Dir(target)), ".audiograft-tmp") {
			t.Error("asked before the copy")
		}
		return false
	})
	if err := c.Finalize("radarr-1"); err != nil || asked != 1 {
		t.Fatal(err, asked)
	}
	if n := names(filepath.Dir(target)); strings.Contains(n, "audiograft-") || names(work) != "" {
		t.Fatal(n, names(work))
	}
}

// The new name was free when it was chosen; the film was then watched for two hours.
func TestANameTakenMeanwhileIsNotOverwritten(t *testing.T) {
	c, dir := newTestCtx(t)
	target := swapReady(t, c, dir, "Film.2000.1080p-GRP")
	watching, other := true, filepath.Join(dir, "lib", "Film.2000.1080p.AudioGraft-GRP.mkv")
	watchedWhen(t, c, func() bool { return watching })
	c.Sleep = func(time.Duration) { watching = false; write(t, other, "ANOTHER FILM") }
	if err := c.Finalize("radarr-1"); err != nil {
		t.Fatal(err)
	}
	if read(t, other) != "ANOTHER FILM" || c.DB.GetItem("radarr-1").Path == other || !exists(c.DB.GetItem("radarr-1").Path) || exists(target) {
		t.Fatal(names(filepath.Dir(target)))
	}
}

// A share that refuses for a moment: what could not be deleted or renamed during the swap is done an hour later.
func TestWhatTheSwapCouldNotFinishIsDoneLater(t *testing.T) {
	c, dir := newTestCtx(t)
	lib := filepath.Join(dir, "lib")
	target, final := filepath.Join(lib, "Film.mkv"), filepath.Join(lib, "New.mkv")
	old, sub := target+".audiograft-old", filepath.Join(lib, "Film.fr.srt")
	write(t, target+"/x", "") // a folder that is not empty cannot be deleted: like a file on a share that refuses
	write(t, sub, "bonjour")
	write(t, final+".audiograft-tmp", "NEW")
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film", "path": target, "status": "done"})
	if _, err := c.replace("radarr-1", target, final+".audiograft-tmp", c.Config(), final, false); err != nil {
		t.Fatal(err)
	}
	c.Housekeeping()
	if !exists(old) || len(c.DB.KVPrefix(swapKey)) != 1 {
		t.Fatal("still refused: it must not be forgotten", names(lib))
	}
	_ = os.Remove(old + "/x")
	c.Housekeeping()
	if names(lib) != "New.fr.srt | New.mkv" || len(c.DB.KVPrefix(swapKey)) != 0 || c.DB.GetItem("radarr-1").Path != final {
		t.Fatal(names(lib))
	}
}

func TestTheSubtitlesOfAnotherFilmAreNotTaken(t *testing.T) {
	c, dir := newTestCtx(t)
	lib := filepath.Join(dir, "lib")
	for _, n := range []string{"Alien.mkv", "Alien.fr.srt", "Alien.3.mkv", "Alien.3.fr.srt", "Alien-Covenant.mkv", "Alien-Covenant.nfo"} {
		write(t, filepath.Join(lib, n), n)
	}
	c.moveCompanions("k", filepath.Join(lib, "Alien.mkv"), filepath.Join(lib, "Alien.1979.mkv"))
	if n := names(lib); n != "Alien-Covenant.mkv | Alien-Covenant.nfo | Alien.1979.fr.srt | Alien.3.fr.srt | Alien.3.mkv | Alien.mkv" {
		t.Fatal(n)
	}
	// stopped half way through the renames, then gone through again: what has the new name keeps it
	write(t, filepath.Join(lib, "Alien.1979.mkv"), "x")
	write(t, filepath.Join(lib, "Alien.nfo"), "x")
	c.moveCompanions("k", filepath.Join(lib, "Alien.mkv"), filepath.Join(lib, "Alien.1979.mkv"))
	if n := names(lib); !strings.Contains(n, "| Alien.1979.fr.srt | Alien.1979.mkv | Alien.1979.nfo |") {
		t.Fatal(n)
	}
}

// Radarr deletes the whole folder of a film that TheMovieDB removed: only when what is inside is known.
func TestAFolderNobodyLookedAtIsNotDeleted(t *testing.T) {
	c, w, f, d := library(t)
	unknown := film(t, d+"/Two (2020)/Another film.mkv", "640x360", "4", "440") // Radarr did not recognise it
	f.movies = append(f.movies,
		map[string]any{"id": 1.0, "tmdbId": 1001.0, "title": "One", "year": 2020.0, "status": "deleted", "path": "/not/mounted/One (2020)", "hasFile": true,
			"movieFile": map[string]any{"id": 10.0, "path": "/not/mounted/One (2020)/One.mkv"}},
		map[string]any{"id": 2.0, "tmdbId": 1002.0, "title": "Two", "year": 2020.0, "status": "deleted", "path": filepath.Dir(unknown), "hasFile": false},
		map[string]any{"id": 3.0, "tmdbId": 1003.0, "title": "Three", "year": 2020.0, "status": "deleted", "path": "/not/mounted/Three (2020)", "hasFile": false})
	tt := c.TidyState()
	tt.Seen["1"], tt.Seen["2"], tt.Seen["3"] = 1, 1, 1
	w.tidyGone(&tt)
	if got := strings.Join(f.log, " | "); got != "DELETE movie/3 false" {
		t.Fatal(got)
	}
}

func TestAReleaseNameWithASlash(t *testing.T) {
	c, dir := newTestCtx(t)
	target := swapReady(t, c, dir, "Fahrenheit 9/11: 2004 1080p BluRay x264-GRP")
	if err := c.Finalize("radarr-1"); err != nil {
		t.Fatal(err)
	}
	if n := names(filepath.Dir(target)); n != "Fahrenheit 9-11- 2004 1080p BluRay x264.AudioGraft-GRP.mkv" {
		t.Fatal(n)
	}
}

// mkvmerge is killed once (no memory left): the French subtitles of the old file were lost for good.
func TestABadMomentDoesNotCostTheSubtitles(t *testing.T) {
	c, dir := newTestCtx(t)
	target := swapReady(t, c, dir, "")
	filmWithSubs(t, target)
	var sp StoredPlan
	_ = json.Unmarshal([]byte(c.DB.GetItem("radarr-1").Plan), &sp)
	sp.Subs, sp.TargetSize = &PlanSubs{IDs: []int{2}}, 0
	storePlan(t, c, "radarr-1", "radarr", target, &sp)
	real, _ := exec.LookPath("mkvmerge")
	tools := filepath.Join(dir, "tools")
	write(t, filepath.Join(tools, "mkvmerge"), "#!/bin/sh\nif [ \"$1\" = --gui-mode ] && mkdir "+tools+"/once 2>/dev/null; then kill -9 $$; fi\nexec "+real+" \"$@\"\n")
	_ = os.Chmod(filepath.Join(tools, "mkvmerge"), 0o755)
	old := media.ToolDir
	media.ToolDir = tools
	defer func() { media.ToolDir = old }()
	if err := c.Finalize("radarr-1"); err != nil {
		t.Fatal(err)
	}
	if n := subsIn(t, c.DB.GetItem("radarr-1").Path); n != 1 || !exists(tools+"/once") {
		t.Fatal(n, "subtitles")
	}
}

// The same episode is twice in the list (Sonarr gave it a new number meanwhile). The second assembly wrote in the working file
// of the first one, which had just been checked: half a film took the place of the original.
func TestTwoAssembliesNeverShareAFile(t *testing.T) {
	c, dir := newTestCtx(t)
	target := swapReady(t, c, dir, "")
	_ = c.Cfg.Update(config.Map{"integrity": config.Map{"new": true, "gpu_device": ""}})
	other := filepath.Join(dir, "dl", "other.mkv")
	makeFilm(t, other, "10", "1")
	sp := &StoredPlan{Keep: []int{0}}
	sp.Base.ID, sp.Base.Path = "g", other
	storePlan(t, c, "radarr-2", "radarr", target, sp)
	real, _ := exec.LookPath("mkvmerge")
	tools := filepath.Join(dir, "tools")
	write(t, filepath.Join(tools, "mkvmerge"), "#!/bin/sh\ncase \"$*\" in *--gui-mode*other.mkv*) head -c 100000 "+other+" > \"$3\"; touch "+tools+"/half; sleep 3; exit 2;; esac\nexec "+real+" \"$@\"\n")
	_ = os.Chmod(filepath.Join(tools, "mkvmerge"), 0o755)
	old := media.ToolDir
	media.ToolDir = tools
	defer func() { media.ToolDir = old }()
	watching, second := true, make(chan error, 1)
	watchedWhen(t, c, func() bool { return watching })
	c.Sleep = func(d time.Duration) {
		time.Sleep(10 * time.Millisecond)
		if d == time.Minute { // the first one is built and checked, and waits
			watching = false
			go func() { second <- c.Finalize("radarr-2") }()
			for i := 0; i < 40 && !exists(tools+"/half"); i++ {
				time.Sleep(50 * time.Millisecond)
			}
		}
	}
	if err := c.Finalize("radarr-1"); err != nil {
		t.Fatal(err)
	}
	<-second
	if fi, err := os.Stat(target); err != nil || fi.Size() <= 100000 {
		t.Fatal("half a film in the library", fi, err)
	}
}

// Radarr upgrades the film while the versions are being downloaded: its file has another name. That is no failure.
func TestAFileReplacedUnderAnotherNameIsFollowed(t *testing.T) {
	c, dir := newTestCtx(t)
	target := swapReady(t, c, dir, "")
	better := filepath.Join(filepath.Dir(target), "Film.2000.2160p.mkv")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `[{"id":2,"path":%q}]`, better)
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"radarr": config.Map{"url": srv.URL}})
	_ = os.Rename(target, better)
	c.RunGuarded("radarr-1", c.Finalize)
	if it := c.DB.GetItem("radarr-1"); it.Status != "wanted" || it.Checked != 0 || it.Path != better || c.DB.CountSince("failed", 0) != 0 {
		t.Fatalf("%s %q %v %s", it.Status, it.Note, it.Checked, it.Path)
	}
}

// The share goes away during the assembly: the downloads are kept and the file goes on when it is back.
func TestTheLibraryGoesAwayDuringTheAssembly(t *testing.T) {
	c, dir := newTestCtx(t)
	target := swapReady(t, c, dir, "")
	lib := filepath.Dir(target)
	for i := 2; i < 6; i++ {
		c.DB.UpsertItem(fmt.Sprintf("radarr-%d", i), F{"app": "radarr", "title": "x", "path": fmt.Sprintf("%s/%d/f.mkv", dir, i), "status": "done"})
	}
	var sp StoredPlan
	_ = json.Unmarshal([]byte(c.DB.GetItem("radarr-1").Plan), &sp)
	work := filepath.Join(dir, "work")
	stash := filepath.Join(work, "audiograft-stash", "rel.mkv")
	write(t, stash, "")
	_ = os.Rename(sp.Base.Path, stash)
	sp.Base.Path, sp.Downloads = stash, []PlanDownload{{GUID: "g", Handle: Handle{Client: stashClient, ID: stash}}}
	storePlan(t, c, "radarr-1", "radarr", target, &sp)
	_ = c.Cfg.Update(config.Map{"after": config.Map{"work_dir": work}})
	watching := true
	watchedWhen(t, c, func() bool { return watching })
	c.DB.UpdateItem("radarr-1", F{"title": "Film (2000)"})
	c.Sleep = func(time.Duration) { watching = false; _ = os.Rename(lib, lib+" (not mounted)") }
	c.RunGuarded("radarr-1", c.Finalize)
	if it := c.DB.GetItem("radarr-1"); it.Status != "wanted" || !exists(stash) || !exists(lib+" (not mounted)/Film (2000).mkv") {
		t.Fatalf("%s %q, download kept: %v", it.Status, it.Note, exists(stash))
	}
}

// Only the name changes, but a player that reads the film would no longer find it.
func TestTheNameDoesNotChangeWhileItIsWatched(t *testing.T) {
	c, f := rating(t)
	old := filepath.Join(f.dir, "Film (2000).AudioGraft-GRP.mkv")
	makeVideo(t, old)
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "arr_id": 1, "title": "x", "path": old, "profile_id": 1, "orig_lang": "eng", "status": "done", "arr_score": 9400})
	w, on := NewWorker(c, Hooks{}), true
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if on {
			_, _ = fmt.Fprintf(rw, `[{"NowPlayingItem":{"Path":%q,"Name":"y"}}]`, old)
			return
		}
		_, _ = fmt.Fprint(rw, `[]`)
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"jellyfin": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
	if w.retag("radarr:1") || !exists(old) {
		t.Fatal("renamed while somebody was watching")
	}
	on = false
	if !w.retag("radarr:1") || exists(old) || len(c.DB.KVPrefix(swapKey)) != 0 {
		t.Fatal(names(f.dir))
	}
	// stopped between the rename and the writing down: the next start ends it
	now := c.DB.GetItem("radarr:1").Path
	write(t, strings.TrimSuffix(old, ".mkv")+".fr.srt", "bonjour")
	c.DB.UpdateItem("radarr:1", F{"path": old})
	c.DB.KVSet(swapKey+"radarr:1", swapNote{Target: old, Final: now})
	c.RecoverInterruptedSwaps()
	if c.DB.GetItem("radarr:1").Path != now || !exists(strings.TrimSuffix(now, ".mkv")+".fr.srt") {
		t.Fatal(names(f.dir))
	}
}

// The share can only be read for a moment: the working copy, as big as a film, stayed there until the next start.
func TestTheWorkingCopyIsNotForgotten(t *testing.T) {
	c, dir := newTestCtx(t)
	target := filepath.Join(dir, "lib", "Film.mkv")
	tmp := target + ".audiograft-tmp"
	write(t, target, "OLD")
	write(t, tmp+"/x", "")                   // cannot be deleted, like a file on such a share
	write(t, target+".audiograft-old/x", "") // the swap is refused
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film", "path": target, "status": "wanted"})
	if _, err := c.replace("radarr-1", target, tmp, c.Config(), "", false); err == nil {
		t.Fatal("this swap cannot work")
	}
	_ = os.Chmod(tmp, 0o755) // (it was given the rights of a file)
	_ = os.Remove(tmp + "/x")
	c.Housekeeping()
	if exists(tmp) || read(t, target) != "OLD" || len(c.DB.KVPrefix(swapKey)) != 0 {
		t.Fatal(names(filepath.Dir(target)))
	}
}

// The quick look at the start and the end could not run: the film was replaced by one that nobody had looked at.
func TestAFilmThatCouldNotBeLookedAtReplacesNothing(t *testing.T) {
	c, dir := newTestCtx(t)
	target := swapReady(t, c, dir, "")
	_ = c.Cfg.Update(config.Map{"integrity": config.Map{"new": true, "gpu_device": ""}})
	NewWorker(c, Hooks{}).queued[tag{"process", "radarr-2"}] = true // another film waits: only a quick look
	real, _ := exec.LookPath("ffmpeg")
	tools := filepath.Join(dir, "tools")
	write(t, filepath.Join(tools, "ffmpeg"), "#!/bin/sh\ncase \"$*\" in *' -t 20 '*) echo 'x: Input/output error' >&2; exit 1;; esac\nexec "+real+" \"$@\"\n")
	_ = os.Chmod(filepath.Join(tools, "ffmpeg"), 0o755)
	old := media.ToolDir
	media.ToolDir = tools
	defer func() { media.ToolDir = old }()
	before, _ := fileCareID(target)
	err := c.Finalize("radarr-1")
	if after, _ := fileCareID(target); err == nil || after != before {
		t.Fatal("replaced without a look", err)
	}
}
