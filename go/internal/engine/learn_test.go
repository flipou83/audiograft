//go:build cgo

package engine

import (
	"fmt"
	"math"
	"math/rand"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/clients"
)

func TestFirstLimits(t *testing.T) {
	var l Learned
	for s, want := range firstPatience {
		if h, n := l.patience(s); h != want || n != 0 {
			t.Errorf("%s: %g", s, h)
		}
	}
	if h, _ := l.slowLimit(); h != 72 {
		t.Error(h)
	}
	if n, _ := l.tries(); n != 3 {
		t.Error(n)
	}
}

// Worlds where the torrents behave differently: the limit must find its place by itself, although it stops most of the
// torrents before one can know whether they would have come back.
func TestThePatienceIsLearned(t *testing.T) {
	for _, x := range []struct {
		say      string
		back     func(r *rand.Rand) float64 // hours before it starts again; +Inf = never
		from, to float64
	}{
		{"they never come back", func(*rand.Rand) float64 { return math.Inf(1) }, 0.5, 1},
		{"they come back within the hour or never", func(r *rand.Rand) float64 {
			if r.Float64() < .5 {
				return r.Float64()
			}
			return math.Inf(1)
		}, 0.5, 1.5},
		{"their peers come back in the evening", func(r *rand.Rand) float64 {
			if r.Float64() < .7 {
				return 2 + 8*r.Float64()
			}
			return math.Inf(1)
		}, 6, 12},
	} {
		for seed := int64(1); seed <= 5; seed++ {
			r := rand.New(rand.NewSource(seed))
			var l Learned
			for i := range 400 {
				limit, _ := l.patience("start")
				if curious(fmt.Sprint(seed, "-", i)) {
					limit = max(limit, learnHorizon)
				}
				if b := x.back(r); b <= limit {
					l.silence("start", b, true)
				} else {
					l.silence("start", limit, false)
				}
			}
			if h, n := l.patience("start"); h < x.from || h > x.to || n != learnKeep {
				t.Errorf("%s (%d): %g h", x.say, seed, h)
			}
		}
	}
}

func TestTheOtherLimitsAreLearned(t *testing.T) {
	fast, slow := Learned{}, Learned{}
	for range 60 {
		fast.Took, fast.Swapped = append(fast.Took, 0.4), append(fast.Swapped, true)
		slow.Took, slow.Swapped = append(slow.Took, 9), append(slow.Swapped, false)
	}
	a, _ := fast.slowLimit()
	b, _ := slow.slowLimit()
	if a > 20 || b < 200 { // another version is quick to find here, and never found there
		t.Error(a, b)
	}
	var helps, never Learned
	for range 40 {
		for n := 1; n <= 6; n++ {
			helps.askedAgain(n, false)
			helps.askedAgain(n, true)
			never.askedAgain(n, false)
		}
	}
	h, _ := helps.tries()
	v, _ := never.tries()
	if h < 6 || v != 1 {
		t.Error(h, v)
	}
	p := pull{owner: map[string]any{"hasFile": true}}
	none := suits(torrentSeen{Torrent: clients.Torrent{Available: .4}}, p, 0)
	full := suits(torrentSeen{Torrent: clients.Torrent{Available: 3, Seeds: 2}}, p, 0)
	rare := suits(torrentSeen{Torrent: clients.Torrent{Available: 3, Seeds: 2}}, p, 4)
	if !(none < 1 && full > 1 && rare > full) {
		t.Error(none, full, rare)
	}
	if s := fast.text(); !strings.Contains(s, "60 seen") || !strings.Contains(s, "0.4 h") {
		t.Error(s)
	}
}
