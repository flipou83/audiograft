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
