package media

import (
	"math"
	"math/rand/v2"
	"testing"
)

// A picture with details at every size, like a photograph; "enlarged" holds nothing finer than 1080p can show.
func drawn(w, h int, enlarged bool) []uint16 {
	r := rand.New(rand.NewPCG(1, 2))
	l := make([]uint16, w*h)
	n := 2048
	for y := range h {
		row := make([]float64, w)
		for block := 0; block < w; block += n {
			f := make([]complex128, n)
			for k := 1; k < n/2; k++ {
				if enlarged && k > n/4 {
					break
				}
				a, p := 20/math.Sqrt(float64(k)), r.Float64()*2*math.Pi
				f[k] = complex(a*math.Cos(p), a*math.Sin(p))
			}
			fourier(f)
			for i := 0; i < n && block+i < w; i++ {
				row[block+i] = real(f[i])
			}
		}
		for x, v := range row {
			l[y*w+x] = uint16(min(940, max(64, 400+v)))
		}
	}
	return l
}

func TestAnEnlargedPictureIsSeen(t *testing.T) {
	real4k, _, ok := finest(drawn(3840, 400, false), 3840, 400)
	fake, _, ok2 := finest(drawn(3840, 400, true), 3840, 400)
	if !ok || !ok2 || real4k > .65 || fake < .85 {
		t.Fatal(real4k, ok, fake, ok2)
	}
	if _, _, ok := finest(make([]uint16, 3840*400), 3840, 400); ok {
		t.Fatal("a black frame says nothing")
	}
}

func TestTheLightOfAFrame(t *testing.T) {
	l := make([]uint16, 100000)
	for i := range l {
		l[i] = 64
	}
	for i := range 50 {
		l[i] = 723 // about 1000 nits
	}
	peak, mean := nitsOf(l)
	if peak < 950 || peak > 1050 || mean < .4 || mean > .6 {
		t.Fatal(peak, mean)
	}
	if got := numberAfter("max_content=812\nmax_average=143\n", "max_average="); got != 143 {
		t.Fatal(got)
	}
}
