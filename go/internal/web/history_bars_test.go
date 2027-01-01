package web

import (
	"testing"
	"time"
)

// The columns of the History: as many as asked, all of the same length, at round hours on the wall of the reader, and the
// last one holds the present moment.
func TestTheColumnsOfTheHistory(t *testing.T) {
	for _, tz := range []int{0, 300, -540, -330} { // Greenwich, Montréal, Tokyo, Mumbai
		now := time.Date(2026, 3, 1, 2, 37, 0, 0, time.UTC)
		back := time.Duration(tz) * time.Minute
		for _, step := range []int{15, 30, 60, 180, 480, 1440, 10080} {
			d := time.Duration(step) * time.Minute
			at := barsOf(step, 100, time.Time{}, now.Add(-back), back)
			if len(at) != 101 || at[99].After(now) || !at[100].After(now) {
				t.Fatalf("%d min (%d): %d moments, the last ones %v %v", step, tz, len(at), at[len(at)-2], at[len(at)-1])
			}
			for i, x := range at {
				wall := x.Add(-back)
				if i > 0 && x.Sub(at[i-1]) != d {
					t.Fatal(step, "column", i, "has another length")
				}
				if step <= 1440 && (wall.Hour()*60+wall.Minute())%step != 0 || step == 10080 && (wall.Weekday() != time.Monday || wall.Hour() != 0) {
					t.Fatalf("%d min (%d): a column begins at %v", step, tz, wall)
				}
			}
		}
		if at := barsOf(60, 1000, now.Add(-100*time.Hour), now.Add(-back), back); len(at) != 102 || at[0].After(now.Add(-100*time.Hour)) {
			t.Error("nothing before the first film:", len(at), at[0])
		}
		if at := barsOf(1440, 1000, now.Add(-50*time.Hour), now.Add(-back), back); len(at) != barsAtLeast+1 {
			t.Error("a page is full even on the first days:", len(at))
		}
	}
}
