package planner

import "testing"

func TestDVRank(t *testing.T) {
	v := func(p int, baked bool) Vid {
		return Vid{Codec: "hevc", Res: "2160p", HDR: "dv", DV: true, KBPS: 20000, DVProfile: p, FELBaked: baked}
	}
	var p Prefs
	baked, plain, seven := v(8, true), v(8, false), v(7, false)
	if compareVideo(p, baked, plain) <= 0 || compareVideo(p, plain, seven) <= 0 {
		t.Error("wrong order: want baked > 8.1 > profile 7")
	}
	// HDR10+ and the codec stay above the Dolby Vision profile
	plus := plain
	plus.HDR, plus.HDR10Plus = "dv_hdr10plus", true
	if compareVideo(p, plus, baked) <= 0 {
		t.Error("HDR10+ must beat a baked FEL")
	}
	av1 := Vid{Codec: "av1", Res: "2160p", HDR: "dv", DV: true, KBPS: 12000, DVProfile: 10}
	if compareVideo(p, av1, baked) <= 0 {
		t.Error("AV1 must beat HEVC")
	}
}
