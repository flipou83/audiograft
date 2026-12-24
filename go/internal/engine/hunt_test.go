package engine

import (
	"testing"

	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/planner"
)

func TestTheHuntFollowsWhatIsMissing(t *testing.T) {
	a := func(lang, cls string) media.AudioTrack { return media.AudioTrack{Lang: lang, Cls: cls, Channels: 6} }
	rel := func(title string, probed int, ts ...media.AudioTrack) huntVersion {
		return huntVersion{Rel{Title: title, Protocol: "usenet"}, ts, probed}
	}
	P := planner.Prefs{Audio: planner.AudioPrefs{Languages: []string{"eng"}}}
	cur := []media.AudioTrack{a("eng", "ac3")}
	vs := []huntVersion{
		rel("Film.DD5.1", 0, a("eng", "ac3")), // nothing to hope for
		rel("Film.DDP5.1", 0, a("eng", "ddp")),
		rel("Film.TrueHD.Atmos", 0, a("eng", "truehd_atmos")), // announced: the planner takes it, the hunt has nothing to do
		rel("Film.Unknown", 0),                                // no name of its language: not worth it
		rel("Film.TrueHD.7.1", 0, a("eng", "truehd")),         // another version names TrueHD Atmos: this one is plain
		rel("Film.DDP5.1.big", 0, a("eng", "ddp")),
	}
	vs[5].r.Size, vs[1].r.Size = 9, 4
	// the film exists in Atmos and nobody names a DD+ Atmos: a plain DD+ may hide it, the smallest first
	if got := huntOrder(cur, vs, P, "eng"); len(got) != 2 || got[0] != 1 || got[1] != 5 {
		t.Fatalf("order %v", got)
	}
	// no version says Atmos: nothing is hidden
	if got := huntOrder(cur, vs[:2], P, "eng"); len(got) != 0 {
		t.Fatalf("order %v", got)
	}
	// a version that could not be downloaded proves nothing, one that was read does
	vs[2].probed = 2
	if got := huntOrder(cur, vs, P, "eng"); len(got) != 0 {
		t.Fatalf("order %v", got)
	}
	vs[2].probed, vs[1].audio, vs[1].probed = reallyRead, []media.AudioTrack{a("eng", "ddp_atmos")}, reallyRead
	if got := huntOrder(cur, vs, P, "eng"); len(got) != 0 {
		t.Fatalf("the best is known, yet it goes on: %v", got)
	}
}
