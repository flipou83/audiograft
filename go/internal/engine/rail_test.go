//go:build cgo

package engine

import (
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/planner"
)

func railIDs(r *Rail) (s string) {
	for _, x := range r.Steps {
		s += x.ID + " "
	}
	return
}

func railBase(id string) (b struct {
	ID   string `json:"id"`
	Path string `json:"path"`
}) {
	b.ID = id
	return
}

// The bar holds the steps the film really goes through, never goes backwards, and ends with the last move.
func TestRailSteps(t *testing.T) {
	c, _ := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"integrity": config.Map{"new": true}})
	base := &media.Info{Size: 30e9, Duration: 7200, Video: &media.Video{Res: "2160p"}, Audio: []media.AudioTrack{{}}}
	donor := PlanDonor{ID: "b", Path: "/d/b.mkv", Tracks: make([]PlanTrack, 2)}
	dl := []PlanDownload{{}}
	lay := func(p StoredPlan) string {
		c.startRail("k", p, base, "/d/a.mkv", "/l/tmp.mkv")
		return railIDs(c.RailOf(Item{Key: "k"}))
	}
	if s := lay(StoredPlan{Base: railBase("a"), Donors: []PlanDonor{donor}, Downloads: dl}); s != "get unpack compare join video audio sync whole sound place " {
		t.Error(s)
	}
	if s := lay(StoredPlan{Base: railBase("existing"), Donors: []PlanDonor{donor}, Downloads: dl}); s != "get unpack compare join video audio sync sound place " {
		t.Error("the picture of your file stays: it is not read again:", s)
	}
	if s := lay(StoredPlan{Base: railBase("a")}); s != "join video whole sound place " {
		t.Error(s)
	}
	p := StoredPlan{Base: railBase("a"), Donors: []PlanDonor{donor}, Downloads: dl}
	lay(p)
	c.startParts("k", p, base, [][]int{{6, 6}})
	last, at := 0.0, 0
	see := func(want string) {
		t.Helper()
		r := c.RailOf(Item{Key: "k"})
		if r.Steps[r.At].ID != want || r.Pct < last || r.At < at || r.Pct >= 100 || r.ETA < 0 {
			t.Errorf("%s: %+v (before: %v at %d)", want, r, last, at)
		}
		last, at = r.Pct, r.At
	}
	c.Step("k", "Assembling the new file", 0)
	c.part("k", "Waiting for the assembly: number 1 of 2", partFinal, 0, "In the queue")
	see("join")
	c.part("k", "Assembling the new file", -1, 47.5, "Assembling")
	see("join")
	if r := c.RailOf(Item{Key: "k"}); r.Steps[r.At].Pct != 50 {
		t.Error("half of the assembly:", r.Steps[r.At])
	}
	c.Step("k", "Verifying the result", 10)
	c.part("k", "Verifying the video is bit-for-bit identical", 0, 65, "Verifying")
	see("video")
	c.part("k", "Verifying the added audio is bit-for-bit identical", 2, 75, "Verifying")
	c.part("k", "Verifying the added audio is bit-for-bit identical", 3, 75, "Verifying")
	see("audio")
	if r := c.RailOf(Item{Key: "k"}); r.Steps[r.At].Pct != 75 {
		t.Error("one track and a half of two:", r.Steps[r.At])
	}
	c.part("k", "Verifying sound alignment in the new file", 2, 90, "Checking the alignment")
	see("sync")
	c.part("k", "Waiting for the video check: number 1 of 1", partCheck, 0, "In the queue")
	see("sync")
	c.part("k", "Video check of the whole new film", partCheck, 50, "Checking")
	see("whole")
	c.part("k", "Verifying the added audio is bit-for-bit identical", 2, 60, "Verifying")
	see("whole")
	c.part("k", "Check of the added sound", partCheck, 99, "Checking")
	see("sound")
	c.part("k", "Replacing the file", -1, 95, "Putting in place")
	see("place")
	pace := map[string]float64{}
	if !c.DB.KVGet("rail_pace", &pace) || len(pace) < 5 {
		t.Error("nothing was learned:", pace)
	}
	c.endRail("k")
	if c.RailOf(Item{Key: "k"}) != nil {
		t.Error("the bar stays after the work")
	}
}

// The waits for a turn are not counted as work, and a slow step takes more of the next bar.
func TestRailLearns(t *testing.T) {
	r := &railState{at: -1, seen: map[int]bool{}, steps: []RailStep{{ID: "join", Secs: 10}, {ID: "video", Secs: 10}, {ID: "place", Secs: 10}}, kinds: []string{"join", "video", "place"}, sizes: []float64{10, 10, 1}}
	t0 := time.Now()
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }
	r.move("Assembling the new file", at(0))
	r.move("Waiting for the assembly: number 1 of 3", at(1))
	r.move("Assembling the new file", at(1000))
	l := r.move("Verifying the result", at(1099))
	if l["join"] != 10 {
		t.Error("100 s of work for 10 GB:", l)
	}
	l = r.move("Replacing the file", at(1119))
	if l["video"] != 2 {
		t.Error(l)
	}
	r.move(stepWatched, at(1120))
	if v := r.view(at(9000)); v.ETA > 10 {
		t.Error("the wait for somebody who is watching is no work:", v.ETA)
	}
}

