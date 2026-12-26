//go:build cgo

package engine

import (
	"encoding/binary"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/mux"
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

// noiseWav writes a sound that is alike nowhere: noise whose loudness changes four times a second.
func noiseWav(t *testing.T, path string, secs int) {
	t.Helper()
	r := rand.New(rand.NewSource(3))
	b := make([]byte, secs*8000*2)
	loud := 0.0
	for i := 0; i < len(b)/2; i++ {
		if i%2000 == 0 {
			loud = 9000 * r.Float64()
		}
		binary.LittleEndian.PutUint16(b[i*2:], uint16(int16(loud*(2*r.Float64()-1))))
	}
	if err := os.WriteFile(path+".raw", b, 0o644); err != nil {
		t.Fatal(err)
	}
	tool(t, "ffmpeg", "-v", "error", "-f", "s16le", "-ar", "8000", "-ac", "1", "-i", path+".raw", "-ar", "48000", "-y", path)
}

// A Matroska file does not always begin at zero, and mkvmerge keeps the times written in it: the sound it lends was
// late (or early) by just that much.
func TestDelayWhenAFileDoesNotStartAtZero(t *testing.T) {
	dir := t.TempDir()
	f := func(n string) string { return filepath.Join(dir, n) }
	noiseWav(t, f("a.wav"), 240)
	tool(t, "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=s=64x36:r=24:d=240", "-i", f("a.wav"), "-c:v", "libx264", "-preset", "ultrafast", "-c:a", "flac", f("zero.mkv"))
	tool(t, "ffmpeg", "-v", "error", "-i", f("zero.mkv"), "-map", "0", "-c", "copy", "-output_ts_offset", "0.05", f("late.mkv"))
	for _, c := range [][2]string{{"zero.mkv", "late.mkv"}, {"late.mkv", "zero.mkv"}} {
		r := NewSyncer().Measure(f(c[0]), 0, f(c[1]), 0, 240, 240, MeasureOpts{Win: 10})
		if !r.OK {
			t.Fatal(r.Reason)
		}
		ids, err := mux.AudioIDs(f(c[1]))
		if err != nil {
			t.Fatal(err)
		}
		cmd, err := mux.BuildCommand(mux.Spec{Out: f("out.mkv"), Base: f(c[0]), KeepAll: true, Donors: []mux.Donor{{Path: f(c[1]), IDs: ids, DelayMs: []float64{r.DelayMS}}}})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := mux.Run(cmd, nil); err != nil {
			t.Fatal(err)
		}
		mi, err := media.Probe(f("out.mkv"), media.Options{})
		if err != nil || len(mi.Audio) != 2 {
			t.Fatal(mi, err)
		}
		got := NewSyncer().Measure(f("out.mkv"), 0, f("out.mkv"), 1, 240, 240, MeasureOpts{Win: 10, Same: true})
		if !got.OK {
			t.Fatal(got.Reason)
		}
		for _, p := range got.Points {
			if math.Abs(p.Offset) > 0.005 {
				t.Fatalf("%s + %s: asked %v ms, the added sound is %.0f ms off", c[0], c[1], r.DelayMS, p.Offset*1000)
			}
		}
	}
}
