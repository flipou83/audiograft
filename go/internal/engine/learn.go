//go:build cgo

package engine

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/flipou83/audiograft/internal/config"
)

// The patience with the torrents is learned, not fixed. What happened to the torrents of this very server says how long
// it is worth waiting:
//
//   - a silence: after how many hours do the torrents that start again do so? Audiograft waits as long as one chance in
//     ten is left. Three stages are kept apart: the list of files, the beginning, the end (nearly there);
//   - a slow one: how long does a download that works take here, and how often is another version found? It is only worth
//     changing when what is left would take much longer than that;
//   - an error: how often does starting again help, the first time, the second...?
//
// As long as little is known, the answers lean on reasonable first values, which weigh less and less. So that it does not
// only confirm what it believes, one torrent in five is left alone for half a day, to see whether it would have come back.
// Then each torrent is looked at for what it is: a complete copy among its peers or not, a rare film or not.

const (
	learnWeight = 6.0 // the first values count as much as six torrents
	learnKeep   = 200 // torrents remembered per stage
	learnChance = 0.1 // of coming back: below, it is not worth waiting
	minSilence  = 0.25
)

// Learned is what was observed.
type Learned struct {
	Silences map[string][]silence `json:"silences"` // by stage
	Took     []float64            `json:"took"`     // hours, for the torrents that finished
	Again    []again              `json:"again"`    // starts after an error: asked and helped, by attempt
	Swaps    map[string]float64   `json:"swaps"`    // films of which another version is awaited, since when
	Swapped  []bool               `json:"swapped"`  // did another version arrive?
}

type silence struct {
	H    float64 `json:"h"`
	Back bool    `json:"b"` // it started again after that long; otherwise it was stopped then
}

type again struct {
	Asked  int `json:"asked"`
	Helped int `json:"helped"`
}

func keepLast[T any](l []T) []T { return l[max(0, len(l)-learnKeep):] }

func (l *Learned) silence(stage string, hours float64, back bool) {
	if hours < minSilence {
		return
	}
	if l.Silences == nil {
		l.Silences = map[string][]silence{}
	}
	l.Silences[stage] = keepLast(append(l.Silences[stage], silence{math.Round(hours*100) / 100, back}))
}

var firstPatience = map[string]float64{"list": 1, "start": 2, "end": 6}

var hoursGrid = []float64{0.5, 0.75, 1, 1.5, 2, 3, 4, 6, 8, 12, 18, 24, 36, 48}

const learnHorizon = 12.0 // hours: a torrent that would come back later than that is not worth it

// backChance is, among the torrents silent for t hours, the share that starts again in the hours that follow. Those that
// were stopped before one could know count for the time they were watched (Kaplan and Meier's way of counting).
func backChance(l []silence, t float64) (chance, seen float64) {
	still := 1.0
	for _, s := range l {
		if s.H > t {
			seen++
		}
	}
	for i, s := range l {
		if !s.Back || s.H <= t || s.H > t+learnHorizon {
			continue
		}
		watched, same := 0.0, 0.0
		first := true
		for j, o := range l {
			if o.H >= s.H {
				watched++
			}
			if o.Back && o.H == s.H {
				same++
				first = first && j >= i
			}
		}
		if first {
			still *= 1 - same/watched
		}
	}
	return 1 - still, seen
}

// patience is how many hours of silence are worth waiting for at this stage: the first after which less than one torrent
// in ten would still start again.
func (l *Learned) patience(stage string) (hours float64, seen int) {
	first, all := firstPatience[stage], l.Silences[stage]
	for _, t := range hoursGrid {
		chance, n := backChance(all, t)
		prior := min(0.9, learnChance*first/t)
		if (chance*n+learnWeight*prior)/(n+learnWeight) <= learnChance+1e-9 {
			return t, len(all)
		}
	}
	return hoursGrid[len(hoursGrid)-1], len(all)
}

