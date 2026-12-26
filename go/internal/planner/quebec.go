package planner

import (
	"sort"

	"github.com/flipou83/audiograft/internal/media"
)

// quebec applies the rule "only the Québec voices (VFQ) when they exist": as soon as one of the versions put together
// has them, the other French tracks are left out, even the better sounding ones. Off, it changes nothing.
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
				if k := (bk{ClassRank[t.Cls], t.Bitrate}); k.gt(best) {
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
