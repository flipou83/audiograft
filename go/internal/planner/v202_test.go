package planner

import "testing"

func TestTheOriginalIsKeptWhenItsLanguageIsNotKnown(t *testing.T) {
	cur := src198("existing", "h264", t198(0, "ddp", 6, "kor", ""), t198(1, "ac3", 6, "eng", ""))
	web := src198("web", "hevc", t198(0, "ddp", 6, "kor", ""), t198(1, "ac3", 6, "eng", ""))
	p := Prefs{Audio: AudioPrefs{Languages: []string{"eng", "fra", "original"}, DropOtherLanguages: true, AnySound: true}}
	p.Video.VideoFirst = true
	c, why := Plan(p, "und", cur, []*Source{web}, Options{})
	if c == nil || !hasLang(c, "kor") {
		t.Errorf("the only version of the original sound is gone: %v %s", c, why)
	}
	if l := UnwantedLanguages(p, "eng", cur.Tracks); len(l) != 1 || l[0] != "kor" {
		t.Errorf("an English film: Korean is not wanted (%v)", l)
	}
	if l := UnwantedLanguages(p, "und", cur.Tracks); len(l) != 0 {
		t.Errorf("not known: %v", l)
	}
}
