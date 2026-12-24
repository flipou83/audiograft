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
