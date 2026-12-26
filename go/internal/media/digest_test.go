package media

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

// After a disk error ffmpeg prints the digest of the part it read and ends as if all was well: this answer must be
// refused, and never remembered as the digest of the file.
func TestDigestsRefuseAHalfReadFile(t *testing.T) {
	real, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not installed")
	}
	dir := t.TempDir()
	f := filepath.Join(dir, "film.mkv")
	if out, err := exec.Command(real, "-v", "error", "-y", "-f", "lavfi", "-i", "sine=d=4", "-c:a", "ac3", f).CombinedOutput(); err != nil {
		t.Skip(string(out))
	}
	mi, err := Probe(f, Options{})
	if err != nil {
		t.Fatal(err)
	}
	old := ToolDir
	ToolDir = dir
	defer func() { ToolDir = old }()
	fake := filepath.Join(dir, "ffmpeg")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\necho 'size=       0kB speed=N/A    [in#0/matroska,webm @ 0x1] Error during demuxing: Input/output error' >&2\nexec "+real+" -t 1 \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, cb := range []Progress{nil, func(float64) {}} {
		if d, err := Digests(f, mi, cb); err == nil {
			t.Fatalf("accepted: %+v", d)
		}
	}
	_ = os.Remove(fake)
	d, err := Digests(f, mi, nil)
	if want, _ := StreamMD5(f, "a", 0, 0); err != nil || d.Audio[0] != want {
		t.Fatalf("the bad answer was kept: %+v %v", d, err)
	}
	Forget(f)
	if again, _ := Digests(f, mi, nil); again == d {
		t.Fatal("not forgotten")
	}
}

// What is written in a file (title, notes) is not a message of ffmpeg.
func TestDigestsOfAFilmWithStrangeNotes(t *testing.T) {
	dir := t.TempDir()
	for name, tag := range map[string]string{"title": "title=Connection timed out", "notes": "comment=" + strings.Repeat("abcdefghi ", 9000)} {
		p := filepath.Join(dir, name+".mkv")
		smallFilm(t, p, 30, 30, "-metadata", tag)
		if _, err := Digests(p, probed(t, p), func(float64) {}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	p := filepath.Join(dir, "Host is down (2010).mkv")
	smallFilm(t, p, 30, 30)
	if _, err := Digests(p, probed(t, p), func(float64) {}); err != nil {
		t.Errorf("the name of the film: %v", err)
	}
	if _, err := Digests(filepath.Join(dir, "none.mkv"), probed(t, p), nil); !errors.Is(err, ErrMedia) {
		t.Errorf("no file: %v", err)
	}
}

// A disk that stops answering half way gave a hash of half the track: the version was then blamed for it.
func TestHashOfAHalfReadTrack(t *testing.T) {
	dir := t.TempDir()
	fake := "#!/bin/sh\nfor x; do last=$x; done\necho MD5=0123456789abcdef0123456789abcdef > \"$last\"\necho '[matroska @ 0x1] Read error at pos. 123' >&2\n"
	_ = os.WriteFile(filepath.Join(dir, "ffmpeg"), []byte(fake), 0o755)
	was := ToolDir
	ToolDir = dir
	defer func() { ToolDir = was }()
	if s, err := StreamMD5Skips("/x.mkv", 0, []int{3}, 0, 0, nil); err == nil {
		t.Fatalf("accepted: %v", s)
	}
}
