//go:build cgo

package web

import (
	"testing"
	"time"
)

// The bars of the History: as many as announced, one after the other, and together they hold the present moment.
func TestTheBarsOfTheHistoryHoldNow(t *testing.T) {
	for _, tz := range []int{0, 300, -540} { // Greenwich, Montréal, Tokyo
		now := time.Date(2026, 3, 1, 2, 30, 0, 0, time.UTC)
		back := time.Duration(tz) * time.Minute
		for period, n := range map[string]int{"hour": 12, "day": 8, "week": 7, "month": 10, "all": 12} {
			at := barsOf(period, now.Add(-back), back)
			if len(at) != n+1 {
				t.Fatalf("%s: %d moments, want %d", period, len(at), n+1)
			}
			for i := 1; i < len(at); i++ {
				if !at[i].After(at[i-1]) {
					t.Errorf("%s: part %d is not after the one before", period, i)
				}
			}
			if at[0].After(now) || at[n].Before(now) {
				t.Errorf("%s (%d): %v .. %v does not hold %v", period, tz, at[0], at[n], now)
			}
		}
	}
}
