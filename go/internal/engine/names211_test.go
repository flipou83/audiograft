//go:build cgo

package engine

import (
	"testing"

	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/releases"
)

// "The French Dispatch" is no French version: its French was never looked for, every version seemed to have it.
func TestATitleIsNoLanguage(t *testing.T) {
	fra := []string{"fra"}
	for name, want := range map[string]bool{
		"The.French.Dispatch.2021.1080p.BluRay.x264-GRP":            false,
		"The.French.Dispatch.2021.MULTi.VFF.1080p.BluRay.x264-GRP":  true,
		"The.French.Dispatch.2021.TRUEFRENCH.1080p.BluRay.x264-GRP": true,
		"French.Kiss.1995.1080p.WEB.H264-GRP":                       false,
		"Dual.2022.1080p.WEB.H264-GRP":                              false,
		"Dual.2022.MULTi.1080p.WEB.H264-GRP":                        true,
		"Film.FRENCH.BluRay.720p.2016":                              true,
		"Show.French.Village.S01E02.1080p.WEB.H264-GRP":             false,
		"Show.S01E02.FRENCH.1080p.WEB.H264-GRP":                     true,
	} {
		if got := HasNeededLanguage(Rel{Title: name}, "eng", fra); got != want {
			t.Errorf("%s: French %v", name, got)
		}
	}
	r := Rel{Title: "Dual.2022.1080p.WEB.H264-GRP"}
	if c := curiosityClass(r, releases.ParseTitle(r.Title, nil, "eng", nil), "eng", fra); c != 2 {
		t.Errorf("nothing is known of its sound: %d", c)
	}
	v := huntVersion{r: Rel{Title: "Cam.2018.1080p.NF.WEB-DL.DDP5.1.H.264-GRP", Protocol: "usenet"}, audio: []media.AudioTrack{{Lang: "eng", Cls: "ddp", Channels: 6}}}
	if n := huntRank(v, []string{"eng"}, map[string]map[string]bool{}, map[string]map[string]bool{}, "eng"); n != 1 {
		t.Errorf("'Cam' is a film, not a copy made in a cinema: %d", n)
	}
}
