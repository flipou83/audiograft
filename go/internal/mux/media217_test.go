package mux

import (
	"slices"
	"testing"
)

// The subtitles of a commentary often say it with a mark in the file, not in their name.
func TestCommentarySubtitlesByTheirMark(t *testing.T) {
	raw := `{"tracks":[{"id":0,"type":"video","codec":"HEVC","properties":{}},
		{"id":1,"type":"subtitles","codec":"SubRip/SRT","properties":{"language":"eng"}},
		{"id":2,"type":"subtitles","codec":"SubRip/SRT","properties":{"language":"eng","flag_commentary":true}}]}`
	c, err := planClean([]byte(raw), []string{"en"}, false)
	if err != nil || !slices.Equal(c.KeepSubs, []int{1}) || c.DropSubs != 1 {
		t.Fatalf("%+v %v", c, err)
	}
}
