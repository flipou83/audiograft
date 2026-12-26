//go:build cgo

package engine

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/mux"
	"github.com/flipou83/audiograft/internal/planner"
	"github.com/flipou83/audiograft/internal/store"
)

func TestStyledSubtitlesKeepTheirFonts(t *testing.T) {
	dir := t.TempDir()
	v, b := filepath.Join(dir, "v.mkv"), filepath.Join(dir, "base.mkv")
	makeFilm(t, v, "5", "1")
	makeFilm(t, b, "5", "1")
	ass := filepath.Join(dir, "s.ass")
	write(t, ass, "[Script Info]\nScriptType: v4.00+\n\n[V4+ Styles]\nFormat: Name, Fontname, Fontsize\nStyle: Default,MyFont,20\n\n[Events]\nFormat: Layer, Start, End, Style, Text\nDialogue: 0,0:00:01.00,0:00:02.00,Default,x\n")
	font := filepath.Join(dir, "MyFont.ttf")
	write(t, font, "font")
	old := filepath.Join(dir, "old.mkv")
	sh(t, "mkvmerge", "-q", "-o", old, v, "--language", "0:fre", ass, "--attachment-mime-type", "font/ttf", "--attach-file", font)
	subs, err := mux.Subtitles(old)
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out.mkv")
	cmd, err := mux.BuildCommand(mux.Spec{Out: out, Base: b, KeepAll: true, Subs: []mux.SubDonor{{Path: old, IDs: []int{subs[0].ID}, Fonts: mux.Fonts(old)}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := mux.Run(cmd, nil); err != nil {
		t.Fatal(err)
	}
	mi, _ := media.Probe(out, media.Options{})
	if !subs[0].Styled || mi.NSub != 1 || mi.NAttach != 1 {
		t.Error("the ASS subtitle is taken over without its font")
	}
}

// each pass of the quiet line launches ffprobe on every unchecked film while the check line is busy
func TestTheQuietLineReadsNothingForNothing(t *testing.T) {
	c, dir := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"integrity": config.Map{"library": true, "gpu_device": ""}, "auto_search": false})
	w := careWorker(t, c)
	bin := filepath.Join(dir, "bin")
	count := filepath.Join(dir, "count")
	real, _ := exec.LookPath("ffprobe")
	write(t, filepath.Join(bin, "ffprobe"), "#!/bin/sh\necho x >> "+count+"\nexec "+real+" \"$@\"\n")
	_ = os.Chmod(filepath.Join(bin, "ffprobe"), 0o755)
	src := filepath.Join(dir, "a.mkv")
	makeFilm(t, src, "2", "1")
	for i := 0; i < 20; i++ {
		p := filepath.Join(dir, "lib", fmt.Sprintf("F%d", i), "F.mkv")
		sh(t, "mkdir", "-p", filepath.Dir(p))
		sh(t, "cp", src, p)
		inLibrary(t, c, fmt.Sprintf("radarr-%d", i), p, "done")
	}
	c.DB.KVSet("care_baseline", true)
	media.ToolDir = bin
	defer func() { media.ToolDir = "" }()
	c.checks.try("newfilm", "x", true) // a new film is being checked
	r := w.careOnce()
	b, _ := os.ReadFile(count)
	n := strings.Count(string(b), "x")
	t.Logf("careOnce=%v ffprobe launched %d times for nothing", r, n)
	if n > 1 {
		t.Error("probes the whole library")
	}
}

func TestAScanWithoutTheLibraryCancelsNothing(t *testing.T) {
	c, dir := newTestCtx(t)
	p := filepath.Join(dir, "lib", "F.mkv") // not there: library share away
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "T", "path": p, "status": "awaiting_approval",
		"plan": `{"downloads":[{"guid":"g","handle":{"client":"sab","id":"J1"}}]}`})
	n0, _ := c.needed()
	e := store.Entry{}
	e.Item.Key, e.Item.App, e.Item.Title, e.Item.Path = "radarr-1", "radarr", "T", p
	c.register(c.Config(), planner.Prefs{}, nil, e, func(Item) bool { return false })
	n1, _ := c.needed()
	it := c.DB.GetItem("radarr-1")
	t.Logf("status %q note %q; needed before %v after %v", it.Status, it.Note, n0, n1)
	if it.Status != "awaiting_approval" {
		t.Error("lost its approval and its downloads are no longer protected")
	}
}

func TestAFileThatArrivesDuringTheCopyIsKept(t *testing.T) {
	c, dir := newTestCtx(t)
	shm, err := os.MkdirTemp("/dev/shm", "ag")
	if err != nil {
		t.Skip()
	}
	defer os.RemoveAll(shm)
	target, tmp := filepath.Join(dir, "lib", "Film.mkv"), filepath.Join(shm, "x.audiograft-tmp.mkv")
	write(t, target, "ORIGINAL")
	f, _ := os.Create(tmp)
	_, _ = f.Write(make([]byte, 600<<20))
	f.Close()
	go func() { // Radarr imports an upgrade under the same name while the new file is copied from the work disk
		time.Sleep(100 * time.Millisecond)
		_ = os.WriteFile(target+".new", []byte("RADARR UPGRADE"), 0o644)
		_ = os.Rename(target+".new", target)
	}()
	_, err = c.replace("k", target, tmp, c.Config(), "", false)
	fi, _ := os.Stat(target)
	t.Logf("err %v, target size %d, dir: %s", err, fi.Size(), lsDir(t, filepath.Dir(target)))
	if err == nil && fi.Size() == 600<<20 {
		t.Error("the file Radarr had just imported was overwritten and removed")
	}
}

