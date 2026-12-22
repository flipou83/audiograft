package engine

import (
	"math"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/planner"
)

// The limit is on the VIDEO of the Remux: its size minus the sound, never the whole file.
func TestRemuxLimitCountsOnlyTheVideo(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Open(dir + "/settings.json")
	db, err := OpenDB(dir + "/e.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	c := NewCtx(cfg, db, nil)
	db.SaveRelease("k", Rel{GUID: "g", Title: "Film.2001.1080p.BluRay.REMUX.AVC.TrueHD.Atmos-GRP", Size: 30 * GB, Protocol: "usenet"})
	caps := c.RemuxCaps("k", &planner.Source{Duration: 7200}, c.EffectivePrefs(Item{}), c.Config())
	ci, ok := caps["1080p"]
	whole := 30.0 * GB * 8 / 7200 / 1000 // kb/s of the whole file
	if !ok || ci.Ref >= whole-4000 || math.Abs(ci.Cap-ci.Ref/2) > 1 {
		t.Fatalf("%v %+v (whole file %.0f kb/s)", ok, ci, whole)
	}
}
