package planner

import (
	"testing"

	"github.com/flipou83/audiograft/internal/media"
)

// "A Prophet": your own picture is at 74 % of the Remux and the limit is 50 %. A lighter one takes its place, even when
// Radarr rates it lower; without any, yours stays.
func TestAPictureOverTheLimitGivesItsPlace(t *testing.T) {
	yes, half := true, 50.0
	var p Prefs
	p.Video.VideoFirst, p.Video.NeverDowngrade, p.Video.RemuxCap = true, &yes, RemuxCap{Percent: &half}
	p.Video.CodecOrder, p.Audio.Languages = []string{"av1", "hevc", "h264"}, []string{"original"}
	src := func(id, codec string, kbps, est int) *Source {
		return &Source{ID: id, Title: "Film.2009.1080p.BluRay-" + id, Video: Vid{Codec: codec, Res: "1080p", HDR: "sdr", KBPS: kbps}, EstKBPS: est, SizeGB: 9, Duration: 9000,
			Tracks: []media.AudioTrack{{Lang: "fra", Cls: "dts", Codec: "dts", Channels: 6, Bitrate: 1500000}}}
	}
	points := map[string]int{"existing": 1705, "same": 1705, "low": 1600, "heavy2": 1705}
	for _, x := range []struct {
		name string
		mine *Source
		with []*Source
		cap  int
		want string
	}{
		{"a lighter one of the same codec", src("existing", "h264", 21000, 0), []*Source{src("same", "h264", 0, 12000)}, 28500, "same"},
		{"once it is really read", src("existing", "h264", 21000, 0), []*Source{src("same", "h264", 12500, 0)}, 28500, "same"},
		{"read, it is over the limit too", src("existing", "h264", 21000, 0), []*Source{src("heavy2", "h264", 16000, 0)}, 28500, ""},
		{"rated lower", src("existing", "h264", 21000, 0), []*Source{src("low", "h264", 0, 12000)}, 28500, "low"},
		{"rated lower, but yours is under the limit", src("existing", "h264", 14000, 0), []*Source{src("low", "hevc", 0, 9000)}, 28500, ""},
		{"an older codec", src("existing", "hevc", 21000, 0), []*Source{src("same", "h264", 0, 12000)}, 28500, ""},
		{"its bit rate is not known", src("existing", "h264", 21000, 0), []*Source{src("same", "h264", 0, 0)}, 28500, ""},
		{"yours is under the limit", src("existing", "h264", 14000, 0), []*Source{src("same", "h264", 9000, 0)}, 28500, ""},
		{"no Remux to compare with", src("existing", "h264", 21000, 0), []*Source{src("same", "h264", 12000, 0)}, 0, ""},
	} {
		o := Options{NoLower: true, Lightest: true, NoRemux: true, ArrWeight: 1, Scorer: func(s *Source, _ []media.AudioTrack) (*int, string) {
			n := points[s.ID]
			return &n, ""
		}}
		if x.cap > 0 {
			o.VideoCaps = map[string]int{"1080p": x.cap}
		}
		c, why := Plan(p, "fra", x.mine, x.with, o)
		got := ""
		if c != nil {
			got = c.VideoSource
			if !c.Lighter {
				t.Errorf("%s: it must be known as the lighter one", x.name)
			}
		}
		if got != x.want {
			t.Errorf("%s: %q, wanted %q (%s)", x.name, got, x.want, why)
		}
	}
}
