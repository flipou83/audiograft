//go:build cgo

package engine

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/mux"
	"github.com/flipou83/audiograft/internal/planner"
)

func TestSubtitlesOfYourFileFollowTheNewPicture(t *testing.T) {
	needTools(t)
	c, dir := newTestCtx(t)
	answeringRadarr(t, c, "radarr", nil)
	v, srt := filepath.Join(dir, "v.mkv"), filepath.Join(dir, "s.srt")
	makeFilm(t, v, "400", "1")
	write(t, srt, "1\n00:00:10,000 --> 00:00:12,000\nbonjour\n")
	target, rel := filepath.Join(dir, "lib", "F", "F.mkv"), filepath.Join(dir, "dl", "rel.mkv")
	_ = os.MkdirAll(filepath.Dir(target), 0o755)
	_ = os.MkdirAll(filepath.Dir(rel), 0o755)
	sh(t, "mkvmerge", "-q", "-o", target, v, "--language", "0:fre", srt, "--language", "0:fre", "--track-name", "0:Forced", srt, "--language", "0:eng", srt, "--language", "0:spa", srt)
	sh(t, "mkvmerge", "-q", "-o", rel, v, "--language", "0:eng", srt)
	cur, _ := media.Probe(target, media.DefaultOptions)
	mi, err := media.Probe(rel, media.DefaultOptions)
	if err != nil {
		t.Fatal(err)
	}
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "F", "path": target, "arr_id": 1})
	src := SourceFromMedia("g", "release", "F.2000.1080p.BluRay.x264-GRP", mi)
	plan := &planner.Combo{VideoSource: "g", KeepBase: []int{0}, BaseTitle: src.Title}
	sp, retry, err := c.alignAndPlan("radarr-1", *c.DB.GetItem("radarr-1"), plan, cur, SourceFromMedia("existing", "existing", "F", cur), []*Cand{{S: src}},
		map[string]*Real{"g": {Path: rel, MI: mi, Src: src}}, "eng", target, nil)
	if err != nil || retry || sp.Subs == nil || len(sp.Subs.IDs) != 2 {
		rows := c.DB.Logs("radarr-1", 0, 20)
		t.Fatalf("%+v %v %v %v", sp, retry, err, rows)
	}
	storePlan(t, c, "radarr-1", "radarr", target, sp)
	if err := c.Finalize("radarr-1"); err != nil {
		t.Fatal(err)
	}
	l, err := mux.Subtitles(c.Local(c.DB.GetItem("radarr-1").Path))
	n := map[string]int{}
	for _, s := range l {
		n[s.Lang]++
	}
	if err != nil || n["fra"] != 2 || n["eng"] != 1 || n["spa"] != 0 {
		t.Fatalf("%v %v", l, err)
	}
}

func TestSubtitlesOutOfStepAreNotTaken(t *testing.T) {
	needTools(t)
	c, dir := newTestCtx(t)
	v, w, srt := filepath.Join(dir, "v.mkv"), filepath.Join(dir, "w.mkv"), filepath.Join(dir, "s.srt")
	makeFilm(t, v, "400", "1")
	makeFilm(t, w, "400", "2") // another sound: nothing proves that they run together
	write(t, srt, "1\n00:00:10,000 --> 00:00:12,000\nbonjour\n")
	target := filepath.Join(dir, "F.mkv")
	sh(t, "mkvmerge", "-q", "-o", target, v, "--language", "0:fre", srt)
	cur, _ := media.Probe(target, media.DefaultOptions)
	mi, _ := media.Probe(w, media.DefaultOptions)
	if p := c.keepSubs("radarr-1", "eng", target, w, cur, mi, nil); p != nil {
		t.Fatalf("%+v", p)
	}
}

func TestFrozenAssemblies(t *testing.T) {
	c, _ := newTestCtx(t)
	w := &Worker{c: c, running: map[tag]bool{}}
	if w.Frozen() {
		t.Fatal("nothing runs")
	}
	w.running[tag{"finalize", "a"}] = true
	w.running[tag{"finalize", "b"}] = true
	c.Step("a", "Assembling the new file", 10)
	c.Step("b", "Waiting", 0)
	old := time.Now().Add(-3 * time.Hour)
	c.steps["a"].moved = old
	if w.Frozen() {
		t.Fatal("b still moves")
	}
	c.steps["b"].moved = old
	if !w.Frozen() {
		t.Fatal("both stopped moving 3 hours ago")
	}
}
