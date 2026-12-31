package media

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/cmplx"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
)

// TruePicture is what the picture itself says of a 4K file, whatever its name says.
//
// Drop: how fast the finest details fade around half of what 4K can show (in powers of ten). Something finer than 1080p
// can hold exists in a real 4K (about 0.45); in a 1080p that was enlarged there is a cliff (about 1).
// Peak and Average: the brightest frame of those looked at, and the brightest average, in nits (HDR only).
// MaxCLL and MaxFALL: the same, as written in the file by those who made it (0 = not written).
type TruePicture struct {
	Drop    float64 `json:"drop"`
	Curve   float64 `json:"curve"` // Drop less the fading just before: well under 0 = enlarged with a soft filter
	Frames  int     `json:"frames"`
	Peak    float64 `json:"peak,omitempty"`
	Average float64 `json:"average,omitempty"`
	MaxCLL  float64 `json:"max_cll,omitempty"`
	MaxFALL float64 `json:"max_fall,omitempty"`
}

const (
	trueMoments = 24
	trueWindow  = 1024
)

// LookAtPicture decodes a few single frames all along the film (about ten seconds of work, at the lowest priority).
func LookAtPicture(ctx context.Context, path string, v *Video, duration float64) (*TruePicture, error) {
	if v == nil || v.Width < 3000 || v.Height < 1000 || duration < 60 {
		return nil, fmt.Errorf("not a 4K film")
	}
	var trouble error
	p := &TruePicture{}
	pq := v.Transfer == "smpte2084"
	var drops, curves []float64
	for i := range trueMoments {
		luma, err := oneFrame(ctx, path, duration*(float64(i)+1)/(trueMoments+1), v.Width*v.Height)
		if err != nil {
			trouble = err
			continue
		}
		if pq {
			peak, mean := nitsOf(luma)
			p.Peak, p.Average = max(p.Peak, peak), max(p.Average, mean)
		}
		if d, c, ok := finest(luma, v.Width, v.Height); ok {
			drops, curves = append(drops, d), append(curves, c)
		}
	}
	if len(drops) < trueMoments/4 {
		if trouble == nil {
			trouble = fmt.Errorf("too dark or too blurred")
		}
		return nil, trouble
	}
	p.Frames, p.Drop, p.Curve = len(drops), middle(drops), middle(curves)
	if pq {
		p.MaxCLL, p.MaxFALL = lightLevel(ctx, path)
		p.Peak, p.Average = math.Round(p.Peak), math.Round(p.Average)
	}
	return p, nil
}

func middle(l []float64) float64 {
	slices.Sort(l)
	return math.Round(l[len(l)/2]*100) / 100
}

// oneFrame is the luma of the key frame near a moment, in 10 bits.
func oneFrame(ctx context.Context, path string, at float64, size int) ([]uint16, error) {
	c, cancel := context.WithTimeout(ctx, 4*time.Minute) // (the processor is often full, and this comes last)
	defer cancel()
	out, err := exec.CommandContext(c, "nice", "-n", "19", Exe("ffmpeg"), "-threads", "2", "-v", "error", "-nostdin",
		"-export_side_data", "film_grain", // the grain an AV1 adds when it is played is not a detail of the film
		"-noaccurate_seek", "-ss", strconv.FormatFloat(at, 'f', 2, 64), "-i", path, "-map", "0:v:0", "-frames:v", "1",
		"-vf", "extractplanes=y", "-f", "rawvideo", "-").Output()
	if c.Err() != nil {
		return nil, fmt.Errorf("too slow")
	}
	if err != nil {
		var e *exec.ExitError
		if errors.As(err, &e) {
			line, _, _ := strings.Cut(strings.TrimSpace(string(e.Stderr)), "\n")
			return nil, fmt.Errorf("%v: %s", err, line)
		}
		return nil, err
	}
	l := make([]uint16, size)
	switch len(out) {
	case 2 * size:
		for i := range l {
			l[i] = binary.LittleEndian.Uint16(out[2*i:])
		}
	case size:
		for i := range l {
			l[i] = uint16(out[i]) << 2
		}
	default:
		return nil, fmt.Errorf("%d bytes for a frame of %d", len(out), size)
	}
	return l, nil
}

