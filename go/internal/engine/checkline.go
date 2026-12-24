//go:build cgo

package engine

import (
	"fmt"
	"sync"
	"time"
)

// The full check decodes a whole film, one at a time: two together would each go half as fast. This is the line in front
// of it. The new files come first: the check of the library gives its place back when one of them arrives.
type checkLine struct {
	mu      sync.Mutex
	busy    bool
	holder  string  // title of the film being read
	started float64 // since when
	gpu     bool
	waiting []string // keys of the new files, in order
}

// maxCheckWait: past this time a new file has only its start and its end read, and takes its place. It is then read in
// full later, by the check of the library ("light" state), and replaced if something is wrong.
var maxCheckWait = 15 * time.Minute

func (l *checkLine) wanted() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.waiting) > 0
}

func (l *checkLine) try(title string, gpu bool) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.busy {
		return false
	}
	l.busy, l.holder, l.started, l.gpu = true, title, Now(), gpu
	return true
}

func (l *checkLine) free() {
	l.mu.Lock()
	l.busy, l.holder = false, ""
	l.mu.Unlock()
}

// enter waits for the turn of a new file; false = it waited long enough.
func (l *checkLine) enter(c *Ctx, key, title string, gpu bool) bool {
	l.mu.Lock()
	l.waiting = append(l.waiting, key)
	l.mu.Unlock()
	defer func() { // also when the work is cancelled meanwhile
		l.mu.Lock()
		for i, k := range l.waiting {
			if k == key {
				l.waiting = append(l.waiting[:i], l.waiting[i+1:]...)
				break
			}
		}
		l.mu.Unlock()
	}()
	t0 := time.Now()
	for {
		l.mu.Lock()
		before := 0
		for i, k := range l.waiting {
			if k == key {
				before = i
			}
		}
		if !l.busy && before == 0 {
			l.busy, l.holder, l.started, l.gpu = true, title, Now(), gpu
			l.mu.Unlock()
			return true
		}
		holder := l.holder
		l.mu.Unlock()
		if time.Since(t0) > maxCheckWait {
			return false
		}
		c.Step(key, fmt.Sprintf("Waiting for the integrity check: %d before this file (now: %s)", before+1, short(holder, 50)), 0)
		c.TouchStep(key)
		time.Sleep(checkTick)
	}
}

var checkTick = 2 * time.Second

// CheckState is what the page shows of it.
type CheckState struct {
	Busy    bool    `json:"busy"`
	Title   string  `json:"title,omitempty"`
	Since   float64 `json:"since,omitempty"`
	GPU     bool    `json:"gpu"`
	Waiting int     `json:"waiting"`
}

func (l *checkLine) state() CheckState {
	l.mu.Lock()
	defer l.mu.Unlock()
	return CheckState{Busy: l.busy, Title: l.holder, Since: l.started, GPU: l.gpu, Waiting: len(l.waiting)}
}
