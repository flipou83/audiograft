package planner

import "testing"

// A Remux is refused however its name is written.
func TestARemuxIsKnownByAllItsNames(t *testing.T) {
	hdr := Vid{Codec: "hevc", Res: "2160p", HDR: "hdr10"}
	for name, disc := range map[string]bool{
		"Film.2016.UHDRemux.2160p.HEVC.HDR.TrueHD.5.1-GRP":   true,
		"Film.2016.UHD-Remux.2160p.HEVC.HDR-GRP":             true,
		"Film.2016.BDRemux.2160p.HDR.x265-GRP":               true,
		"Film.2016.BluRayRemux.2160p.HEVC.HDR-GRP":           true,
		"Film.2016.2160p.UHD.BluRay.Remux.HDR.HEVC-GRP":      true,
		"Film 2016 2160p Blu.ray HEVC HDR TrueHD 7.1":        true,
		"Film.2016.2160p.HDR.BD-100":                         true,
		"Film.2016.2160p.UHD.BluRay.x265.HDR.TrueHD.7.1-GRP": false,
		"Film.2016.2160p.WEB-DL.H265.HDR.DDP5.1-GRP":         false,
	} {
		cur := version("existing", "Film.2016.1080p.x264-ME", Vid{Codec: "h264", Res: "1080p", HDR: "sdr", KBPS: 9000}, snd("eng", "ddp", 6))
		plan, _ := Plan(serverPrefs("eng"), "eng", cur, []*Source{version("x", name, hdr, snd("eng", "ddp", 6))}, Options{NoRemux: true, Lightest: true})
		if taken := plan != nil && plan.VideoSource == "x"; taken == disc {
			t.Errorf("%s: its picture is taken: %v", name, taken)
		}
	}
}

// A season on its discs is one thing, a whole season encoded from them another.
func TestACompleteSeasonIsNoDisc(t *testing.T) {
	for name, disc := range map[string]bool{
		"Show.S01.COMPLETE.BLURAY.1080p.x264-GRP": false,
		"Show.S01.1080p.COMPLETE.BluRay.x265-GRP": false,
		"Film.2005.MULTi.COMPLETE.BLURAY-VLS":     true,
		"Film.2016.COMPLETE.UHD.BLURAY-GRP":       true,
		"Film.1997.1080p.NL.BD-50":                true,
		"Film.2013.BDISO":                         true,
		"Film.1993.BD25.ISO":                      true,
	} {
		if got := IsFullDisc(name); got != disc {
			t.Errorf("%s: a disc: %v", name, got)
		}
	}
}
