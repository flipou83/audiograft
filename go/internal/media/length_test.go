package media

import (
	"os"
	"path/filepath"
	"testing"
)

// A subtitle that stays on the screen (or comes) long after the last picture makes the container announce a longer
// film: the film is whole.
func TestLateSubtitleIsNotACutFilm(t *testing.T) {
	dir := t.TempDir()
	f := func(n string) string { return filepath.Join(dir, n) }
	smallFilm(t, f("a.mkv"), 100, 100)
	for name, line := range map[string]string{"long": "00:01:30,000 --> 00:05:00,000", "late": "00:03:00,000 --> 00:03:05,000"} {
		_ = os.WriteFile(f(name+".srt"), []byte("1\n00:00:05,000 --> 00:00:08,000\nHello\n\n2\n"+line+"\nBye\n"), 0o644)
		tool(t, "mkvmerge", "-q", "-o", f(name+".mkv"), f("a.mkv"), f(name+".srt"))
		tool(t, "ffmpeg", "-v", "error", "-i", f(name+".mkv"), "-map", "0", "-c", "copy", f(name+"2.mkv"))
		tool(t, "ffmpeg", "-v", "error", "-i", f(name+".mkv"), "-map", "0", "-c", "copy", "-c:s", "mov_text", f(name+".mp4"))
		for _, p := range []string{name + ".mkv", name + "2.mkv", name + ".mp4"} {
			mi := probed(t, f(p))
			if mi.Duration < 99 || mi.Duration > 102 {
				t.Errorf("%s: length %.1f, the film lasts 100 s", p, mi.Duration)
			}
			if r, err := QuickCheck(f(p), mi); err != nil || r.State != "ok" {
				t.Errorf("%s: quick check %+v %v", p, r, err)
			}
			if r, err := CheckIntegrity(f(p), mi, CheckOptions{Front: true}, nil); err != nil || r.State != "ok" {
				t.Errorf("%s: full check %+v %v", p, r, err)
			}
		}
	}
	// the same film really cut in two is still found
	b, _ := os.ReadFile(f("late2.mkv"))
	_ = os.WriteFile(f("cut.mkv"), b[:len(b)/2], 0o644)
	if r, err := CheckIntegrity(f("cut.mkv"), probed(t, f("cut.mkv")), CheckOptions{Front: true}, nil); err != nil || r.State != "damaged" {
		t.Errorf("cut in two: %+v %v", r, err)
	}
}

// Recordings and cut files do not begin at zero.
func TestFilmThatStartsLate(t *testing.T) {
	dir := t.TempDir()
	f := func(n string) string { return filepath.Join(dir, n) }
	smallFilm(t, f("a.mkv"), 100, 100)
	tool(t, "ffmpeg", "-v", "error", "-i", f("a.mkv"), "-map", "0", "-c", "copy", "-output_ts_offset", "600", f("b.mkv"))
	tool(t, "ffmpeg", "-v", "error", "-i", f("a.mkv"), "-map", "0", "-c", "copy", "-output_ts_offset", "600", f("c.ts"))
	tool(t, "mkvmerge", "-q", "-o", f("d.mkv"), f("b.mkv"))
	for _, p := range []string{"b.mkv", "c.ts", "d.mkv"} {
		mi := probed(t, f(p))
		if mi.Duration < 99 || mi.Duration > 102 {
			t.Errorf("%s: length %.1f", p, mi.Duration)
		}
		if end, err := VideoEnd(f(p), mi.Duration); err != nil || end < 99 || end > 102 {
			t.Errorf("%s: the picture ends at %.1f %v", p, end, err)
		}
		if r, err := QuickCheck(f(p), mi); err != nil || r.State != "ok" {
			t.Errorf("%s: quick check %+v %v", p, r, err)
		}
		if r, err := CheckIntegrity(f(p), mi, CheckOptions{Front: true}, nil); err != nil || r.State != "ok" {
			t.Errorf("%s: full check %+v %v", p, r, err)
		}
	}
}