func TestAPictureWithoutSoundIsSetAside(t *testing.T) {
	c, dir := newTestCtx(t)
	target, rel := filepath.Join(dir, "lib", "Film.mkv"), filepath.Join(dir, "rel.mkv")
	makeFilm(t, target, "30", "1")
	sh(t, "ffmpeg", "-v", "error", "-y", "-i", target, "-map", "0:v", "-c", "copy", rel)
	cur, _ := media.Probe(target, media.DefaultOptions)
	mi, _ := media.Probe(rel, media.DefaultOptions)
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film", "path": target, "arr_id": 1})
	src := SourceFromMedia("g", "release", "Film.2000.1080p.BluRay.x264-GRP", mi)
	plan := &planner.Combo{VideoSource: "g", Donors: []planner.Donor{{Source: "existing", Tracks: []int{0}}}, BaseTitle: src.Title}
	real := map[string]*Real{"g": {Path: rel, MI: mi, Src: src}}
	_, retry, err := c.alignAndPlan("radarr-1", *c.DB.GetItem("radarr-1"), plan, cur, SourceFromMedia("existing", "existing", "Film", cur), []*Cand{{S: src}}, real, "eng", target, nil)
	t.Logf("retry %v err %v, still offered: %v, tried: %v", retry, err, real["g"] != nil, c.DB.TriedGuids("radarr-1"))
	if retry && real["g"] != nil && len(c.DB.TriedGuids("radarr-1")) == 0 {
		t.Error("plan again with nothing changed: the same plan comes back up to 500 times")
	}
}

func TestAnAssemblyWaitsForRoom(t *testing.T) {
	c, dir := newTestCtx(t)
	answeringRadarr(t, c, "radarr", nil)
	work := filepath.Join(dir, "work")
	_ = c.Cfg.Update(config.Map{"after": config.Map{"work_dir": work}})
	target, rel := filepath.Join(dir, "lib", "Film.mkv"), filepath.Join(work, "audiograft-stash", "rel.mkv")
	makeFilm(t, target, "10", "1")
	makeFilm(t, rel, "10", "1")
	sp := &StoredPlan{Keep: []int{0}, Downloads: []PlanDownload{{GUID: "g", Handle: Handle{Client: "stash", ID: rel}}}}
	sp.Base.ID, sp.Base.Path = "g", rel
	storePlan(t, c, "radarr-1", "radarr", target, sp)
	waits := 0
	c.Sleep = func(time.Duration) {
		if waits++; waits == 3 {
			c.building.end("other") // the other one is finished
		}
	}
	c.building.start("other", 1e18) // the library disk has no room
	c.RunGuarded("radarr-1", c.Finalize)
	it := c.DB.GetItem("radarr-1")
	if waits != 3 || it.Status != "done" {
		t.Fatal(waits, it.Status, it.Note)
	}
}

func TestALateDubIsPutBackInStep(t *testing.T) {
	c, dir := newTestCtx(t)
	p := filepath.Join(dir, "donor.mkv")
	sh(t, "ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "anoisesrc=d=900:c=pink:seed=3:r=16000", "-filter_complex",
		"[0:a]asplit=3[a][b][c];[b]adelay=300|300[late];[c]adelay=20[fine]", "-map", "[a]", "-map", "[late]", "-map", "[fine]", "-c:a", "aac", "-b:a", "96k", p)
	if d := c.lateInItsFile("k", p, 0, 1, 900); d > -290 || d < -310 {
		t.Fatal("300 ms late: brought back", d)
	}
	if d := c.lateInItsFile("k", p, 0, 2, 900); d != 0 {
		t.Fatal("20 ms: nobody hears it", d)
	}
	a, b := soundOf{p, 0, 900}, soundOf{p, 1, 900}
	one, two := c.sameSound(a, b, nil), c.sameSound(b, a, nil)
	if !one.OK || !two.OK || one.DelayMS > -290 || two.DelayMS != -one.DelayMS || two.Points[0].Offset != -one.Points[0].Offset {
		t.Fatal(one.DelayMS, two.DelayMS, one.Reason)
	}
}

func TestSeveralTracksAreHashedInOneReading(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "donor.mkv")
	sh(t, "ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "sine=440:d=20", "-f", "lavfi", "-i", "sine=880:d=20", "-map", "0", "-map", "1", "-c:a", "ac3", p)
	tracks := []PlanTrack{{Ordinal: 0, DelayMS: -500}, {Ordinal: 1, DelayMS: -500}}
	all := cutHashes(p, tracks, 20, nil)
	if len(all) != 2 || cutHashes(p, tracks[:1], 20, nil) != nil {
		t.Fatal(all)
	}
	for _, x := range tracks {
		alone, err := media.StreamMD5Skips(p, x.Ordinal, all[x.Ordinal].skips, 0, 20, nil)
		if err != nil || strings.Join(alone, " ") != strings.Join(all[x.Ordinal].sums, " ") {
			t.Fatal(err, alone, all[x.Ordinal].sums)
		}
	}
}
