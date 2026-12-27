package engine

import (
	"os"
	"time"
)

// Speed is how fast a step goes, measured over its last seconds: a step that slows down or stands still shows it.
type Speed struct {
	Value float64 `json:"value"`
	Unit  string  `json:"unit"` // mbs: megabytes per second; x: times the speed of the film
	step  string
}

type speedMark struct {
	at   time.Time
	done float64
}

type speedometer struct {
	step, unit string
	marks      []speedMark
}

const (
	speedOver  = 12 * time.Second // the length of film or of file gone through in that time
	speedAfter = 2 * time.Second  // before that, a figure would mean nothing
)

func (s *speedometer) add(step, unit string, done float64, now time.Time) {
	if s.step != step || s.unit != unit || len(s.marks) > 0 && done < s.marks[len(s.marks)-1].done {
		*s = speedometer{step: step, unit: unit}
	}
	s.marks = append(s.marks, speedMark{now, done})
	for len(s.marks) > 2 && now.Sub(s.marks[1].at) >= speedOver {
		s.marks = s.marks[1:]
	}
}

func (s *speedometer) read(now time.Time) *Speed {
	if len(s.marks) < 2 {
		return nil
	}
	a, b := s.marks[0], s.marks[len(s.marks)-1]
	end := b.at
	if now.Sub(end) > speedOver { // nothing more comes in: the figure goes down
		end = now
	}
	if end.Sub(a.at) < speedAfter {
		return nil
	}
	return &Speed{Value: roundTo((b.done-a.done)/end.Sub(a.at).Seconds(), 1), Unit: s.unit, step: s.step}
}

// going notes how much of a step is done, in megabytes (mbs) or in seconds of film (x).
func (c *Ctx) going(key, step, unit string, done float64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.speeds == nil {
		c.speeds = map[string]*speedometer{}
	}
	s := c.speeds[key]
	if s == nil {
		s = &speedometer{}
		c.speeds[key] = s
	}
	s.add(step, unit, done, time.Now())
}

// speedNow is the speed of the step a file is in now; nil when that step has none.
func (c *Ctx) speedNow(key, step string) *Speed {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.speeds[key]; s != nil && s.step == step {
		return s.read(time.Now())
	}
	return nil
}

// listening follows a step that goes through a film of dur seconds; it is told how far, from 0 to 100.
func (c *Ctx) listening(key, step string, dur float64) func(pct float64) {
	return func(p float64) {
		c.Step(key, step, p)
		c.going(key, step, "x", dur*p/100)
	}
}

func fileMB(path string) float64 {
	if fi, err := os.Stat(path); err == nil {
		return float64(fi.Size()) / 1e6
	}
	return 0
}
