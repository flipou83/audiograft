//go:build cgo

package engine

import (
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/flipou83/audiograft/internal/media"
)

// mkvmerge removes the wrapping of each AAC packet of a .ts: the kept track is a little smaller, and nothing is lost.
func TestKeptAACOfATsIsNotAProblem(t *testing.T) {
	for _, x := range []string{"ffmpeg", "mkvmerge"} {
		if _, err := exec.LookPath(x); err != nil {
			t.Skip(x + " is missing")
		}
	}
	c, d := newTestCtx(t)
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "Film"})
	run := func(name string, a ...string) {
		if out, err := exec.Command(name, a...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", name, err, out)
		}
	}
	base, out := filepath.Join(d, "b.ts"), filepath.Join(d, "o.mkv")
	run("ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc2=s=320x180:d=20", "-f", "lavfi", "-i", "sine=d=20", "-c:v", "mpeg2video", "-c:a", "aac", "-b:a", "96k", base)
	run("mkvmerge", "-q", "-o", out, base)
	bi, err := media.Probe(base, media.DefaultOptions)
	if err != nil {
		t.Fatal(err)
	}
	var plan StoredPlan
	plan.Base.ID, plan.Base.Path, plan.Keep = "PICTURE", base, []int{0}
	if _, err := c.verify("radarr:1", plan, bi, base, out, c.Config()); err != nil {
		t.Fatal(err)
	}
}

// A kept track described in other words but identical in content is accepted; another content under other words is not.
func TestKeptTrackIsJudgedOnItsContent(t *testing.T) {
	for _, x := range []string{"ffmpeg", "mkvmerge"} {
		if _, err := exec.LookPath(x); err != nil {
			t.Skip(x + " is missing")
		}
	}
	c, d := newTestCtx(t)
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "Film"})
	run := func(name string, a ...string) {
		if out, err := exec.Command(name, a...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", name, err, out)
		}
	}
	base, same, other := filepath.Join(d, "b.mkv"), filepath.Join(d, "same.mkv"), filepath.Join(d, "other.mkv")
	run("ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc2=s=320x180:d=20", "-f", "lavfi", "-i", "sine=d=20", "-f", "lavfi", "-i", "sine=f=700:d=20",
		"-map", "0", "-map", "1", "-map", "2", "-c:v", "mpeg4", "-c:a", "ac3", "-metadata:s:a:0", "language=eng", "-metadata:s:a:1", "language=fra", base)
	run("mkvmerge", "-q", "-o", same, "-a", "1", "--language", "1:spa", base) // the right track, described as Spanish
	run("mkvmerge", "-q", "-o", other, "-a", "2", base)                       // the French track in place of the English one
	bi, err := media.Probe(base, media.DefaultOptions)
	if err != nil {
		t.Fatal(err)
	}
	var plan StoredPlan
	plan.Base.ID, plan.Base.Path, plan.Keep = "PICTURE", base, []int{0}
	if _, err := c.verify("radarr:1", plan, bi, base, same, c.Config()); err != nil {
		t.Errorf("identical content refused: %v", err)
	}
	if _, err := c.verify("radarr:1", plan, bi, base, other, c.Config()); err == nil {
		t.Error("another track was accepted")
	}
}
