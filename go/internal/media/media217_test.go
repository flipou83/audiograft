package media

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"testing"
)

func tool(t *testing.T, name string, args ...string) {
	t.Helper()
	if _, err := exec.LookPath(name); err != nil {
		t.Skip("no " + name)
	}
	if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
		t.Fatalf("%s: %v %s", name, err, out)
	}
}

// smallFilm makes a film with a picture and a sound of these lengths (seconds).
func smallFilm(t *testing.T, path string, picture, sound int, more ...string) {
	t.Helper()
	args := []string{"-v", "error", "-f", "lavfi", "-i", fmt.Sprintf("testsrc2=s=160x90:r=24:d=%d", picture), "-f", "lavfi", "-i", fmt.Sprintf("sine=d=%d", sound),
		"-c:v", "libx264", "-preset", "ultrafast", "-g", "24", "-c:a", "ac3"}
	tool(t, "ffmpeg", append(append(args, more...), "-y", path)...)
}

func probed(t *testing.T, p string) *Info {
	t.Helper()
	mi, err := Probe(p, Options{})
	if err != nil {
		t.Fatal(err)
	}
	return mi
}

// The full check said "ok" of a film whose picture, or whose sound, stops half way while the other goes on.
func TestPictureOrSoundStopsHalfWay(t *testing.T) {
	dir := t.TempDir()
	for name, l := range map[string][2]int{"picture": {60, 120}, "sound": {120, 60}} {
		p := filepath.Join(dir, name+".mkv")
		smallFilm(t, p, l[0], l[1])
		if r, err := CheckIntegrity(p, probed(t, p), CheckOptions{Front: true}, nil); err != nil || r.State != "damaged" {
			t.Errorf("the %s stops half way: %+v %v", name, r, err)
		}
	}
}

// Damage without a break is not one small glitch: seen on a big picture, read less than eight times faster than normal.
func TestDamageWithoutABreak(t *testing.T) {
	var times []float64
	for x := 100.0; x < 3700; x++ {
		times = append(times, x)
	}
	if r := judge(times, 7200, 7200, "x"); r.State != "damaged" {
		t.Errorf("an hour of damage: %+v", r)
	}
	if r := judge([]float64{100, 101, 102, 103.5, 105, 106.9, 108}, 7200, 7200, "x"); r.State != "slight" {
		t.Errorf("one damaged group of pictures: %+v", r)
	}
}

// A sound track read alone goes hundreds of times faster than normal: hardly any of its complaints were counted.
func TestSoundDamagedAllAlong(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.mkv"), filepath.Join(dir, "b.mkv")
	smallFilm(t, a, 120, 120)
	tool(t, "ffmpeg", "-v", "error", "-i", a, "-map", "0", "-c", "copy", "-bsf:a", "noise=amount=300", b)
	if r, err := CheckIntegrity(b, probed(t, b), CheckOptions{Audio: []int{0}}, nil); err != nil || r.State != "damaged" {
		t.Errorf("every packet is damaged: %+v %v", r, err)
	}
	if r, err := CheckIntegrity(a, probed(t, a), CheckOptions{Audio: []int{0}}, nil); err != nil || r.State != "ok" {
		t.Errorf("a good one: %+v %v", r, err)
	}
}
