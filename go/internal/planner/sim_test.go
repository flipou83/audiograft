package planner

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"reflect"
	"strings"
	"testing"
)

// Simulation: thousands of invented situations (the real recorded cases, with videos and tracks shuffled and changed at
// random). Whatever happens, some rules must always hold.
func TestSimulationRulesAlwaysHold(t *testing.T) {
	f, err := os.Open("testdata/golden_planner.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zr, _ := gzip.NewReader(f)
	var cases []goldenCase
	if err := json.NewDecoder(zr).Decode(&cases); err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewSource(42))
	resL := []string{"2160p", "1080p", "720p", "480p"}
	codL := []string{"av1", "hevc", "h264"}
	bad := map[string]int{}
	var ex = map[string]string{}
	note := func(k, d string) {
		bad[k]++
		if ex[k] == "" {
			ex[k] = d
		}
	}
	runs := 0
	for iter := 0; iter < 6000; iter++ {
		c := cases[rng.Intn(len(cases))]
		cur := c.Current.source()
		var cands []*Source
		for _, g := range c.Candidates {
			cands = append(cands, g.source())
		}
		for _, s := range cands {
			if rng.Intn(3) == 0 {
				s.Video.Res = resL[rng.Intn(len(resL))]
			}
			if rng.Intn(3) == 0 {
				s.Video.Codec = codL[rng.Intn(len(codL))]
			}
			if rng.Intn(3) == 0 {
				s.Video.DV, s.Video.HDR10Plus = rng.Intn(2) == 0, rng.Intn(2) == 0
			}
			if rng.Intn(3) == 0 {
				s.Video.KBPS = rng.Intn(60000)
			}
			if rng.Intn(6) == 0 && len(s.Tracks) > 0 {
				s.Tracks = s.Tracks[:rng.Intn(len(s.Tracks))] // a release with less (or no) sound
			}
			if rng.Intn(8) == 0 {
				s.Tracks = nil
			}
		}
		rng.Shuffle(len(cands), func(i, j int) { cands[i], cands[j] = cands[j], cands[i] })
		if rng.Intn(10) == 0 && len(cands) > 0 {
			cands = append(cands, cands[0]) // the same release twice
		}
		P := c.Prefs
		P.Video.VideoFirst = rng.Intn(4) != 0
		o := Options{NoRemux: rng.Intn(2) == 0}
		if len(cur.Tracks) == 0 && rng.Intn(2) == 0 {
			continue
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					note("panic", fmt.Sprint(r))
				}
			}()
			runs++
			plan, _ := Plan(P, c.Orig, cur, cands, o)
			again, _ := Plan(P, c.Orig, cur, cands, o)
			if !reflect.DeepEqual(plan, again) {
				note("not deterministic", cur.Title)
			}
			if plan == nil {
				return
			}
			byID := map[string]*Source{cur.ID: cur}
			for _, s := range cands {
				byID[s.ID] = s
			}
			v := byID[plan.VideoSource]
			if v == nil {
				note("unknown video source", plan.VideoSource)
				return
			}
			if v != cur && len(v.VideoBlocked) > 0 {
				note("blocked video used", v.Title)
			}
			curOK, _, _ := VideoRows(P, "", cur.Video, true) // a current video that the profile refuses may be replaced by anything
			known := v.Video.Res != "" && v.Video.Codec != ""
			if cur.Video.Res == "2160p" && (strings.Contains(cur.Title, "1080p") || strings.Contains(cur.Title, "720p")) {
				curOK = false // the name says 1080p but the video claims 4K: a fake 4K, the planner is right to replace it
			}
			if v != cur && curOK && known && P.Video.VideoFirst && resRank[v.Video.Res] < resRank[cur.Video.Res] {
				note("lower resolution taken with video first", fmt.Sprintf("%s %s -> %s", cur.Title, cur.Video.Res, v.Video.Res))
			}
			if v != cur && curOK && known && P.Video.VideoFirst && compareVideo(P, v.Video, cur.Video) < 0 && resRank[cur.Video.Res] > 0 {
				var tr []string
				o2 := o
				o2.Trace = &tr
				Plan(P, c.Orig, cur, cands, o2)
				note("worse video than the current one taken with video first", fmt.Sprintf("%s: %+v -> %+v | id=%s kind=%q blocked=%v cur=%s switchEd=%v | %v | %d cands", cur.Title, cur.Video, v.Video, v.ID, v.Kind, v.VideoBlocked, cur.ID, plan.Edition, tr, len(cands)))
			}
			if v != cur && o.NoRemux && IsUntouchedDisc(v.Title, v.Video) {
				note("remux taken although refused", v.Title)
			}
			for _, k := range plan.KeepBase {
				if k < 0 || k >= len(byID[plan.VideoSource].Tracks) && v == cur && k >= len(cur.Tracks) {
					note("kept track out of range", fmt.Sprint(k))
				}
			}
			for _, d := range plan.Donors {
				ds := byID[d.Source]
				if ds == nil {
					note("unknown donor", d.Source)
					continue
				}
				if len(d.Tracks) == 0 {
					note("donor without tracks", d.Source)
				}
				for _, tr := range d.Tracks {
					if tr < 0 || tr >= len(ds.Tracks) {
						note("donor track out of range", fmt.Sprintf("%s ordinal %d of %d", d.Source, tr, len(ds.Tracks)))
					}
				}
			}
			if len(plan.Order) > 0 && len(plan.Order) != len(plan.FinalAudio) {
				note("order and final sound differ", fmt.Sprintf("%d vs %d", len(plan.Order), len(plan.FinalAudio)))
			}
		}()
	}
	t.Logf("%d simulations", runs)
	for k, n := range bad {
		t.Errorf("RULE BROKEN %q x%d, e.g. %s", k, n, ex[k])
	}
}
