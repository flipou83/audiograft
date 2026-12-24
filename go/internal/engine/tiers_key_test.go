//go:build cgo

package engine

import "testing"

// Two episodes of one season ask the same question: they must share the kept answer.
func TestTierKeyIsSharedByEpisodes(t *testing.T) {
	a, b := 2, 2
	first := tierKey(Item{SeriesID: 7, Season: &a}, "Show MULTI S02")
	second := tierKey(Item{SeriesID: 7, Season: &b}, "Show MULTI S02")
	if first != second {
		t.Fatalf("%q and %q", first, second)
	}
}
