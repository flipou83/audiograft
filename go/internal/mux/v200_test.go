package mux

import (
	"errors"
	"testing"
	"time"
)

func TestAFrozenAssemblyIsStopped(t *testing.T) {
	old := StallAfter
	defer func() { StallAfter = old }()
	StallAfter = 700 * time.Millisecond
	t0 := time.Now()
	if _, _, err := Run([]string{"sh", "-c", "echo '#GUI#progress 10%'; exec sleep 30"}, func(int) {}); !errors.Is(err, ErrStalled) || time.Since(t0) > 5*time.Second {
		t.Fatalf("%v after %s", err, time.Since(t0))
	}
	// slow, but moving
	if _, _, err := Run([]string{"sh", "-c", "for i in 1 2 3 4 5; do echo \"#GUI#progress $i%\"; sleep 0.3; done"}, func(int) {}); err != nil {
		t.Fatal(err)
	}
}
