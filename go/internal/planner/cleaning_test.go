package planner

import "testing"

// A language nobody asked for is taken out of the file, also when a version online is better by next to nothing.
func TestATinyGainDoesNotHideTheCleaning(t *testing.T) {
	cur := func() *Source {
		ma := snd("eng", "dtshd_ma", 6)
		ma.Bitrate = 3200000
		return version("existing", "Film.2020.1080p.x265-ME", Vid{Codec: "hevc", Res: "1080p", HDR: "sdr", KBPS: 9000}, snd("fra", "ddp", 6), snd("deu", "ddp", 6), ma)
	}
	wide := snd("eng", "dtshd_ma", 8)
	wide.Bitrate = 4600000
	online := version("x", "Film.2020.720p.DTS-HD.MA.7.1.x264-X", Vid{Codec: "h264", Res: "720p", HDR: "sdr"}, wide)
	for _, l := range [][]*Source{nil, {online}} {
		plan, why := Plan(serverPrefs("fra", "eng"), "eng", cur(), l, Options{Lightest: true})
		if plan == nil || len(plan.Drop) != 1 || plan.Drop[0] != 1 || len(plan.Donors) != 0 {
			t.Errorf("%d versions online: the German track stays: %+v %s", len(l), plan, why)
		}
	}
}
