//go:build cgo

package engine

import (
	"math"
	"os/exec"
	"strconv"

	"github.com/flipou83/audiograft/internal/media"
)

// When two versions hold no sound in common, only their length used to say that they are the same episode, and the
// episodes of a series often last the same. The pictures are then compared too: a few moments, in very small and gray.

const (
	thumbW, thumbH = 32, 18
	lookAround     = 3.0  // seconds searched around the same moment of the other version
	alike          = 0.85 // correlation of two pictures of the same moment
)

func thumbs(path string, start, secs float64, fps string) [][]float64 {
	return thumbsOf(path, "", start, secs, fps)
}

// thumbsOf is thumbs for a part of the picture only (area: a filter of ffmpeg, "" = all of it).
func thumbsOf(path, area string, start, secs float64, fps string) [][]float64 {
	args := []string{"-v", "error", "-nostdin", "-ss", strconv.FormatFloat(max(0, start), 'f', 2, 64), "-t", strconv.FormatFloat(secs, 'f', 2, 64),
		"-i", path, "-map", "0:v:0", "-vf", "fps=" + fps + "," + area + "scale=32:18:flags=area,format=gray", "-f", "rawvideo", "-"}
	out, err := exec.Command(media.Exe("ffmpeg"), args...).Output()
	if err != nil {
		return nil
	}
	var l [][]float64
	for i := 0; i+thumbW*thumbH <= len(out); i += thumbW * thumbH {
		p := make([]float64, thumbW*thumbH)
		mean := 0.0
		for k := range p {
			p[k] = float64(out[i+k])
			mean += p[k]
		}
		mean /= float64(len(p))
		sq := 0.0
		for k := range p {
			p[k] -= mean
			sq += p[k] * p[k]
		}
		if n := math.Sqrt(sq); n > 6*math.Sqrt(float64(len(p))) { // a plain or black picture says nothing
			for k := range p {
				p[k] /= n
			}
			l = append(l, p)
		}
	}
	return l
}

// sameLooks compares two versions at several moments: how many look alike, out of how many that could be compared.
func sameLooks(a, b string, durA, durB float64) (same, seen int) {
	for i := 0; i < 10; i++ {
		f := 0.08 + 0.84*float64(i)/9
		one := thumbs(a, durA*f, 0.5, "4")
		if len(one) == 0 {
			continue
		}
		many := thumbs(b, durB*f-lookAround, 2*lookAround+0.5, "6")
		if len(many) == 0 {
			continue
		}
		seen++
		best := 0.0
		for _, m := range many {
			s := 0.0
			for k := range m {
				s += m[k] * one[0][k]
			}
			best = max(best, s)
		}
		if best >= alike {
			same++
		}
	}
	return same, seen
}
