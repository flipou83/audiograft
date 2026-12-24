package planner

import (
	"slices"
	"testing"

	"github.com/flipou83/audiograft/internal/media"
)

func vfqPlan(cur *Source, others ...*Source) (*Combo, string) {
	p := Prefs{Audio: AudioPrefs{Languages: []string{"eng", "fra"}, DropOtherLanguages: true, PreferVFQ: true}}
	p.Video.VideoFirst = true
	return Plan(p, "eng", cur, others, Options{Lightest: true})
}

func french(c *Combo) (l []string) {
	for _, p := range c.tracks {
		if p.T.Lang == "fra" && !extra(p.T) {
			l = append(l, p.Src.ID+" "+p.T.Cls+" "+p.T.FrenchVoice())
		}
	}
	return l
}

func TestOnlyTheQuebecVoicesWhenTheyExist(t *testing.T) {
	en := t198(0, "ddp", 6, "eng", "")
	vff := func(o int) media.AudioTrack { return t198(o, "truehd_atmos", 8, "fra", "VFF Atmos") }
	vfq := func(o int) media.AudioTrack { return t198(o, "ac3", 6, "fra", "VFQ") }
	want := func(name string, c *Combo, why, fr string) {
		t.Helper()
		if c == nil {
			t.Errorf("%s: nothing (%s)", name, why)
		} else if l := french(c); len(l) != 1 || l[0] != fr {
			t.Errorf("%s: %v, wanted %s", name, l, fr)
		}
	}
	// your file has the voices of France, another version those of Québec
	c, why := vfqPlan(src198("existing", "h264", en, vff(1)), src198("q", "h264", en, vfq(1)))
	want("other version", c, why, "q ac3 VFQ")
	if c != nil && c.VideoSource == "existing" && !slices.Contains(c.Drop, 1) {
		t.Errorf("the other French track must leave: %v", c.Drop)
	}
	// a better picture that only has the voices of France: yours are kept
	c, why = vfqPlan(src198("existing", "h264", en, vfq(1)), src198("web", "hevc", en, vff(1)))
	want("kept with a better picture", c, why, "existing ac3 VFQ")
	// both in the same version
	c, why = vfqPlan(src198("existing", "h264", en), src198("web", "hevc", en, vff(1), vfq(2)))
	want("both in one version", c, why, "web ac3 VFQ")
	// a better French track of France never replaces them, and a file that has them is left alone
	if c, _ = vfqPlan(src198("existing", "h264", en, vfq(1)), src198("f", "h264", en, vff(1))); c != nil {
		want("nothing to do", c, "", "existing ac3 VFQ")
	}
	// no Québec voices anywhere: as before
	c, why = vfqPlan(src198("existing", "h264", en, t198(1, "ac3", 6, "fra", "")), src198("f", "h264", en, vff(1)))
	if c == nil || len(french(c)) == 0 {
		t.Errorf("without VFQ the best French track is still taken: %v %s", c, why)
	}
	// a description in Québec French is not the film's sound
	c, _ = vfqPlan(src198("existing", "h264", en, vff(1)), src198("web", "hevc", en, t198(1, "ac3", 2, "fra", "Audio Description VFQ")))
	if c != nil {
		want("description", c, "", "existing truehd_atmos VFF")
	}
}
