//go:build cgo

package engine

import (
	"reflect"
	"testing"

	"github.com/flipou83/audiograft/internal/planner"
)

func TestRenumberForStash(t *testing.T) {
	plan := &planner.Combo{
		Donors: []planner.Donor{{Source: "g1", Tracks: []int{3, 1}}},
		Order:  []planner.OrderItem{{Src: "g1", Ordinal: 3}, {Src: "existing", Ordinal: 0}, {Src: "g1", Ordinal: 1}},
	}
	real := map[string]*Real{"g1": {OrdMap: map[int]int{1: 0, 3: 1}}}
	np := renumberForStash(plan, real)
	if !reflect.DeepEqual(np.Donors[0].Tracks, []int{1, 0}) {
		t.Fatalf("%v", np.Donors[0].Tracks)
	}
	want := []planner.OrderItem{{Src: "g1", Ordinal: 1}, {Src: "existing", Ordinal: 0}, {Src: "g1", Ordinal: 0}}
	if !reflect.DeepEqual(np.Order, want) {
		t.Fatalf("%v", np.Order)
	}
	if plan.Donors[0].Tracks[0] != 3 || plan.Order[0].Ordinal != 3 {
		t.Fatal("the original plan must not change")
	}
	if renumberForStash(plan, map[string]*Real{"g1": {}}) != plan {
		t.Fatal("no stash: same plan")
	}
}

func TestMergeKeep(t *testing.T) {
	if g := mergeKeep([]int{2, 0}, []int{3, 2, 9, -1}, 5); !reflect.DeepEqual(g, []int{0, 2, 3}) {
		t.Fatal(g)
	}
}
