package engine

import (
	"math"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/mux"
)

// filmSound is a reproducible soundtrack of secs seconds: loud and quiet moments, and a silence now and then.
func filmSound(secs float64, seed uint64) []int16 {
	out := make([]int16, int(secs*SR))
	v := 0.0
	for i := range out {
		s := float64(i) / SR
		v = 0.6*v + 0.4*float64(noiseAt(seed, i))*3
		loudness := 0.35 + 0.3*math.Sin(s/3+float64(seed)) + 0.2*math.Sin(s*1.7)
		if math.Mod(s, 47) < 1.2 {
			loudness = 0
		}
		out[i] = int16(16000 * v * math.Max(0, loudness))
	}
	return out
}

// cutUp makes the donor of a film: at each place, take = more (its own sound, seconds) or less (a part of the film left out).
type jump struct{ at, by float64 }

func cutUp(film []int16, jumps []jump) (donor []int16, truth []mux.Stretch) {
	pos, off := 0.0, 0.0
	for _, j := range jumps {
		truth = append(truth, mux.Stretch{From: pos, To: j.at, Off: off})
		donor = append(donor, film[int(pos*SR):int(j.at*SR)]...)
		pos = j.at
		if j.by > 0 {
			donor = append(donor, filmSound(j.by, uint64(j.at*7)+99)...)
		} else {
			pos -= j.by
		}
		off += j.by
	}
	return append(donor, film[int(pos*SR):]...), append(truth, mux.Stretch{From: pos, To: float64(len(film)) / SR, Off: off})
}

// changed is the same sound through another encoder: less loud, with some noise of its own.
func changed(s []int16) []int16 {
	out := make([]int16, len(s))
	for i, v := range s {
		out[i] = int16(0.7*float64(v) + 120*float64(noiseAt(5, i))*3)
	}
	return out
}

func TestEveryJumpIsFound(t *testing.T) {
	film := filmSound(750, 1)
	for _, js := range [][]jump{
		{{350, 0.268}}, {{350, -0.268}}, {{200, 0.040}}, {{200, -0.040}}, {{400, 2.503}}, {{150, 90}},
		{{50, -20}}, {{150, 0.5}, {300, -0.5}, {450, 0.12}, {550, -0.9}, {650, 3}}, {{100, -0.3}, {140, 0.6}}, {{30, 15}, {700, 0.7}},
	} {
		donor, truth := cutUp(film, js)
		m, why := findJumps(film, changed(donor), nil)
		if why != "" || len(m.Stretches) != len(truth) {
			t.Errorf("%v: %q %+v", js, why, m.Stretches)
			continue
		}
		for i, s := range m.Stretches {
			if math.Abs(s.Off-truth[i].Off) > 0.001 || math.Abs(s.From-truth[i].From) > 0.15 || math.Abs(s.To-truth[i].To) > 0.15 {
				t.Errorf("%v: %+v instead of %+v", js, s, truth[i])
			}
		}
	}
}

func TestWhatCannotBePutTogetherIsRefused(t *testing.T) {
	film := filmSound(750, 1)
	other := filmSound(750, 2)
	six := []jump{}
	for i := 1.0; i <= 6; i++ {
		six = append(six, jump{i * 100, 0.3})
	}
	many, _ := cutUp(film, six)
	missing, _ := cutUp(film, []jump{{350, -30}})
	slow := make([]int16, len(film))
	for i := range slow {
		slow[i] = film[int(float64(i)*0.9999)]
	}
	replaced := append(append(append([]int16{}, film[:300*SR]...), other[300*SR:400*SR]...), film[400*SR:]...)
	half := append(append([]int16{}, film[:375*SR]...), other[375*SR:]...)
	for name, x := range map[string]struct {
		s   []int16
		why string
	}{"another film": {other, "nothing in this sound"}, "six jumps": {many, "6 places"}, "a scene is missing": {missing, "are missing"},
		"another speed": {slow, "speed"}, "another scene": {replaced, "not the one of the film"}, "half": {half, "recognised"}} {
		if _, why := findJumps(film, x.s, nil); !strings.Contains(why, x.why) {
			t.Errorf("%s: %q", name, why)
		}
	}
}
