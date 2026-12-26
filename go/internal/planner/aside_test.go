package planner

import (
	"testing"

	"github.com/flipou83/audiograft/internal/media"
)

// The file runs unlike the versions: it lends no sound, and it is not taken as the picture.
func TestTheFileAsideLendsNothing(t *testing.T) {
	src := func(id, res, title string, tracks ...media.AudioTrack) *Source {
		for i := range tracks {
			tracks[i].Ordinal = i
		}
		return &Source{ID: id, Title: title, Video: Vid{Codec: "h264", Res: res, HDR: "sdr"}, Tracks: tracks, SizeGB: 5}
	}
	tr := func(lang, cls string, ch int) media.AudioTrack {
		return media.AudioTrack{Lang: lang, Cls: cls, Codec: cls, Channels: ch, Bitrate: 448000}
	}
	var p Prefs
	p.Video.VideoFirst, p.Audio.AnySound, p.Audio.Languages = true, true, []string{"original", "fra"}
	cur := src("existing", "720p", "Film.2007.720p", tr("eng", "truehd", 8), tr("fra", "ac3", 6))
	one := src("one", "1080p", "Film.2007.1080p-ONE", tr("eng", "ac3", 6))
	two := src("two", "720p", "Film.2007.MULTi.720p-TWO", tr("eng", "ac3", 6), tr("fra", "ac3", 6))
	uses := func(o Options) (string, bool) {
		c, _ := Plan(p, "eng", cur, []*Source{one, two}, o)
		if c == nil {
			return "", false
		}
		for _, x := range c.Order {
			if x.Src == "existing" {
				return c.VideoSource, true
			}
		}
		return c.VideoSource, false
	}
	if v, lends := uses(Options{}); v != "one" || !lends {
		t.Errorf("as usual, the file lends its sound: %s %v", v, lends)
	}
	if v, lends := uses(Options{CurrentAside: true}); v == "existing" || lends {
		t.Errorf("put aside, it gives nothing: %s %v", v, lends)
	}
}
