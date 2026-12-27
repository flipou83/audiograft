//go:build cgo

package engine

import (
	"fmt"
	"testing"

	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/mux"
)

func TestTheTwoFrenchSoundsHaveTheirNames(t *testing.T) {
	base := &media.Info{Audio: []media.AudioTrack{{Ordinal: 0, Cls: "truehd_atmos", Channels: 8, Lang: "eng"}, {Ordinal: 1, Cls: "truehd_atmos", Channels: 8, Lang: "fra", Title: "Atmos"}}}
	a := &assembly{baseInfo: base, donorCh: [][]int{{0, 6}}}
	a.plan.Keep = []int{0, 1}
	a.plan.Donors = []PlanDonor{{Tracks: []PlanTrack{{Ordinal: 1, Lang: "fra", Cls: "ddp"}}}}
	spec := mux.Spec{BaseNames: map[int]string{0: base.Audio[0].StandardName(), 1: base.Audio[1].StandardName()}, BaseLangs: map[int]string{}, Donors: []mux.Donor{{Name: []string{"Français (Québec) DD+ 5.1"}}}}
	a.tellFrench(&spec)
	if got := fmt.Sprint(spec.BaseNames[0], " | ", spec.BaseNames[1], " | ", spec.Donors[0].Name[0]); got != "English TrueHD Atmos 7.1 | Français (France) TrueHD Atmos 7.1 | Français (Québec) DD+ 5.1" {
		t.Fatal(got)
	}
	spec.Donors[0].Name[0], spec.BaseNames[1] = "Français DD+ 5.1", "Français TrueHD Atmos 7.1" // nobody knows which: nothing is made up
	a.tellFrench(&spec)
	if spec.BaseNames[1] != "Français TrueHD Atmos 7.1" || spec.Donors[0].Name[0] != "Français DD+ 5.1" {
		t.Fatal(spec.BaseNames, spec.Donors[0].Name)
	}
}

// The history tells a Québec track from one of France: it is another sound, not the same one kept.
func TestTheHistoryNamesTheQuebecSound(t *testing.T) {
	a := media.AudioTrack{Lang: "fra", Cls: "ddp", Channels: 6, Title: "Français (Québec) DD+ 5.1"}
	b := media.AudioTrack{Lang: "fra", Cls: "ddp", Channels: 6, Title: "Français (France) DD+ 5.1"}
	if labTrack(a) != "fra ddp 5.1 VFQ" || labTrack(b) != "fra ddp 5.1" {
		t.Fatal(labTrack(a), labTrack(b))
	}
}
