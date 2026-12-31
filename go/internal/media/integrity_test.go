package media

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestQuickCheck(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.mkv")
	if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=s=320x180:r=24:d=90", "-f", "lavfi", "-i", "sine=d=90", "-c:v", "libx264", "-g", "24", "-c:a", "ac3", p).CombinedOutput(); err != nil {
		t.Skip(string(out))
	}
	mi, err := Probe(p, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if r, err := QuickCheck(p, mi); err != nil || r.State != "ok" {
		t.Fatalf("a good film: %+v %v", r, err)
	}
	b, _ := os.ReadFile(p)
	cut := filepath.Join(dir, "b.mkv")
	os.WriteFile(cut, b[:len(b)/2], 0o644)
	if r, err := QuickCheck(cut, mi); err != nil || r.State != "damaged" {
		t.Fatalf("a film cut in two: %+v %v", r, err)
	}
	for i := len(b) * 82 / 100; i < len(b)*94/100; i++ {
		b[i] = byte(i * 7)
	}
	end := filepath.Join(dir, "c.mkv")
	os.WriteFile(end, b, 0o644)
	if r, err := QuickCheck(end, mi); err != nil || r.State != "damaged" {
		t.Fatalf("a film whose end is noise: %+v %v", r, err)
	}
	if _, err := QuickCheck(filepath.Join(dir, "none.mkv"), mi); err == nil {
		t.Fatal("a file that is not there is not a damaged film")
	}
}

// A DTS track that begins late and stops early has nothing at the start nor at the end: ffmpeg then gives up, and the
// film was taken for a damaged one.
func TestQuickCheckTrackWithoutSoundThere(t *testing.T) {
	dir := t.TempDir()
	film, dts, p := filepath.Join(dir, "v.mkv"), filepath.Join(dir, "s.mka"), filepath.Join(dir, "a.mkv")
	for _, args := range [][]string{
		{"-f", "lavfi", "-i", "testsrc=s=1280x720:r=24:d=120", "-f", "lavfi", "-i", "sine=d=120", "-c:v", "libx264", "-preset", "ultrafast", "-qp", "10", "-g", "48", "-c:a", "ac3", film},
		{"-f", "lavfi", "-i", "sine=d=40:r=48000", "-ac", "2", "-c:a", "dca", "-strict", "-2", dts},
		{"-i", film, "-itsoffset", "30", "-i", dts, "-map", "0", "-map", "1", "-c", "copy", "-max_interleave_delta", "0", p},
	} {
		if out, err := exec.Command("ffmpeg", append([]string{"-v", "error"}, args...)...).CombinedOutput(); err != nil {
			t.Skip(string(out))
		}
	}
	mi, err := Probe(p, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if r, err := QuickCheck(p, mi); err != nil || r.State != "ok" {
		t.Fatalf("a good film with a short sound track: %+v %v", r, err)
	}
}
