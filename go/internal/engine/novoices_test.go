//go:build cgo

package engine

import (
	"fmt"
	"math"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/flipou83/audiograft/internal/media"
)

// Two dubs whose voices are far louder than the music they share: the whole sound says nothing, the music does.
func TestTwoDubsAreComparedWithoutTheirVoices(t *testing.T) {
	dir := t.TempDir()
	make := func(name string, music, voice int, late float64, six bool) soundOf {
		p := filepath.Join(dir, name)
		src := func(seed int, amp float64) []string {
			return []string{"-f", "lavfi", "-i", fmt.Sprintf("anoisesrc=c=pink:r=16000:a=%g:seed=%d:d=420", amp, seed)}
		}
		args := append([]string{"-v", "error", "-y"}, append(src(music, 0.02), append(src(music+1, 0.02), src(voice, 0.7)...)...)...)
		mix := "[l][r]join=inputs=2:channel_layout=stereo[m];[2:a]pan=stereo|c0=c0|c1=c0[v];[m][v]amix=inputs=2:normalize=0"
		if six {
			mix = "[2:a]asplit=2[v][q0];[q0]volume=0,asplit=3[q][x][y];[l][r][v][q][x][y]join=inputs=6:channel_layout=5.1:map=0.0-FL|1.0-FR|2.0-FC|3.0-LFE|4.0-BL|5.0-BR"
		}
		args = append(args, "-filter_complex", "[0:a]anull[l];[1:a]anull[r];"+mix+fmt.Sprintf(",adelay=%d:all=1[o]", int(late*1000)), "-map", "[o]", "-c:a", "flac", p)
		if out, err := exec.Command(media.Exe("ffmpeg"), args...).CombinedOutput(); err != nil {
			t.Skipf("this ffmpeg cannot make the test: %v %s", err, out)
		}
		return soundOf{p, 0, 420 + late}
	}
	en, fr, fr2 := make("en.mka", 10, 1, 0, true), make("fr.mka", 10, 2, 1.7, true), make("fr2.mka", 10, 3, 1.7, false)
	other := make("other.mka", 50, 1, 0, true)
	o := MeasureOpts{MaxShift: 20, TolMS: 60}
	if NewSyncer().Measure(en.path, 0, fr.path, 0, en.dur, fr.dur, o).OK {
		t.Fatal("too easy: this test proves nothing")
	}
	c, _ := newTestCtx(t)
	for _, x := range []soundOf{fr, fr2} {
		r := c.sameSound(en, x, nil)
		if !r.OK || r.NoVoices == "" || math.Abs(r.DelayMS+1700) > 5 {
			t.Errorf("%s: %v %q %v %s", x.path, r.OK, r.NoVoices, r.DelayMS, r.Reason)
		}
	}
	if r := withoutVoices(en, other, o); r.OK {
		t.Error("another film")
	}
}
