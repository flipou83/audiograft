package planner

import (
	"fmt"
	"testing"
)

func TestWordsTypedOnAPhone(t *testing.T) {
	p := Prefs{Video: VideoPrefs{CodecOrder: []string{"Av1", " H.265", "x264", "HEVC"}, ResolutionOrder: []string{"4K", "1080p"}, HDROrder: []string{"DV_HDR10plus", "HDR10+"}},
		Audio: AudioPrefs{Languages: []string{"Fr", "en", "Original", "pt-BR"}, RemoveLanguages: []string{"Spanish"}, Kinds: map[string][]string{"fr": {"x"}, "*": {"y"}}, Requirements: []Wish{{Language: "French"}}}}
	p.Tidy()
	if got := fmt.Sprint(p.Video.CodecOrder, p.Video.ResolutionOrder, p.Video.HDROrder, p.Audio.Languages, p.Audio.RemoveLanguages, p.Audio.Kinds, p.Audio.Requirements[0].Language); got !=
		"[av1 hevc h264] [2160p 1080p] [dv_hdr10plus hdr10plus] [fra eng original por] [spa] map[*:[y] fra:[x]]fra" {
		t.Fatal(got)
	}
}
