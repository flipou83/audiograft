//go:build cgo

package engine

import (
	"os"
	"strings"
	"testing"
)

// The words follow the steps as they are written in the program.
func TestEveryDoingIsAStep(t *testing.T) {
	var all strings.Builder
	l, _ := os.ReadDir(".")
	for _, e := range l {
		if n := e.Name(); strings.HasSuffix(n, ".go") && !strings.HasSuffix(n, "_test.go") && n != "doing.go" {
			b, _ := os.ReadFile(n)
			all.Write(b)
		}
	}
	for _, d := range doings {
		if !strings.Contains(all.String(), `"`+d.step) {
			t.Error("no such step:", d.step)
		}
	}
	if Doing("Keeping only the sound (Film 2020)") != "extract" || Doing("Downloading") != "" {
		t.Error("wrong word")
	}
}
