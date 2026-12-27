package engine

import (
	"testing"
	"time"
)

func TestTheSpeedOfAStep(t *testing.T) {
	var s speedometer
	t0 := time.Now()
	at := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Second) }
	s.add("a", "mbs", 0, at(0))
	s.add("a", "mbs", 100, at(1))
	if s.read(at(1)) != nil {
		t.Fatal("one second says nothing")
	}
	for i := 2; i <= 30; i++ {
		s.add("a", "mbs", float64(i*100), at(i))
	}
	if v := s.read(at(30)); v == nil || v.Value != 100 {
		t.Fatal("100 MB per second:", v)
	}
	for i := 31; i <= 50; i++ { // the disk gets busy: the figure follows within seconds
		s.add("a", "mbs", 3000+float64((i-30)*10), at(i))
	}
	if v := s.read(at(50)); v.Value != 10 {
		t.Fatal("slower now:", v)
	}
	if v := s.read(at(170)); v.Value > 1.5 {
		t.Fatal("it stands still:", v)
	}
	s.add("a", "mbs", 5, at(171)) // another file, in the same step
	s.add("b", "x", 0, at(172))
	s.add("b", "x", 200, at(176))
	if v := s.read(at(176)); v.Value != 50 || v.Unit != "x" {
		t.Fatal("another step starts afresh:", v)
	}
}
