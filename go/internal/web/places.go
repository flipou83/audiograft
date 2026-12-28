//go:build cgo

package web

import (
	"slices"
	"sync"
	"time"
)

// places gives each film under way a place in the list of the activity, in the order they came, and never moves it: not when
// it goes on to its next step, nor when it is missing from an answer or two between two steps.
type places struct {
	mu   sync.Mutex
	last int
	at   map[string]*place
}

type place struct {
	n    int
	seen time.Time
}

const placeKept = 10 * time.Minute // how long the place of a film that is no longer there is kept

// of returns the places of these keys. Those that are new come after all the others, in the order given.
func (p *places) of(keys []string, now time.Time) map[string]int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.at == nil {
		p.at = map[string]*place{}
	}
	out := make(map[string]int, len(keys))
	for _, k := range keys {
		x := p.at[k]
		if x == nil {
			p.last++
			x = &place{n: p.last}
			p.at[k] = x
		}
		x.seen = now
		out[k] = x.n
	}
	for k, x := range p.at {
		if now.Sub(x.seen) > placeKept {
			delete(p.at, k)
		}
	}
	return out
}

// inPlace puts the rows in the order of their places.
func inPlace[T any](p *places, rows []T, key func(T) string, now time.Time) {
	keys := make([]string, len(rows))
	for i, r := range rows {
		keys[i] = key(r)
	}
	at := p.of(keys, now)
	slices.SortStableFunc(rows, func(a, b T) int { return at[key(a)] - at[key(b)] })
}
