//go:build cgo

package media

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPictureMD5SeesTheSameFilmThroughAnotherContainer(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	dir := t.TempDir()
	a, b, c := filepath.Join(dir, "a.mkv"), filepath.Join(dir, "b.mp4"), filepath.Join(dir, "c.mkv")
	mk := func(out string, src string) {
		if o, err := exec.Command("ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", src, "-t", "20", "-c:v", "libx264", "-pix_fmt", "yuv420p", out).CombinedOutput(); err != nil {
			t.Skipf("cannot make a test file: %v %s", err, o)
		}
	}
	mk(a, "testsrc=size=160x120:rate=25")
	mk(c, "testsrc2=size=160x120:rate=25")
	if o, err := exec.Command("ffmpeg", "-v", "error", "-y", "-i", a, "-c", "copy", b).CombinedOutput(); err != nil {
		t.Skipf("cannot remux: %v %s", err, o)
	}
	x, e1 := frameSum(a, 5, 5)
	y, e2 := frameSum(b, 5, 5)
	z, e3 := frameSum(c, 5, 5)
	if e1 != nil || e2 != nil || e3 != nil {
		t.Fatal(e1, e2, e3)
	}
	if x != y {
		t.Fatal("the same pictures in another container must give the same value")
	}
	if x == z {
		t.Fatal("another film must give another value")
	}
	n, err := PacketCount(a)
	if err != nil || n != 500 {
		t.Fatalf("%d %v", n, err)
	}
}

func frameSum(path string, start, dur float64) (string, error) {
	f, err := PictureFrames(path, start, dur)
	return strings.Join(f, " "), err
}
