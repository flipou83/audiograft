package planner

import "testing"

// A scene encode says "UHD BluRay H265-GROUP": it is not a disc copy, whatever the first words say.
func TestEncodeIsNotADisc(t *testing.T) {
	v := Vid{Codec: "hevc", Res: "2160p", KBPS: 16000}
	for _, name := range []string{"Film.2024.2160p.UHD.BluRay.H265-GRP", "Film 2024 2160p UHD Blu-ray HEVC x265-GRP", "Film.2024.1080p.BluRay.AVC.x264-GRP"} {
		if IsUntouchedDisc(name, v) {
			t.Errorf("%q taken for a disc copy", name)
		}
	}
	if !IsUntouchedDisc("Film.2024.2160p.UHD.Blu-ray.HEVC.DTS-HD.MA.7.1-GRP", v) {
		t.Error("a raw disc copy is not recognised any more")
	}
}
