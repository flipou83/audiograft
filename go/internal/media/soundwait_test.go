package media

import (
	"os"
	"path/filepath"
	"testing"
)

// The graphics chip is done with the picture long before the processor is done with the sound: the progress has to keep
// moving meanwhile, or the line says that the check is stopped while it works.
func TestProgressMovesWhileTheSoundIsRead(t *testing.T) {
	dir := t.TempDir()
	script := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	chip := script("chip", "echo out_time_us=100000000 >&2")
	script("ffmpeg", "for s in 20 40 60 80 100; do echo out_time_us=${s}000000 >&2; sleep 1.1; done")
	oldChip, oldDir := SystemFFmpeg, ToolDir
	SystemFFmpeg, ToolDir = chip, dir
	t.Cleanup(func() { SystemFFmpeg, ToolDir = oldChip, oldDir })
	film := script("film.mkv", "")

	var seen []float64
	r, err := CheckIntegrity(film, &Info{Duration: 100, Audio: []AudioTrack{{}}}, CheckOptions{Device: "/dev/dri/renderD128"},
		func(p float64) { seen = append(seen, p) })
	if err != nil || r.State != "ok" {
		t.Fatal(r, err)
	}
	moves, last := 0, 0.99
	for _, p := range seen {
		if p > last && p < 1 {
			moves, last = moves+1, p
		}
	}
	if moves < 3 {
		t.Fatalf("the progress did not follow the sound: %v", seen)
	}
}
