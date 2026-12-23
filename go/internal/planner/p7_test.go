package planner

import "testing"

// A profile 7 picture is never taken, whatever else it has; the same picture in profile 8 is.
func TestProfile7IsNeverTaken(t *testing.T) {
	src := func(id string, profile, kbps int) *Source {
		return &Source{ID: id, Title: "Film.2020.2160p.BluRay.x265-" + id, Duration: 6000, SizeGB: 15,
			Video: Vid{Codec: "hevc", Res: "2160p", HDR: "dv", DV: true, KBPS: kbps, DVProfile: profile}}
	}
	p := Prefs{Video: VideoPrefs{VideoFirst: true}}
	cur := src("existing", 0, 8000)
	cur.Video = Vid{Codec: "h264", Res: "1080p", HDR: "sdr", KBPS: 8000}
	if best, _ := Plan(p, "eng", cur, []*Source{src("seven", 7, 20000)}, Options{}); best != nil && best.VideoSource == "seven" {
		t.Error("profile 7 was taken")
	}
	best, why := Plan(p, "eng", cur, []*Source{src("seven", 7, 20000), src("eight", 8, 14000)}, Options{})
	if best == nil || best.VideoSource != "eight" {
		t.Errorf("want profile 8, got %+v (%s)", best, why)
	}
}