// finest measures one frame on its most detailed tenth: a sky or a blurred background says nothing.
func finest(luma []uint16, w, h int) (drop, curve float64, ok bool) {
	const n = trueWindow
	type line struct {
		power  [n / 2]float64
		detail float64
	}
	var lines []*line
	buf := make([]complex128, n)
	window := make([]float64, n)
	for i := range window {
		window[i] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/(n-1))
	}
	band := func(p *[n / 2]float64, lo, hi float64) (s float64) {
		a, b := int(lo*n/2), int(hi*n/2)
		for _, x := range p[a:b] {
			s += x
		}
		return s / float64(b-a)
	}
	for y := h / 4; y < h*3/4; y += 4 {
		for x := 0; x+n <= w; x += n / 2 {
			row, mean := luma[y*w+x:y*w+x+n], 0.0
			for _, v := range row {
				mean += float64(v)
			}
			mean /= n
			for i, v := range row {
				buf[i] = complex((float64(v)-mean)*window[i], 0)
			}
			fourier(buf)
			l := &line{}
			for i := range l.power {
				a := cmplx.Abs(buf[i])
				l.power[i] = a * a
			}
			l.detail = band(&l.power, .25, .45)
			lines = append(lines, l)
		}
	}
	slices.SortFunc(lines, func(a, b *line) int {
		if a.detail > b.detail {
			return -1
		} else if a.detail < b.detail {
			return 1
		}
		return 0
	})
	var sum [n / 2]float64
	for _, l := range lines[:len(lines)/10] {
		for i, x := range l.power {
			sum[i] += x
		}
	}
	level := func(lo, hi float64) float64 {
		return math.Log10(band(&sum, lo, hi)/float64(len(lines)/10) + 1e-9)
	}
	before, under, over := level(.28, .36), level(.40, .48), level(.54, .62)
	return under - over, (under - over) - (before - under), under > 4 // (less: a black or blurred frame)
}

func fourier(a []complex128) {
	n := len(a)
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		if j ^= bit; i < j {
			a[i], a[j] = a[j], a[i]
		}
	}
	for l := 2; l <= n; l <<= 1 {
		step := cmplx.Rect(1, -2*math.Pi/float64(l))
		for i := 0; i < n; i += l {
			w := complex(1, 0)
			for k := range l / 2 {
				u, v := a[i+k], a[i+k+l/2]*w
				a[i+k], a[i+k+l/2] = u+v, u-v
				w *= step
			}
		}
	}
}

// nits: the light that a 10-bit luma asks for (SMPTE ST 2084, limited range).
var nits = func() (t [1024]float64) {
	const m1, m2, c1, c2, c3 = 2610.0 / 16384, 2523.0 / 32, 3424.0 / 4096, 2413.0 / 128, 2392.0 / 128
	for i := range t {
		e := math.Pow(min(1, max(0, (float64(i)-64)/876)), 1/m2)
		t[i] = 10000 * math.Pow(max(0, e-c1)/(c2-c3*e), 1/m1)
	}
	return t
}()

// nitsOf: the brightest hundredth of a percent of a frame, and its average.
func nitsOf(luma []uint16) (peak, mean float64) {
	var count [1024]int
	for _, v := range luma {
		count[min(1023, v)]++
	}
	left := len(luma) / 10000
	for i := 1023; i >= 0; i-- {
		mean += nits[i] * float64(count[i])
		if left >= 0 {
			if left -= count[i]; left < 0 {
				peak = nits[i]
			}
		}
	}
	return peak, mean / float64(len(luma))
}

// lightLevel reads what the makers wrote about the light of the film.
func lightLevel(ctx context.Context, path string) (cll, fall float64) {
	c, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	out, err := exec.CommandContext(c, Exe("ffprobe"), "-v", "error", "-select_streams", "v:0", "-read_intervals", "%+#1", "-show_entries", "frame_side_data=max_content,max_average", "-of", "default=nw=1", path).Output()
	if err != nil {
		return 0, 0
	}
	return numberAfter(string(out), "max_content="), numberAfter(string(out), "max_average=")
}

func numberAfter(s, key string) float64 {
	_, s, found := strings.Cut(s, key)
	if !found {
		return 0
	}
	s, _, _ = strings.Cut(s, "\n")
	x, _ := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return x
}