func middle(l []float64) float64 {
	if len(l) == 0 {
		return 0
	}
	s := slices.Sorted(slices.Values(l))
	return s[len(s)/2]
}

// swapChance is how often another version arrives after a torrent was blocked.
func (l *Learned) swapChance() float64 {
	n := 0
	for _, ok := range l.Swapped {
		if ok {
			n++
		}
	}
	return (float64(n) + learnWeight*0.6) / (float64(len(l.Swapped)) + learnWeight)
}

// slowLimit is how many hours may be left before another version is worth it.
func (l *Learned) slowLimit() (hours float64, seen int) {
	const first = 72.0
	seen = len(l.Took)
	mine := 3 * max(0.5, middle(l.Took)) / l.swapChance() * 4 // finding, waiting and downloading another one, with a margin
	n := float64(seen)
	return min(336, max(6, (first*learnWeight+mine*n)/(learnWeight+n))), seen
}

// tries is how many times a torrent stopped on an error is started again.
func (l *Learned) tries() (n, seen int) {
	first := []float64{.5, .25, .15, .05, .03, .02, .01, .01}
	for i, p := range first {
		var a again
		if i < len(l.Again) {
			a = l.Again[i]
		}
		seen += a.Asked
		if (float64(a.Helped)+learnWeight*p)/(float64(a.Asked)+learnWeight) < learnChance {
			return max(1, i), seen
		}
	}
	return len(first), seen
}

func (l *Learned) askedAgain(n int, helped bool) {
	for len(l.Again) < n {
		l.Again = append(l.Again, again{})
	}
	if helped {
		l.Again[n-1].Helped++
	} else {
		l.Again[n-1].Asked++
	}
}

// curious: one torrent in five is left alone for longer, always the same ones.
func curious(download string) bool {
	h := 0
	for _, r := range strings.ToLower(download) {
		h = (h*31 + int(r)) % 1000003
	}
	return h%5 == 0
}

// suits adapts the patience to one torrent: what its peers have, and how rare the film is.
func suits(t torrentSeen, p pull, blockedBefore int) float64 {
	k := 1.0
	switch {
	case t.Seeds > 0 || t.Available >= 1:
		k *= 1.5 // somebody there has all of it
	case t.Available >= 0 && t.Swarm == 0:
		k *= 0.6 // nobody known has all of it: it cannot finish
	}
	if !p.replaces() {
		k *= 1.25 // there is no file yet
	}
	return k * min(3, 1+0.4*float64(blockedBefore)) // the other versions were no better: this one deserves more time
}

// Limit is one learned value, for the page and the journal.
type Limit struct {
	Name  string  `json:"name"`
	Value float64 `json:"value"`
	Unit  string  `json:"unit"`
	Seen  int     `json:"seen"`
}

// limits are the values in force.
func (l *Learned) limits() (out []Limit) {
	for _, s := range [][2]string{{"list", "Waiting for the list of files"}, {"start", "Silence of a torrent under way"}, {"end", "Silence of a torrent nearly finished"}} {
		h, n := l.patience(s[0])
		out = append(out, Limit{s[1], h, "h", n})
	}
	h, n := l.slowLimit()
	out = append(out, Limit{"Time left accepted for a slow torrent", math.Round(h), "h", n})
	t, n := l.tries()
	return append(out, Limit{"New starts after an error", float64(t), "", n})
}

func adapts(cfg config.Map) bool { return config.At(cfg, "queue.adapt") != false }

// LimitsText is their line in the journal.
func (l *Learned) text() string {
	var s []string
	for _, x := range l.limits() {
		s = append(s, fmt.Sprintf("%s: %g%s (%d seen)", x.Name, x.Value, x.Unit, x.Seen))
	}
	return fmt.Sprintf("  learned limits: %s; a download takes %.1f h; another version arrives %.0f %% of the time\n", strings.Join(s, " · "), middle(l.Took), 100*l.swapChance())
}
