package planner

import (
	"slices"
	"sort"

	"github.com/flipou83/audiograft/internal/media"
)

// quebec applies the rule "only the Québec voices (VFQ) when they exist": as soon as one of the versions put together
// has them, the other French tracks are left out; only the best of them may stay, when it sounds better than the Québec
// ones (see betterFrench). Off, it changes nothing.
type quebec struct {
	on    bool
	views map[*Source]*Source // one copy per version: the planner compares tracks by their address
}

func newQuebec(p Prefs) quebec { return quebec{on: p.Audio.PreferVFQ, views: map[*Source]*Source{}} }

func filmVFQ(t *media.AudioTrack) bool { return t.IsVFQ() && !extra(t) }

// otherFrenchVoice: a French track of the film without the Québec mark. Commentaries and descriptions are another matter.
func otherFrenchVoice(t *media.AudioTrack) bool { return t.Lang == "fra" && !t.IsVFQ() && !extra(t) }

func (q quebec) in(tracks []media.AudioTrack) bool {
	for i := range tracks {
		if q.on && filmVFQ(&tracks[i]) && !Never[tracks[i].Cls] {
			return true
		}
	}
	return false
}

func (q quebec) among(v *Source, donors []*Source) bool {
	for _, d := range donors {
		if q.in(d.Tracks) {
			return true
		}
	}
	return q.in(v.Tracks)
}

// view is a version without its other French voices.
func (q quebec) view(s *Source) *Source {
	if v := q.views[s]; v != nil {
		return v
	}
	c := *s
	c.Tracks = nil
	for i := range s.Tracks {
		if !otherFrenchVoice(&s.Tracks[i]) {
			c.Tracks = append(c.Tracks, s.Tracks[i])
		}
	}
	q.views[s] = &c
	return &c
}

func (q quebec) only(donors []*Source) []*Source {
	out := make([]*Source, len(donors))
	for i, d := range donors {
		out[i] = q.view(d)
	}
	return out
}

// addVFQ keeps the best versions with the Québec voices, of each cut of the film, among the ones worth trying.
func addVFQ(pool map[string]bool, sources []*Source) {
	type sc struct {
		k  bk
		id string
		ed string
	}
	var l []sc
	for _, s := range sources {
		best := bk{-1}
		for i := range s.Tracks {
			if t := &s.Tracks[i]; filmVFQ(t) {
				if k := poolKey(t); k.gt(best) {
					best = k
				}
			}
		}
		if best[0] >= 0 {
			l = append(l, sc{best, s.ID, s.Video.Edition})
		}
	}
	sort.SliceStable(l, func(i, j int) bool { return l[i].k.gt(l[j].k) })
	taken := map[string]int{}
	for _, s := range l {
		if taken[s.ed]++; taken[s.ed] <= PoolPerWish {
			pool[s.id] = true
		}
	}
}

// sounds compares the format, then the channels: a few more kilobits do not make a better track.
func sounds(t *media.AudioTrack) bk { k := poolKey(t); return bk{k[0], k[1]} }

// betterFrench gives back the best other French track when it sounds better than the Québec voices. Only one that costs
// no download: from the version giving the picture, or from your file.
func (ch *chooser) betterFrench(V *Source, m *mix) {
	if !m.vfq || !ch.p.Audio.KeepBetterVFF {
		return
	}
	have, found := bk{-1}, false
	for _, pr := range m.tracks {
		if filmVFQ(pr.T) {
			if k := sounds(pr.T); !found || k.gt(have) {
				have, found = k, true
			}
		} else if otherFrenchVoice(pr.T) {
			return
		}
	}
	if !found {
		return
	}
	from := []*Source{V}
	if V != ch.current && !ch.o.CurrentAside && (!ch.o.CurrentBad || ch.o.SoundOK) && ch.curEd == V.Video.Edition {
		from = append(from, ch.current)
	}
	var best Pair
	for _, s := range from {
		for i := range s.Tracks {
			t := &s.Tracks[i]
			if !otherFrenchVoice(t) || Never[t.Cls] || ch.rm[t.Cls] || ch.rm[t.Codec] {
				continue
			}
			if k := sounds(t); k.gt(have) {
				best, have = Pair{s, t}, k
			}
		}
	}
	if best.T == nil {
		return
	}
	m.tracks = append(m.tracks, best)
	if best.Src != V {
		m.used[best.Src.ID] = true
		return
	}
	m.dropped = slices.DeleteFunc(slices.Clone(m.dropped), func(o int) bool { return o == best.T.Ordinal })
}

// first puts the Québec voices before the other French ones; the other tracks do not move.
func (q quebec) first(l []Pair) []Pair {
	if !q.on {
		return l
	}
	var at []int
	var fr []Pair
	for i, pr := range l {
		if pr.T.Lang == "fra" && !extra(pr.T) {
			at, fr = append(at, i), append(fr, pr)
		}
	}
	sort.SliceStable(fr, func(i, j int) bool { return filmVFQ(fr[i].T) && !filmVFQ(fr[j].T) })
	out := slices.Clone(l)
	for n, i := range at {
		out[i] = fr[n]
	}
	return out
}
