package engine

import (
	"reflect"
	"testing"

	"github.com/flipou83/audiograft/internal/planner"
)

// A plan that reorders the sound (French first, say) must be checked where the tracks really are in the new file.
func TestOutputPositionsFollowThePlanOrder(t *testing.T) {
	var p StoredPlan
	p.Base.ID = "existing"
	p.Keep = []int{0, 1}
	var d PlanDonor
	d.ID = "donor"
	d.Tracks = []PlanTrack{{Ordinal: 3}, {Ordinal: 5}}
	p.Donors = []PlanDonor{d}
	k, dp := outputPositions(p)
	if !reflect.DeepEqual(k, []int{0, 1}) || !reflect.DeepEqual(dp, [][]int{{2, 3}}) {
		t.Fatalf("plain order: %v %v", k, dp)
	}
	p.Order = []planner.OrderItem{{Src: "donor", Ordinal: 5}, {Src: "existing", Ordinal: 0}, {Src: "donor", Ordinal: 3}, {Src: "existing", Ordinal: 1}}
	k, dp = outputPositions(p)
	if !reflect.DeepEqual(k, []int{1, 3}) || !reflect.DeepEqual(dp, [][]int{{2, 0}}) {
		t.Fatalf("reordered: %v %v", k, dp)
	}
	p.Order[0].Src = "nobody" // an order that does not match: plain order
	k, _ = outputPositions(p)
	if !reflect.DeepEqual(k, []int{0, 1}) {
		t.Fatalf("mismatch: %v", k)
	}
}
