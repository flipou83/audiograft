//go:build cgo

package engine

import (
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
)

func TestWhatIsComparedInAFile(t *testing.T) {
	l := []media.AudioTrack{{Lang: "fra"}, {Lang: "eng"}, {Lang: "eng", Title: "Commentary by the director"}, {Lang: "eng"}}
	if ref, others := dubTracks(l, "eng"); ref != 1 || len(others) != 2 || others[0] != 0 || others[1] != 3 {
		t.Fatal(ref, others)
	}
	if _, others := dubTracks(l, "jpn"); len(others) != 0 {
		t.Fatal("without the original there is nothing to compare with")
	}
	at := func(l ...float64) (out []SyncPoint) {
		for i, x := range l {
			out = append(out, SyncPoint{T: float64(i * 600), Offset: x})
		}
		return
	}
	for _, x := range []struct {
		r     SyncResult
		state string
		off   float64
	}{
		{SyncResult{OK: true, DelayMS: -420, Points: at(-.42, -.42, -.42, -.42, -.42)}, "late", .42},
		{SyncResult{OK: true, DelayMS: 60, Points: at(.06, .06, .06, .06, .06)}, "ok", 0},
		{SyncResult{OK: true, DelayMS: -420, Points: at(-.42, -.42)}, "unsure", 0},
		{SyncResult{Points: at(0, 0, 0, .8, .8, .8)}, "part", -.8},
		{SyncResult{}, "unsure", 0},
	} {
		if s, off := dubState(x.r); s != x.state || off != x.off {
			t.Error(x.r, s, off)
		}
	}
}

func TestALateDubIsFound(t *testing.T) {
	for _, x := range []string{"ffmpeg", "mkvmerge"} {
		if _, err := exec.LookPath(x); err != nil {
			t.Skip(err)
		}
	}
	c, dir := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"dubs": config.Map{"on": true}})
	f := filepath.Join(dir, "Film (2001).mkv")
	// the same noises in both, 0.4 s later in the French one
	noise := "aevalsrc='0.4*sin(2*PI*(200+90*sin(t*0.7)+70*sin(t*t*0.013))*t)*(0.3+0.7*gt(sin(t*2.1+sin(t*0.37)*5),0.2))':s=16000:d=3600"
	if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=s=64x64:r=1:d=3600", "-f", "lavfi", "-i", noise, "-filter_complex", "[1:a]asplit[a][b];[b]adelay=400[c]",
		"-map", "0:v", "-map", "[a]", "-map", "[c]", "-c:v", "libx264", "-preset", "ultrafast", "-c:a", "ac3", "-metadata:s:a:0", "language=eng", "-metadata:s:a:1", "language=fre", "-t", "3600", f).CombinedOutput(); err != nil {
		t.Skip(err, string(out))
	}
	it := inLibrary(t, c, "radarr-1", f, "up_to_date")
	c.DB.UpdateItem(it.Key, F{"orig_lang": "eng"})
	w := NewWorker(c, Hooks{})
	if !w.nextDub() {
		t.Fatal("one film to measure")
	}
	s := c.Dubs()
	if s.Seen != 1 || s.Off != 1 || absf(s.Rows[0].Track.Off-0.4) > 0.02 || s.Rows[0].Track.Audio.Lang != "fra" {
		t.Fatalf("0.4 s late: %+v", s)
	}
	if w.nextDub() {
		t.Fatal("the same file is not measured twice")
	}
}
