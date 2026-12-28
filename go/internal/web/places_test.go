//go:build cgo

package web

import (
	"slices"
	"testing"
	"time"
)

func TestAFilmKeepsItsPlace(t *testing.T) {
	var p places
	now := time.Now()
	show := func(after time.Duration, l ...string) []string {
		now = now.Add(after)
		inPlace(&p, l, func(s string) string { return s }, now)
		return l
	}
	same := func(got []string, want ...string) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Errorf("%v, not %v", got, want)
		}
	}
	same(show(0, "a", "b", "c"), "a", "b", "c")
	same(show(3*time.Second, "c", "a", "b"), "a", "b", "c")           // the server gives them in another order
	same(show(3*time.Second, "d", "c", "a"), "a", "c", "d")           // b is between two steps, d is new
	same(show(3*time.Second, "b", "d", "c", "a"), "a", "b", "c", "d") // b finds its place again
	same(show(3*time.Hour, "d", "b", "a"), "a", "b", "d")             // nobody looked at the page for hours
	same(show(3*time.Hour, "c", "b", "a", "d"), "a", "b", "d", "c")   // c is back for another round: it is new
}
