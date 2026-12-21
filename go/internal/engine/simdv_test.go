//go:build cgo

package engine

import "testing"

func TestSimulationHDRWord(t *testing.T) {
	cases := map[string]string{
		"Frozen.2013.2160p.DSNP.WEB-DL.DDPA.5.1.DV.H.265-PiRaTeS": "Frozen.2013.2160p.DSNP.WEB-DL.DDPA.5.1.DV.HDR.H.265-PiRaTeS",
		"Frozen 2013 2160p WEB-DL DoVi x265-GRP":                  "Frozen 2013 2160p WEB-DL DoVi HDR x265-GRP",
		"Frozen.2013.2160p.WEB-DL.Dolby.Vision.x265-GRP":          "Frozen.2013.2160p.WEB-DL.Dolby.Vision.HDR.x265-GRP",
		"Frozen.2013.2160p.WEB-DL.DV.HDR10.x265-GRP":              "Frozen.2013.2160p.WEB-DL.DV.HDR10.x265-GRP", // already says HDR
		"Frozen.2013.2160p.WEB-DL.DV.HDR10Plus.x265-GRP":          "Frozen.2013.2160p.WEB-DL.DV.HDR10Plus.x265-GRP",
		"Frozen.2013.2160p.WEB-DL.x265-GRP":                       "Frozen.2013.2160p.WEB-DL.x265-GRP", // no DV word: left alone
		"Dave.2020.2160p.DV.DV.x265":                              "Dave.2020.2160p.DV.HDR.DV.x265",
		"":                                                        "",
	}
	for in, want := range cases {
		if got := withHDRWord(in); got != want {
			t.Errorf("%q\n got  %q\n want %q", in, got, want)
		}
	}
}
