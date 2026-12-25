//go:build cgo

package engine

import (
	"testing"
	"unicode/utf8"
)

// The title of a group of failures is a whole piece of sentence: cut in the middle of a word, the page cannot translate it.
func TestGenericKeyIsNotCutInAWord(t *testing.T) {
	got := genericKey("VERIFICATION FAILED: video data: damaged file, 3 damaged places, the first at 0:41:36: Too many segments")
	if got != "VERIFICATION FAILED: video data: damaged file, N damaged places" {
		t.Fatalf("%q", got)
	}
	if got := genericKey("x é é é é é é é é é é é é é é é é é é é é é é é é é é é é é é"); !utf8.ValidString(got) {
		t.Fatalf("%q", got)
	}
}
