package planner

import (
	"slices"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/media"
)

// A Minecraft Movie, 26 December 2026: a TrueHD Atmos of France was given up for a DD+ of Québec. Both stay, the Québec
// one first; the other French tracks, no better, still leave.
func TestTheBetterFrenchStaysBesideTheQuebecOne(t *testing.T) {
	plan := func(cur *Source, others ...*Source) *Combo {
		p := Prefs{Audio: AudioPrefs{Languages: []string{"eng", "fra"}, DropOtherLanguages: true, PreferVFQ: true, KeepBetterVFF: true}}
		p.Video.VideoFirst = true
		c, _ := Plan(p, "eng", cur, others, Options{Lightest: true})
		return c
	}
	en := t198(0, "truehd_atmos", 8, "eng", "")
	vff := func(o int, cls string, ch int) media.AudioTrack { return t198(o, cls, ch, "fra", "VFF") }
	vfq := func(o int, cls string) media.AudioTrack { return t198(o, cls, 6, "fra", "VFQ") }
	want := func(name string, c *Combo, fr string) {
		t.Helper()
		if c == nil {
			t.Fatal(name, "nothing")
		}
		var l []string
		for _, pr := range (quebec{on: true}).first(c.tracks) {
			if pr.T.Lang == "fra" {
				l = append(l, pr.Src.ID+" "+pr.T.Cls+" "+pr.T.FrenchVoice())
			}
		}
		if got := strings.Join(l, ", "); got != fr {
			t.Errorf("%s: %s, wanted %s", name, got, fr)
		}
	}
	mine := src198("existing", "hevc", en, vff(1, "truehd_atmos", 8), vff(2, "ddp", 6))
	c := plan(mine, src198("q", "h264", en, vfq(1, "ddp")))
	want("your better one stays", c, "q ddp VFQ, existing truehd_atmos VFF")
	if slices.Contains(c.Drop, 1) || !slices.Contains(c.Drop, 2) || !slices.Contains(c.KeepBase, 1) {
		t.Errorf("only the DD+ of France leaves: %v %v", c.Drop, c.KeepBase)
	}
	want("no better: it leaves", plan(src198("existing", "hevc", en, vff(1, "ddp", 6)), src198("q", "h264", en, vfq(1, "ddp"))), "q ddp VFQ")
	want("in the new picture", plan(src198("existing", "h264", en), src198("w", "hevc", en, vff(1, "truehd_atmos", 8), vfq(2, "ddp"))), "w ddp VFQ, w truehd_atmos VFF")
	want("your sound follows another picture", plan(src198("existing", "h264", en, vff(1, "truehd_atmos", 8)), src198("w", "hevc", en, vfq(1, "ddp"))), "w ddp VFQ, existing truehd_atmos VFF")
	// done once: the file that holds both is left alone
	if c := plan(src198("existing", "hevc", en, vfq(1, "ddp"), vff(2, "truehd_atmos", 8)), src198("q", "h264", en, vfq(1, "ddp"))); c != nil && c.VideoSource == "existing" && len(c.Donors) > 0 {
		t.Error("nothing to gain", c.Donors)
	}
}
