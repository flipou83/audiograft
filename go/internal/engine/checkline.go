//go:build cgo

package engine

import (
	"fmt"
	"sync"
	"time"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
)

// Two lines, one after the other, for a film whose versions are all downloaded:
//
//	the assembly: the tracks are put together and compared with their sources (a few films at a time: more would only
//	make the disks jump from one to the other);
//	the video check: the whole new film is decoded, one at a time, by the graphics chip whenever it can.
//
// A film that waits is not a problem as long as the one at the front moves.
type workLine struct {
	mu      sync.Mutex
	holders []*hold
	waiting []string // keys, in order
	moved   time.Time
}

type hold struct {
	key, title string
	since      time.Time
	pct        float64
	gpu        bool
	rate       media.Rate
}

const libraryKey = "\x00library" // the check of the library: it gives its place to the new films

func (l *workLine) wanted() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.waiting) > 0
}

func (l *workLine) take(key, title string, gpu bool) {
	l.moved = time.Now()
	l.holders = append(l.holders, &hold{key: key, title: title, since: l.moved, gpu: gpu})
}

// busy: somebody has the place, or waits for it.
func (l *workLine) busy() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.holders) > 0 || len(l.waiting) > 0
}

// try takes the place only when nobody has it nor waits for it.
func (l *workLine) try(key, title string, gpu bool) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.holders) > 0 || len(l.waiting) > 0 {
		return false
	}
	l.take(key, title, gpu)
	return true
}

// free gives the place back (nothing happens when the file has none).
func (l *workLine) free(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i, h := range l.holders {
		if h.key == key {
			l.holders = append(l.holders[:i], l.holders[i+1:]...)
			l.moved = time.Now()
			return
		}
	}
}

// move notes that the film at the front goes on.
func (l *workLine) move(key string, pct float64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, h := range l.holders {
		if h.key == key && h.pct != pct {
			h.pct, l.moved = pct, time.Now()
		}
	}
}

// speed notes how fast the film at the front goes.
func (l *workLine) speed(key string, r media.Rate) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, h := range l.holders {
		if h.key == key {
			h.rate, h.gpu = r, r.GPU
		}
	}
}

// enter waits for the turn of a film, for as long as it takes. tell receives its place and how many wait.
func (l *workLine) enter(c *Ctx, key, title string, gpu bool, limit func() int, tell func(place, of int)) {
	l.mu.Lock()
	for _, h := range l.holders {
		if h.key == key {
			l.mu.Unlock()
			return
		}
	}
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
	for {
		l.mu.Lock()
		place := 0
		for i, k := range l.waiting {
			if k == key {
				place = i
			}
		}
		if place == 0 && len(l.holders) < limit() {
			l.take(key, title, gpu)
			l.mu.Unlock()
			return
		}
		of, moved := len(l.waiting), l.moved
		var ahead []string
		for _, h := range l.holders {
			ahead = append(ahead, h.key)
		}
		l.mu.Unlock()
		// the film at work may be in a long step that does not move the line itself: it is alive all the same
		for _, k := range ahead {
			if _, m, ok := c.StepClock(k); ok && m.After(moved) {
				moved = m
			}
		}
		tell(place+1, of)
		c.touchAt(key, moved) // it lives as long as the front of the line lives
		c.aside(key, func() { time.Sleep(checkTick) })
	}
}

var checkTick = 2 * time.Second

func one() int { return 1 }

func two() int { return 2 }

// assembliesAtOnce is how many films are put together at the same time (0 = the server decides: see pace.go).
func (c *Ctx) assembliesAtOnce() int {
	if n := config.Int(c.Config(), "finalize_workers"); n > 0 {
		return n
	}
	return c.pace.films(c)
}

// count says how many films are at work in this line, and how many wait.
func (l *workLine) count() (at, waiting int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.holders), len(l.waiting)
}

// LineNow is where a film stands: which line, waiting (its place) or at work (how far, how long is left).
type LineNow struct {
	Line  string  `json:"line"`            // assembly | check | sound
	Place int     `json:"place,omitempty"` // 1 = the next one; 0 = at work
	Of    int     `json:"of,omitempty"`
	Pct   float64 `json:"pct"`
	ETA   int     `json:"eta,omitempty"` // seconds
	FPS   float64 `json:"fps,omitempty"` // pictures per second (video check)
	GPU   bool    `json:"gpu,omitempty"`
}

func (l *workLine) where(name, key string) *LineNow {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, h := range l.holders {
		if h.key == key {
			return &LineNow{Line: name, Pct: h.pct, ETA: h.eta(), FPS: h.rate.FPS, GPU: h.gpu}
		}
	}
	for i, k := range l.waiting {
		if k == key {
			return &LineNow{Line: name, Place: i + 1, Of: len(l.waiting)}
		}
	}
	return nil
}

func (h *hold) eta() int {
	if h.rate.Left > 0 {
		return int(h.rate.Left)
	}
	if el := time.Since(h.since).Seconds(); el > 5 && h.pct > 1 {
		return int(el * (100 - h.pct) / h.pct)
	}
	return 0
}

// LineOf says where a film stands in the two lines (nil = in none of them).
func (c *Ctx) LineOf(key string) *LineNow {
	if x := c.checks.where("check", key); x != nil {
		return x
	}
	if x := c.slow.where("check", key); x != nil {
		return x
	}
	if x := c.sounds.where("sound", key); x != nil {
		return x
	}
	return c.builds.where("assembly", key)
}

// CheckState is what the page shows of the video check.
type CheckState struct {
	Busy    bool    `json:"busy"`
	Title   string  `json:"title,omitempty"`
	Since   float64 `json:"since,omitempty"`
	Pct     float64 `json:"pct"`
	ETA     int     `json:"eta,omitempty"`
	GPU     bool    `json:"gpu"`
	FPS     float64 `json:"fps,omitempty"`     // pictures per second
	Speed   float64 `json:"speed,omitempty"`   // times the normal speed
	Reason  string  `json:"reason,omitempty"`  // why the graphics chip does not do it
	Library bool    `json:"library,omitempty"` // a film that was already there, not a new one
	Waiting int     `json:"waiting"`
	Idle    int     `json:"idle"` // seconds since something last moved
}

func (l *workLine) state() CheckState {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := CheckState{Waiting: len(l.waiting)}
	if len(l.holders) > 0 {
		h := l.holders[0]
		s.Busy, s.Title, s.GPU, s.Pct, s.ETA, s.Library = true, h.title, h.gpu, h.pct, h.eta(), h.key == libraryKey
		s.FPS, s.Speed, s.Reason = h.rate.FPS, h.rate.Speed, h.rate.Reason
		s.Since, s.Idle = Now()-time.Since(h.since).Seconds(), int(time.Since(l.moved).Seconds())
	}
	return s
}

func waitText(what string, place, of int) string {
	return fmt.Sprintf("Waiting for %s: number %d of %d", what, place, of)
}

// minutes writes a length of time the way it is said.
func minutes(secs int) string {
	switch {
	case secs < 60:
		return fmt.Sprintf("%d s", max(1, secs))
	case secs < 3600:
		return fmt.Sprintf("%d min", (secs+30)/60)
	}
	return fmt.Sprintf("%d h %02d", secs/3600, secs%3600/60)
}