// During the download, the bar already shows what comes after; another version begins another bar.
func TestRailDownload(t *testing.T) {
	c, _ := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"integrity": config.Map{"new": true}})
	it := Item{Key: "k", App: "radarr", Status: "running", Size: 20e9}
	eta := 600
	video := map[string]any{"video": planner.Vid{Res: "2160p"}}
	sound := map[string]any{"audio": map[string]any{"cls": "dd"}}
	a := &DlItem{GUID: "a", GB: 30, State: "run", Phase: "download", Pct: 50, ETA: &eta, Gives: []map[string]any{video}}
	b := &DlItem{GUID: "b", GB: 10, State: "wait", Gives: []map[string]any{sound}}
	c.setDlPlan("k", &DlOverview{Items: []*DlItem{a, b}})
	v := c.RailOf(it)
	if v == nil || railIDs(v) != "get unpack compare join video audio sync whole sound place " || v.At != 0 || v.Steps[0].Pct != 37.5 || v.ETA <= 600 {
		t.Fatalf("%+v", v)
	}
	a.State, a.Pct, b.State, b.Phase = "done", 100, "run", "post"
	w := c.RailOf(it)
	if w.At != 1 || w.Pct <= v.Pct || w.Steps[1].Pct != 75 {
		t.Fatalf("%+v", w)
	}
	b.State = "done"
	x := c.RailOf(it)
	if x.At != 2 || x.Pct < w.Pct {
		t.Fatalf("%+v", x)
	}
	c.startRail("k", StoredPlan{Base: railBase("a"), Donors: []PlanDonor{{Tracks: make([]PlanTrack, 1)}}, Downloads: []PlanDownload{{}}}, &media.Info{Size: 30e9, Duration: 7200})
	if y := c.RailOf(it); y.Pct < x.Pct {
		t.Errorf("the bar goes backwards when the assembly begins: %v then %v", x.Pct, y.Pct)
	}
	c.endRail("k")
	b.State, b.Err = "fail", "x"
	a.GUID, a.State, a.Pct, a.Phase = "z", "run", 10, "download"
	if z := c.RailOf(it); z.Pct >= x.Pct || z.At != 0 {
		t.Errorf("another version: %+v", z)
	}
}

// A card names the computer that really works on its film: during the comparison too, and nobody while the film waits.
func TestRailWhere(t *testing.T) {
	c, _ := newTestCtx(t)
	f := &c.farm
	f.ready(c)
	it := Item{Key: "k", App: "radarr", Status: "running", Path: "/l/x.mkv", Size: 20e9}
	c.setDlPlan("k", &DlOverview{Items: []*DlItem{{GUID: "a", GB: 30, State: "done", Pct: 100}}})
	c.filmFile("k", "/d/a.mkv")
	c.filmFile("k", "/d/b.mkv")
	where := func() string { return c.RailOf(it).Where }
	if w := where(); w != "" {
		t.Error("there is only one computer:", w)
	}
	f.nodes["attic"] = &farmNode{name: "attic", boot: "1"}
	if w := where(); w != "Audiograft" {
		t.Error("what is never shared is done here:", w)
	}
	r := &farmRun{ID: "1", Name: "align", Where: "attic", files: []string{"/d/a.mkv", "/d/b.mkv"}}
	f.runs["1"] = r
	c.railBy(r.files, "attic")
	if w := where(); w != "attic" {
		t.Error("two downloads compared elsewhere:", w)
	}
	r.Wait = true
	if w := where(); w != "" {
		t.Error("it waits for its turn on the disks:", w)
	}
	r.Wait = false
	f.runs["2"] = &farmRun{ID: "2", Name: "video", Where: "attic", Care: true, Pct: 63, File: "y.mkv", files: []string{"/l/y.mkv"}}
	if l := c.LibraryWorks(); len(l) != 1 || l[0].Who != "attic" || l[0].File != "y.mkv" {
		t.Error(l)
	}
	c.startRail("k", StoredPlan{Base: railBase("a"), Downloads: []PlanDownload{{}}}, nil, "/d/a.mkv")
	if s := c.RailOf(it).Steps[2]; s.ID != "compare" || len(s.By) != 1 || s.By[0] != "attic" {
		t.Errorf("who compared is forgotten: %+v", s)
	}
}
