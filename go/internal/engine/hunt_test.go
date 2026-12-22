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
		rel("Film.DD5.1", 0, a("eng", "ac3")),  // nothing to hope for
		rel("Film.DDP5.1", 0, a("eng", "ddp")), // better than what there is
		rel("Film.TrueHD.Atmos", 0, a("eng", "truehd_atmos")),
		rel("Film.Unknown", 0),                   // no name of its language: not worth it
		rel("Film.Measured", 2, a("eng", "ddp")), // already checked: plain DD+ is now certain
	}
	if got := huntOrder(cur, vs, P, "eng"); len(got) != 2 || got[0] != 2 || got[1] != 1 {
		t.Fatalf("order %v", got)
	}
	// before anything was measured, a DD+ is a gain by itself
	if got := huntOrder(cur, vs[:4], P, "eng"); len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Fatalf("order %v", got)
	}
	best := []media.AudioTrack{a("eng", "truehd_atmos"), a("eng", "dts_x"), a("eng", "ddp_atmos")}
	if got := huntOrder(best, vs, P, "eng"); len(got) != 0 {
		t.Fatalf("the best is there, yet it goes on: %v", got)
	}
}
