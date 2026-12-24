package planner

import (
	"testing"

	"github.com/flipou83/audiograft/internal/media"
)

func t198(o int, cls string, ch int, lang, title string) media.AudioTrack {
	return media.AudioTrack{Ordinal: o, Cls: cls, Codec: cls, Channels: ch, Bitrate: 640000, Lang: lang, Title: title, Features: media.FeaturesOf(cls), Confirmed: true}
}

func src198(id, codec string, tracks ...media.AudioTrack) *Source {
	return &Source{ID: id, Title: "Film." + id + ".1080p", Video: Vid{Codec: codec, Res: "1080p", HDR: "sdr", KBPS: 8000}, Tracks: tracks}
}

func plan198(cur, web *Source, o Options) *Combo {
	p := Prefs{Audio: AudioPrefs{Languages: []string{"eng", "fra"}, DropOtherLanguages: true}}
	p.Video.VideoFirst = true
	best, _ := Plan(p, "eng", cur, []*Source{web}, o)
	return best
}

func TestAnAudioDescriptionIsNotTheFrenchTrack(t *testing.T) {
	cur := src198("existing", "h264", t198(0, "ddp", 6, "eng", ""), t198(1, "ac3", 6, "fra", "Français 5.1"))
	web := src198("web", "av1", t198(0, "ddp", 6, "eng", ""), t198(1, "ac3", 2, "fra", "Audio Description"))
	if best := plan198(cur, web, Options{}); best != nil {
		for _, p := range best.tracks {
			if p.T.Lang == "fra" && !extra(p.T) {
				return
			}
		}
		t.Error("no real French track is left")
	}
}

func TestLossless71IsNotReplacedBy51(t *testing.T) {
	cur := src198("existing", "h264", t198(0, "truehd", 8, "eng", ""))
	web := src198("web", "av1", t198(0, "truehd", 6, "eng", ""))
	if best := plan198(cur, web, Options{}); best != nil {
		for _, p := range best.tracks {
			if p.T.Channels == 8 {
				return
			}
		}
		t.Error("the 7.1 track is gone")
	}
}

func TestADamagedFileLendsNothing(t *testing.T) {
	cur := src198("existing", "h264", t198(0, "ddp_atmos", 6, "eng", ""))
	web := src198("web", "h264", t198(0, "ac3", 6, "eng", ""))
	if best := plan198(cur, web, Options{CurrentBad: true}); best != nil {
		for _, p := range best.tracks {
			if p.Src.ID == "existing" {
				t.Error("a track of the damaged file is copied into the replacement")
			}
		}
	}
}
