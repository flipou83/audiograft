package media

import (
	"bufio"
	"bytes"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
)

// hevc units: the first byte gives the type (type << 1).
func stream(units ...string) *nalReader {
	types := map[byte]byte{'V': 32, 'S': 33, 'I': 39, 'P': 1, 'R': 62}
	var b bytes.Buffer
	for _, u := range units {
		b.Write([]byte{0, 0, 0, 1, types[u[0]] << 1, 1})
		b.WriteString(u)
	}
	return &nalReader{r: bufio.NewReader(&b)}
}

func TestCompareNALs(t *testing.T) {
	orig := []string{"V", "S", "I1", "P1", "R1", "I2", "P2", "P3"}
	for name, c := range map[string]struct {
		new  []string
		same bool
	}{
		"identical":                  {orig, true},
		"headers written again":      {[]string{"V", "S", "I1", "P1", "R1", "V", "S", "I1", "I2", "P2", "V", "S", "P3"}, true},
		"a picture changed":          {[]string{"V", "S", "I1", "P1", "R1", "I2", "PX", "P3"}, false},
		"a picture missing":          {[]string{"V", "S", "I1", "P1", "R1", "I2", "P2"}, false},
		"Dolby Vision data lost":     {[]string{"V", "S", "I1", "P1", "I2", "P2", "P3"}, false},
		"HDR10+ data lost":           {[]string{"V", "S", "I1", "P1", "R1", "P2", "P3"}, false},
		"other settings slipped in":  {[]string{"V", "S", "I1", "P1", "R1", "SX", "I2", "P2", "P3"}, false},
		"something added at the end": {append(append([]string{}, orig...), "P4"), false},
	} {
		same, _, err := compareNALs("hevc", stream(orig...), stream(c.new...))
		if err != nil || same != c.same {
			t.Errorf("%s: same=%v err=%v, want %v", name, same, err, c.same)
		}
	}
}

func TestSamePictureRun(t *testing.T) {
	a := []string{"1", "2", "3", "4", "5", "6", "7", "8"}
	if !SamePictureRun(a, a[1:], 4) || !SamePictureRun(a[2:], a[:7], 4) {
		t.Error("a picture or two sooner or later must be accepted")
	}
	if SamePictureRun(a, []string{"1", "2", "3", "x", "5", "6", "7", "8"}, 4) {
		t.Error("a different picture must be refused")
	}
}

// With the real tools: mkvmerge repeats the video headers and cuts TrueHD at a major sync; neither is damage.
func TestRealToolsAfterMkvmerge(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe", "mkvmerge"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	d := t.TempDir()
	do := func(name string, args ...string) {
		if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
			t.Skipf("%s: %v %s", name, err, out)
		}
	}
	mp4, mkv := filepath.Join(d, "v.mp4"), filepath.Join(d, "v.mkv")
	do("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=s=320x180:r=24000/1001:d=20", "-c:v", "libx265", "-preset", "ultrafast",
		"-x265-params", "keyint=48:repeat-headers=0:log-level=error", "-pix_fmt", "yuv420p10le", mp4)
	do("mkvmerge", "-q", "-o", mkv, mp4)
	same, n, known, err := SameVideoData("hevc", mp4, mkv, nil)
	if !same || !known || err != nil || n < 400 {
		t.Errorf("same film not recognised: same=%v units=%d known=%v err=%v", same, n, known, err)
	}
	thd, donor, out := filepath.Join(d, "a.thd"), filepath.Join(d, "donor.mkv"), filepath.Join(d, "new.mkv")
	do("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=f=440:d=6:r=48000", "-ac", "2", "-c:a", "truehd", "-strict", "-2", thd)
	do("mkvmerge", "-q", "-o", donor, thd)
	for _, delay := range []int{-2, -40, -700} {
		do("mkvmerge", "-q", "-o", out, "--sync", "0:"+strconv.Itoa(delay), donor)
		want, err := StreamMD5(out, "a", 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		skips, err := CutCandidates(donor, 0, delay, nil)
		if err != nil {
			t.Fatal(err)
		}
		sums, err := StreamMD5Skips(donor, 0, skips, 0, 0, nil)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, s := range sums {
			found = found || s == want
		}
		if !found {
			t.Errorf("delay %d ms: the cut track was not recognised (tried %v)", delay, skips)
		}
	}
}
