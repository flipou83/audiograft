package planner

import (
	"testing"

	"github.com/flipou83/audiograft/internal/media"
)

// The format always comes before the number of channels; between two tracks of the same format, 7.1 comes before 5.1.
func TestTheFormatComesBeforeTheChannels(t *testing.T) {
	low := Vid{Codec: "h264", Res: "720p", HDR: "sdr"}
	for _, x := range []struct {
		name         string
		first        string
		mine, theirs media.AudioTrack
		taken        bool
	}{
		{"TrueHD 5.1 stays against DTS-HD MA 7.1", "", snd("eng", "truehd", 6), snd("eng", "dtshd_ma", 8), false},
		{"TrueHD 5.1 takes the place of DTS-HD MA 7.1", "", snd("eng", "dtshd_ma", 8), snd("eng", "truehd", 6), true},
		{"TrueHD 7.1 against TrueHD 5.1", "", snd("eng", "truehd", 6), snd("eng", "truehd", 8), true},
		{"TrueHD 5.1 against TrueHD 7.1", "", snd("eng", "truehd", 8), snd("eng", "truehd", 6), false},
		{"DD+ 7.1 against DD+ 5.1", "", snd("eng", "ddp", 6), snd("eng", "ddp", 8), true},
		{"AAC 7.1 against DD+ 5.1", "", snd("eng", "ddp", 6), snd("eng", "aac", 8), false},
		{"the channels first: 7.1 stays", "channels", snd("eng", "dtshd_ma", 8), snd("eng", "truehd", 6), false},
	} {
		p := serverPrefs("eng")
		p.Audio.First = x.first
		cur := version("existing", "Film.2020.1080p.x265-ME", Vid{Codec: "hevc", Res: "1080p", HDR: "sdr", KBPS: 9000}, x.mine)
		web := version("web", "Film.2020.720p.x264-X", low, x.theirs)
		if media.Lossless[x.mine.Cls] { // (both have the Dolby that every player reads)
			dd := snd("eng", "ac3", 6)
			dd.Ordinal = 1
			cur.Tracks, web.Tracks = append(cur.Tracks, dd), append(web.Tracks, dd)
		}
		plan, why := Plan(p, "eng", cur, []*Source{web}, Options{NoRemux: true, Lightest: true})
		if (plan != nil) != x.taken {
			t.Errorf("%s: %+v %s", x.name, plan, why)
		}
	}
}
