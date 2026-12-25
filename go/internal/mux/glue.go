package mux

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"

	"github.com/flipou83/audiograft/internal/media"
)

// A sound that is in step with the picture except for a few jumps (a logo, a reel, a scene more or less) is put together
// again out of its own packets, without encoding anything: what is too much is left out, and what is missing is replaced by
// silent packets TAKEN FROM THE SAME TRACK. So the time stamps have no hole and the format never changes in the middle:
// for a player or an amplifier it is an ordinary sound track.

// Stretch: from From to To (seconds of the picture), the sound is the one of the track Off seconds later.
type Stretch struct {
	From float64 `json:"from"`
	To   float64 `json:"to"`
	Off  float64 `json:"off"`
}

// ErrNoSilence: the track has no silent moment to fill a hole with.
var ErrNoSilence = errors.New("this sound has no silent moment to fill the hole with")

const quietEnough = -55 // dB below the loudest sound there can be

// Glue writes in out the given tracks (mkvmerge's numbers) of src, put together again as the stretches say. The answer is
// how far (seconds) the farthest stretch is from its exact place: at most half a packet.
func Glue(ctx context.Context, src string, ids []int, st []Stretch, out string) (worst float64, failed error) {
	var parts []string
	defer func() {
		for _, p := range parts {
			_ = os.Remove(p)
		}
		if failed != nil {
			_ = os.Remove(out)
		}
	}()
	args := []string{"-q", "-o", out}
	for n, id := range ids {
		plain, glued := fmt.Sprintf("%s.%d.plain", out, n), fmt.Sprintf("%s.%d.part", out, n)
		parts = append(parts, plain, glued)
		if err := plainTrack(ctx, src, id, plain); err != nil {
			return 0, err
		}
		t, err := readTrack(plain)
		if err != nil {
			return 0, err
		}
		order, start, far, err := t.order(st, func() ([]int, error) { return t.silence(ctx) })
		if err != nil {
			return 0, err
		}
		worst = math.Max(worst, far)
		if err := t.write(glued, order, start); err != nil {
			return 0, err
		}
		args = append(args, "--no-chapters", "--no-global-tags", "--no-track-tags", glued)
	}
	if b, err := exec.CommandContext(ctx, media.Exe("mkvmerge"), args...).CombinedOutput(); err != nil {
		return 0, fmt.Errorf("%w: %s", ErrMux, trunc(string(b), 200))
	}
	return worst, nil
}

// order lists the packets of the new track, says when the first one is heard, and how far the farthest stretch is from its
// exact place. Each stretch is placed on its own: the small differences do not add up.
func (t *soundTrack) order(st []Stretch, silence func() ([]int, error)) (order []int, start, worst float64, err error) {
	from := func(donor float64) int { // the first packet at or after this time where a decoder can begin
		for i, p := range t.packets {
			if p.start && p.time >= donor-t.dur/2 {
				return i
			}
		}
		return len(t.packets)
	}
	var quiet []int
	next := 0 // the next packet of the stretch under way
	now := func() float64 { return start + float64(len(order))*t.dur }
	play := func(until float64) {
		for ; next < len(t.packets) && now()+t.dur/2 <= until; next++ {
			order = append(order, next)
		}
	}
	for k, s := range st {
		i := from(s.From + s.Off)
		if i == len(t.packets) {
			return nil, 0, 0, fmt.Errorf("%w: the sound ends before %.0f s", errPackets, s.From)
		}
		at := t.packets[i].time - s.Off // where this packet belongs
		if k == 0 {
			start = math.Max(0, at)
		} else {
			if s.Off > st[k-1].Off { // the track holds something more: what it plays there covers the moment before the cut
				play(at)
			} else {
				play(st[k-1].To)
			}
			if quiet == nil && now()+t.dur/2 <= at {
				if quiet, err = silence(); err != nil {
					return nil, 0, 0, err
				}
			}
			for n := 0; now()+t.dur/2 <= at; n++ {
				order = append(order, quiet[n%len(quiet)])
			}
		}
		worst = math.Max(worst, math.Abs(now()-at))
		next = i
		if k == len(st)-1 {
			play(s.To)
		}
	}
	return order, start, worst, nil
}

// silence finds packets of the track that can be played over and over to make silence: one packet in the middle of a silent
// moment, or, for the formats that a decoder can only join at some places, all those between two such places.
func (t *soundTrack) silence(ctx context.Context) ([]int, error) {
	const rate = 8000
	pcm, err := exec.CommandContext(ctx, media.Exe("ffmpeg"), "-v", "error", "-nostdin", "-i", t.path, "-map", "0:a:0", "-ac", "1", "-ar", fmt.Sprint(rate), "-f", "s16le", "-").Output()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errPackets, err)
	}
	level := make([]float64, len(t.packets)) // energy of each packet
	for i := range level {
		a := int((t.packets[i].time - t.packets[0].time) * rate)
		b := a + max(1, int(math.Ceil(t.dur*rate)))
		if b*2 > len(pcm) {
			level[i] = 1
			continue
		}
		r, sum := bytes.NewReader(pcm[a*2:b*2]), 0.0
		s := make([]int16, b-a)
		_ = binary.Read(r, binary.LittleEndian, s)
		for _, v := range s {
			sum += float64(v) * float64(v) / (32768 * 32768)
		}
		level[i] = sum / float64(len(s))
	}
	loudest := func(a, b int) (m float64) { // among the packets a to b, their neighbours included (a codec spreads a little)
		for i := a - 2; i <= b+2; i++ {
			if i < 0 || i >= len(level) {
				return 1
			}
			m = math.Max(m, level[i])
		}
		return m
	}
	best, a, b := 1.0, 0, 0
	for i := 0; i < len(t.packets); i++ {
		if !t.packets[i].start {
			continue
		}
		j := i + 1
		for j < len(t.packets) && !t.packets[j].start {
			j++
		}
		if j < len(t.packets) {
			if l := loudest(i, j-1); l < best {
				best, a, b = l, i, j
			}
		}
	}
	if best > math.Pow(10, quietEnough/10.0) {
		return nil, ErrNoSilence
	}
	var out []int
	for i := a; i < b; i++ {
		out = append(out, i)
	}
	return out, nil
}
