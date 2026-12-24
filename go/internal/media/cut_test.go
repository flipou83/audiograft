package media

import (
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
)

// A donor sound moved earlier loses its first packets: the count must be right and the hash with those packets left
// out must equal the hash of a stream really cut there.
func TestCutPacketsAndSkippedHash(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("no ffprobe")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "a.mkv")
	if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=20", "-c:a", "ac3", "-y", src).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v %s", err, out)
	}
	if n, err := CutPackets(src, 0, 0, nil); err != nil || n != 0 {
		t.Fatalf("no shift: %d %v", n, err)
	}
	if n, err := CutPackets(src, 0, 500, nil); err != nil || n != 0 {
		t.Fatalf("later shift: %d %v", n, err)
	}
	// AC3 packets last about 32-35 ms: a 1000 ms move earlier leaves out the packets that start before 1000 ms
	n, err := CutPackets(src, 0, -1000, nil)
	if err != nil || n < 28 || n > 33 {
		t.Fatalf("1000 ms earlier: %d packets %v", n, err)
	}
	// the hash without the first n packets equals the hash of the file really cut after those packets
	cut := filepath.Join(dir, "cut.mkv")
	if out, err := exec.Command("ffmpeg", "-v", "error", "-i", src, "-map", "0:a:0", "-c", "copy", "-bsf:a", `noise=drop=lt(n\,`+strconv.Itoa(n)+`)`, "-y", cut).CombinedOutput(); err != nil {
		t.Fatalf("cut: %v %s", err, out)
	}
	want, err := StreamMD5(cut, "a", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	sums, err := StreamMD5Skips(src, 0, []int{n, 0, n + 1}, 0, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	whole, _ := StreamMD5(src, "a", 0, 0)
	if sums[0] != want {
		t.Errorf("hash with %d packets left out differs from the cut file", n)
	}
	if sums[1] != whole || sums[1] == sums[0] || sums[2] == sums[0] {
		t.Error("hashes of the other skips are wrong")
	}
}
