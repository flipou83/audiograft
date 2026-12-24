package media

import (
	"os/exec"
	"path/filepath"
	"testing"
)

// One reading must give exactly what a reading per track gives, and a file already read is not read again.
func TestDigestsEqualTheOldWay(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}
	f := filepath.Join(t.TempDir(), "é film.mkv")
	if out, err := exec.Command("ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc=d=4", "-f", "lavfi", "-i", "sine=d=4", "-f", "lavfi", "-i",
		"sine=f=900:d=4", "-map", "0", "-map", "1", "-map", "2", "-c:v", "mpeg4", "-c:a:0", "ac3", "-c:a:1", "flac", f).CombinedOutput(); err != nil {
		t.Skip(string(out))
	}
	mi, err := Probe(f, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, cb := range []Progress{nil, func(float64) {}} { // with and without the progress lines mixed in
		digests.m = map[digestKey]*Digest{}
		d, err := Digests(f, mi, cb)
		if err != nil {
			t.Fatal(err)
		}
		v, _ := StreamMD5(f, "v", 0, 0)
		a0, _ := StreamMD5(f, "a", 0, 0)
		a1, _ := StreamMD5(f, "a", 1, 0)
		if d.Video != v || d.Audio[0] != a0 || d.Audio[1] != a1 {
			t.Fatalf("different: %+v %s %s %s", d, v, a0, a1)
		}
		want := ExactSizes(f)
		for i, n := range want {
			if d.Bytes[i] != n {
				t.Fatalf("stream %d: %d bytes, %d the old way", i, d.Bytes[i], n)
			}
		}
		if d.Frames != 100 {
			t.Fatalf("frames: %d", d.Frames)
		}
		if again, _ := Digests(f, mi, nil); again != d {
			t.Fatal("read twice")
		}
	}
}
