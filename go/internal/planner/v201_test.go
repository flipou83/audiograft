package planner

import (
	"testing"

	"github.com/flipou83/audiograft/internal/media"
)

func appPlan(cur *Source, o Options, others ...*Source) (*Combo, string) {
	p := Prefs{Audio: AudioPrefs{Languages: []string{"eng", "fra", "original"}, DropOtherLanguages: true, PreferVFQ: true, AnySound: true,
		Kinds: map[string][]string{"eng": DefaultKinds, "fra": DefaultKinds}}}
	p.Video.VideoFirst = true
	o.Lightest = true
	return Plan(p, "eng", cur, others, o)
}

func hasLang(c *Combo, lang string) bool {
	for _, p := range c.tracks {
		if p.T.Lang == lang && !extra(p.T) {
			return true
		}
	}
	return false
}

func TestAMissingLanguageIsAddedInAnySound(t *testing.T) {
	en := t198(0, "ddp", 6, "eng", "")
	for _, x := range []struct {
		cls string
		ch  int
	}{{"ac3", 6}, {"ddp", 6}, {"aac", 2}, {"mp3", 2}, {"ac3", 1}} {
		don := src198("don", "h264", t198(0, x.cls, x.ch, "fra", ""), t198(1, "ac3", 6, "eng", ""))
		don.VideoBlocked = []string{"no"}
		don.Penalty = 0.3
		c, why := appPlan(src198("existing", "h264", en), Options{}, don)
		if c == nil || c.VideoSource != "existing" || !hasLang(c, "fra") {
			t.Errorf("%s %d: %v %s", x.cls, x.ch, c, why)
		}
	}
	// only a description or a commentary: that is not the language
	don := src198("don", "h264", t198(0, "ac3", 2, "fra", "Audiodescription"))
	don.VideoBlocked = []string{"no"}
	if c, _ := appPlan(src198("existing", "h264", en), Options{}, don); c != nil {
		t.Errorf("a description was added: %+v", c)
	}
	// a language nobody asked for
	don = src198("don", "h264", t198(0, "ac3", 6, "spa", ""))
	don.VideoBlocked = []string{"no"}
	if c, _ := appPlan(src198("existing", "h264", en), Options{}, don); c != nil {
		t.Errorf("Spanish was added: %+v", c)
	}
	// it is there already: nothing to do
	don = src198("don", "h264", t198(0, "ac3", 6, "fra", ""))
	don.VideoBlocked = []string{"no"}
	if c, _ := appPlan(src198("existing", "h264", en, t198(1, "ac3", 6, "fra", "")), Options{}, don); c != nil {
		t.Errorf("French was already there: %+v", c)
	}
}

func TestWhatMayReplaceADamagedFile(t *testing.T) {
	en, fr := t198(0, "ddp", 6, "eng", ""), t198(1, "ac3", 6, "fra", "")
	v := func(id, codec, res string, tr ...media.AudioTrack) *Source {
		s := src198(id, codec, tr...)
		s.Video.Res = res
		if res == "2160p" {
			s.Video.HDR = "hdr10"
		}
		return s
	}
	for _, x := range []struct {
		name     string
		cur, new *Source
		ok       bool
	}{
		{"4K by 720p", v("existing", "hevc", "2160p", en), v("n", "h264", "720p", en), false},
		{"4K by 1080p", v("existing", "av1", "2160p", en, fr), v("n", "h264", "1080p", en, fr), true},
		{"4K by 1080p without French", v("existing", "av1", "2160p", en, fr), v("n", "h264", "1080p", en), false},
		{"1080p by 720p", v("existing", "h264", "1080p", en), v("n", "av1", "720p", en), false},
		{"720p by 720p", v("existing", "h264", "720p", en), v("n", "h264", "720p", en), true},
		{"unknown by 1080p", v("existing", "", ""), v("n", "h264", "1080p", en), true},
		{"unknown by 720p", v("existing", "", ""), v("n", "h264", "720p", en), false},
	} {
		for _, order := range [][]string{nil, {"2160p", "1080p"}} {
			p := Prefs{Audio: AudioPrefs{Languages: []string{"eng", "fra"}, DropOtherLanguages: true, AnySound: true}}
			p.Video.VideoFirst, p.Video.ResolutionOrder, p.Video.CodecOrder = true, order, []string{"av1", "hevc", "h264"}
			c, why := Plan(p, "eng", x.cur, []*Source{x.new}, Options{CurrentBad: true})
			if (c != nil) != x.ok {
				t.Errorf("%s (order %v): %v %s", x.name, order, c, why)
			}
		}
	}
	// only the picture is bad (an upscale): its French may still be used
	c, why := appPlan(v("existing", "hevc", "2160p", en, fr), Options{CurrentBad: true, SoundOK: true}, v("n", "hevc", "1080p", en))
	if c == nil || c.VideoSource != "n" || !hasLang(c, "fra") {
		t.Errorf("upscale: %v %s", c, why)
	}
}

func TestHDRIsNeverLost(t *testing.T) {
	en := t198(0, "ddp", 6, "eng", "")
	v := func(id, codec, hdr string, dv bool) *Source {
		s := src198(id, codec, en)
		s.Video.HDR, s.Video.DV, s.Video.HDR10Plus = hdr, dv, hdr == "dv_hdr10plus" || hdr == "hdr10plus"
		return s
	}
	for _, x := range []struct {
		cur, new *Source
		ok       bool
	}{
		{v("existing", "hevc", "hdr10", false), v("n", "av1", "sdr", false), false},
		{v("existing", "hevc", "dv", true), v("n", "av1", "hdr10", false), false},
		{v("existing", "hevc", "dv_hdr10plus", true), v("n", "av1", "dv", true), true}, // the codec comes before the kind of Dolby Vision
		{v("existing", "hevc", "hdr10", false), v("n", "av1", "hdr10", false), true},
		{v("existing", "hevc", "sdr", false), v("n", "av1", "sdr", false), true},
	} {
		c, why := appPlan(x.cur, Options{}, x.new)
		if (c != nil && c.VideoSource == "n") != x.ok {
			t.Errorf("%s -> av1 %s: %v %s", x.cur.Video.HDR, x.new.Video.HDR, c, why)
		}
	}
}
