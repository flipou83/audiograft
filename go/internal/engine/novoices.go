//go:build cgo

package engine

import (
	"github.com/flipou83/audiograft/internal/media"
)

// Two dubs of a film share their music and their noises, not their voices. In a film that talks all the time the voices
// win, and the comparison of the whole sound finds nothing. It is then done once more on what the voices are not in: they
// are put in the middle, so the difference between the left and the right holds nearly none of them; and with a middle
// speaker of its own (5.1), the left and the right already are the music.
//
// The proof asked for is the same as for the whole sound (see measureWith): a clear match at enough places, all along the
// film, all with the same delay.

// noVoices gives the filters that take the voices out of a sound with so many channels: "sides" (what the left and the
// right do not share) works between any two of them, "fronts" only between two sounds with a middle speaker.
func noVoices(channels int) (sides, fronts string) {
	switch {
	case channels >= 6: // FL FR FC LFE, then the ones behind: a stereo mix folds them into its two sides
		return "pan=mono|c0=0.5*c0-0.5*c1+0.35*c4-0.35*c5,", "pan=mono|c0=0.4*c0+0.4*c1+0.1*c4+0.1*c5,"
	case channels == 5:
		return "pan=mono|c0=0.5*c0-0.5*c1+0.35*c3-0.35*c4,", "pan=mono|c0=0.4*c0+0.4*c1+0.1*c3+0.1*c4,"
	case channels >= 3:
		return "pan=mono|c0=0.5*c0-0.5*c1,", "pan=mono|c0=0.5*c0+0.5*c1,"
	case channels == 2:
		return "pan=mono|c0=0.5*c0-0.5*c1,", ""
	}
	return "", ""
}

func withoutVoices(base, donor soundOf, o MeasureOpts) SyncResult {
	count := func(s soundOf) int {
		mi, err := media.Probe(s.path, media.Options{})
		if err != nil || s.ord >= len(mi.Audio) {
			return 0
		}
		return mi.Audio[s.ord].Channels
	}
	as, af := noVoices(count(base))
	bs, bf := noVoices(count(donor))
	var last SyncResult
	for _, way := range []struct{ name, a, b string }{{"fronts", af, bf}, {"sides", as, bs}} {
		if way.a == "" || way.b == "" {
			continue
		}
		s := &Syncer{Decode: func(path string, ord int, start, dur float64) []float32 {
			f := way.b
			if path == base.path && ord == base.ord {
				f = way.a
			}
			return ffDecode(path, ord, start, dur, f)
		}}
		last = s.Measure(base.path, base.ord, donor.path, donor.ord, base.dur, donor.dur, o)
		if last.OK {
			last.NoVoices = way.name
			return last
		}
		if last.OtherCut {
			return last
		}
	}
	return last
}
