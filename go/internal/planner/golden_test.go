package planner

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/media"
)

type goldenSource struct {
	ID           string             `json:"id"`
	Title        string             `json:"title"`
	Video        map[string]any     `json:"video"`
	Tracks       []media.AudioTrack `json:"tracks"`
	SizeGB       float64            `json:"size_gb"`
	Penalty      float64            `json:"penalty"`
	Raw          map[string]any     `json:"raw"`
	VideoBlocked []string           `json:"video_blocked"`
	Duration     *float64           `json:"duration"`
}

type goldenCase struct {
	Prefs      Prefs          `json:"prefs"`
	Orig       string         `json:"orig"`
	Current    goldenSource   `json:"current"`
	Candidates []goldenSource `json:"candidates"`
	Opts       struct {
		Scorer    bool    `json:"scorer"`
		ArrWeight float64 `json:"arr_weight"`
		MinScore  *int    `json:"min_score"`
		NoLower   bool    `json:"no_lower"`
		SizeCaps  map[string]struct {
			Ref float64 `json:"ref"`
		} `json:"size_caps"`
	} `json:"opts"`
	Want struct {
		Plan  map[string]any `json:"plan"`
		Why   string         `json:"why"`
		Trace []string       `json:"trace"`
	} `json:"want"`
}

func (g goldenSource) source() *Source {
	str := func(k string) string { s, _ := g.Video[k].(string); return s }
	num := func(k string) int { f, _ := g.Video[k].(float64); return int(f) }
	truthy := func(k string) bool {
		switch v := g.Video[k].(type) {
		case nil:
			return false
		case bool:
			return v
		}
		return true
	}
	s := &Source{ID: g.ID, Title: g.Title, Tracks: g.Tracks, SizeGB: g.SizeGB, Penalty: g.Penalty, VideoBlocked: g.VideoBlocked,
		Video: Vid{Codec: str("codec"), Res: str("res"), HDR: str("hdr"), Edition: str("edition"), KBPS: num("kbps"), DV: truthy("dv"), HDR10Plus: truthy("hdr10plus")}}
	if f, ok := g.Raw["customFormatScore"].(float64); ok {
		v := int(f)
		s.CFScore = &v
	}
	if g.Duration != nil {
		s.Duration = *g.Duration
	}
	return s
}

// the stand-in for Radarr/Sonarr used by gen_golden_planner.py (same formula)
func fakeArr(id string, tracks []media.AudioTrack) *int {
	s := len(id) * 7
	for _, t := range tracks {
		s += legacyRank[t.Cls]*50 + t.Channels*3 + t.Bitrate/100000
	}
	if s%11 == 0 {
		return nil
	}
	v := s - 400
	return &v
}

// dropNulls removes null values so that "absent" and "null" compare equal.
func dropNulls(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, e := range x {
			if e != nil {
				out[k] = dropNulls(e)
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = dropNulls(e)
		}
		return out
	}
	return v
}

// Two thousand libraries and what the planner decided for each: a change in the code that is not meant to change a decision
// changes nothing here. After a change that is meant: UPDATE_GOLDEN=1 go test ./internal/planner -run TestPlannerDecides
func TestPlannerDecides(t *testing.T) {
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
	if len(cases) < 2000 {
		t.Fatalf("only %d golden cases", len(cases))
	}
	update := os.Getenv("UPDATE_GOLDEN") != ""
	bad, withPlan, withArr, withTrace := 0, 0, 0, 0
	for n, c := range cases {
		cur := c.Current.source()
		var cands []*Source
		for _, g := range c.Candidates {
			cands = append(cands, g.source())
		}
		o := Options{ArrWeight: c.Opts.ArrWeight, MinScore: c.Opts.MinScore, NoLower: c.Opts.NoLower}
		if c.Opts.Scorer {
			o.Scorer = func(src *Source, tracks []media.AudioTrack) (*int, string) { return fakeArr(src.ID, tracks), "x" }
		} else {
			o.ArrWeight = 0
		}
		if c.Opts.SizeCaps != nil {
			o.SizeCaps = map[string]float64{}
			for k, v := range c.Opts.SizeCaps {
				o.SizeCaps[k] = v.Ref
			}
		}
		var trace []string
		o.Trace = &trace
		c.Prefs.Audio.First = "channels" // (what they were worked out with)
		plan, why := Plan(c.Prefs, c.Orig, cur, cands, o)

		var gotPlan map[string]any
		if plan != nil {
			b, _ := json.Marshal(plan)
			_ = json.Unmarshal(b, &gotPlan)
			withPlan++
			if _, ok := gotPlan["arr_score"]; ok {
				withArr++
			}
		}
		if len(trace) > 3 {
			withTrace++
		}
		if update {
			cases[n].Want.Plan, cases[n].Want.Why, cases[n].Want.Trace = gotPlan, why, trace
			continue
		}
		wantPlan := c.Want.Plan
		problem := ""
		switch {
		case why != c.Want.Why:
			problem = fmt.Sprintf("why:\n  go     %q\n  want %q", why, c.Want.Why)
		case !reflect.DeepEqual(dropNulls(gotPlan), dropNulls(wantPlan)) && !(gotPlan == nil && wantPlan == nil):
			gb, _ := json.Marshal(dropNulls(gotPlan))
			wb, _ := json.Marshal(dropNulls(wantPlan))
			problem = fmt.Sprintf("plan:\n  go     %s\n  want %s", gb, wb)
		case !reflect.DeepEqual(trace, c.Want.Trace):
			problem = "trace:\n  go     " + strings.Join(trace, "\n         ") + "\n  want " + strings.Join(c.Want.Trace, "\n         ")
		}
		if problem != "" {
			bad++
			if bad <= 3 {
				t.Errorf("case %d differs, %s", n, problem)
			}
		}
	}
	if update {
		w, err := os.Create("testdata/golden_planner.json.gz")
		if err != nil {
			t.Fatal(err)
		}
		defer w.Close()
		zw, _ := gzip.NewWriterLevel(w, 9)
		if err := json.NewEncoder(zw).Encode(cases); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if bad > 0 {
		t.Fatalf("%d of %d cases differ", bad, len(cases))
	}
	// a test that never sees a plan, a predicted score or an explanation proves nothing
	if withPlan < 400 || withArr < 200 || withTrace < 1500 {
		t.Fatalf("golden data too poor: %d plans, %d with a predicted score, %d traces", withPlan, withArr, withTrace)
	}
	t.Logf("%d cases unchanged (%d plans, %d with a predicted Radarr/Sonarr score)", len(cases), withPlan, withArr)
}

// legacyRank holds the values the Python reference gave the audio kinds (the order has since changed: Opus now comes after
// DD+), because the fake scores of these tests count them.
var legacyRank = map[string]int{"truehd_atmos": 9, "dts_x": 8, "truehd": 7, "dtshd_ma": 7, "flac": 6, "pcm": 6, "ddp_atmos": 5,
	"dtshd_hra": 4, "ddp": 3, "dts": 2, "ac3": 2, "aac": 1, "opus": 1, "mp3": 0}
