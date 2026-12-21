package penalties

import (
	"testing"

	"github.com/flipou83/audiograft/internal/releases"
)

func TestDolbyVisionFallbackIsLeftToTheRealFile(t *testing.T) {
	scores := map[string]int{"Dolby Vision (No HDR Fallback)": -10000, "Dolby Vision": 1000, "LQ": -10000}
	score := -9000.0
	rel := Release{Title: "Frozen.2013.2160p.WEB-DL.DV.H.265-X", CustomFormats: []string{"Dolby Vision", "Dolby Vision (No HDR Fallback)"}, Score: &score}
	v := releases.ParseTitle(rel.Title, nil, "eng", nil)
	on := Settings{AvoidPenalizedVideo: true, PenaltyBlockAt: -10000, AvoidFake4K: true, DVFallbackCheck: true}
	off := on
	off.DVFallbackCheck = false
	if len(VideoBlockReasons(off, rel, v, scores)) == 0 {
		t.Fatal("with the check off the release must stay refused")
	}
	if r := VideoBlockReasons(on, rel, v, scores); len(r) != 0 {
		t.Fatalf("with the check on the file decides, got %v", r)
	}
	if !DVFallbackPending(on, rel, scores) || DVFallbackPending(off, rel, scores) {
		t.Fatal("pending flag wrong")
	}
	// another heavy penalty next to it: still refused
	rel2 := rel
	rel2.CustomFormats = []string{"Dolby Vision (No HDR Fallback)", "LQ"}
	if len(VideoBlockReasons(on, rel2, v, scores)) == 0 {
		t.Fatal("a release that is also LQ must stay refused")
	}
	// the total score alone (another cause) still refuses it
	low := -20000.0
	rel3 := Release{Title: rel.Title, CustomFormats: []string{"Dolby Vision (No HDR Fallback)"}, Score: &low}
	if len(VideoBlockReasons(on, rel3, v, scores)) == 0 {
		t.Fatal("a total far below the block line must stay refused")
	}
	for _, n := range []string{"Dolby Vision (No HDR Fallback)", "DV (w/o HDR fallback)", "DV No HDR Fallback"} {
		if !IsDVFallbackFormat(n) {
			t.Errorf("%q not recognised", n)
		}
	}
	for _, n := range []string{"Dolby Vision", "HDR10+", "No Audio", "Fake HDR", "DV Boost"} {
		if IsDVFallbackFormat(n) {
			t.Errorf("%q taken for the fallback format", n)
		}
	}
}

func TestFourKWithoutHDRInTheNameIsLeftToTheRealFile(t *testing.T) {
	rel := Release{Title: "Movie.2020.2160p.WEB-DL.DDP5.1.H.265-GRP"}
	v := releases.ParseTitle(rel.Title, nil, "eng", nil)
	on := Settings{AvoidPenalizedVideo: true, PenaltyBlockAt: -10000, AvoidFake4K: true, DVFallbackCheck: true}
	off := on
	off.DVFallbackCheck = false
	if len(VideoBlockReasons(off, rel, v, nil)) == 0 {
		t.Fatal("with the check off a 4K without HDR stays refused")
	}
	if len(VideoBlockReasons(on, rel, v, nil)) != 0 || !HDRPending(on, rel, v) {
		t.Fatal("with the check on the real file must decide")
	}
	up := Release{Title: "Movie.2020.2160p.AI.Upscaled.WEB-DL.H.265-GRP"}
	vu := releases.ParseTitle(up.Title, nil, "eng", nil)
	if len(VideoBlockReasons(on, up, vu, nil)) == 0 || HDRPending(on, up, vu) {
		t.Fatal("an upscale named as such is refused at once")
	}
}
