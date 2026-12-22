//go:build cgo

package engine

import (
	"sync/atomic"
	"testing"
	"time"
)

// A thread that took a job and then found that its number is no longer allowed gives the job back: the allowed threads
// take it. (Before, it kept the job and slept, and the files ready for download waited for hours.)
func TestAThreadThatLostItsPlaceGivesTheJobBack(t *testing.T) {
	w := &Worker{q: make(chan tag, 10), queued: map[tag]bool{}, running: map[tag]bool{}, stop: make(chan struct{})}
	defer close(w.stop)
	job := tag{"noop", "x"}
	w.queued[job] = true
	w.q <- job
	var calls int32
	shrinking := func() int { // two places at first, one after the thread has taken the job
		if atomic.AddInt32(&calls, 1) <= 2 {
			return 2
		}
		return 1
	}
	go w.loop(1, w.q, shrinking)
	time.Sleep(300 * time.Millisecond) // the thread took the job and must have put it back
	go w.loop(0, w.q, func() int { return 1 })
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		w.mu.Lock()
		left := len(w.queued)
		w.mu.Unlock()
		if left == 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the job was never taken: a thread that lost its place kept it")
}
