package scoring_test

import (
	"compress/gzip"
	"encoding/json"
	"os"
	"reflect"
	"strconv"
	"testing"

	"github.com/flipou83/audiograft/internal/penalties"
	"github.com/flipou83/audiograft/internal/releases"
	"github.com/flipou83/audiograft/internal/scoring"
)

type golden struct {
	Cases []struct {
		Title     string   `json:"title"`
		Size      *int64   `json:"size"`
		Languages []string `json:"languages"`
		Flags     *int     `json:"flags"`
		App       string   `json:"app"`
	} `json:"cases"`
	Snapshots map[string]*scoring.Snapshot `json:"snapshots"`
	Results   map[string][]map[string]*struct {
		Score   int      `json:"score"`
		Formats []string `json:"formats"`
	} `json:"-"`
	Penalties []struct {
		Release struct {
			Title         string `json:"title"`
			CustomFormats []struct {
				Name string `json:"name"`
			} `json:"customFormats"`
			Score *float64 `json:"customFormatScore"`
		} `json:"release"`
		Settings penalties.Settings                `json:"settings"`
		Video    struct{ Res, Hdr, Source string } `json:"video"`
		Out      []string                          `json:"out"`
	} `json:"penalties"`
	PenaltyScores map[string]int `json:"penalty_scores"`
}

func load(t *testing.T) (*golden, map[string][]map[string]*struct {
	Score   int      `json:"score"`
	Formats []string `json:"formats"`
}) {
	f, err := os.Open("../../testdata/golden_scoring.json.gz")
	if err != nil {
		t.Skip("no golden file: run python3 go/testdata/gen_golden_scoring.py")
	}
	defer f.Close()
	z, _ := gzip.NewReader(f)
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(z).Decode(&raw); err != nil {
		t.Fatal(err)
	}
	g := &golden{}
	b, _ := json.Marshal(raw)
	if err := json.Unmarshal(b, g); err != nil {
		t.Fatal(err)
	}
	res := map[string][]map[string]*struct {
		Score   int      `json:"score"`
		Formats []string `json:"formats"`
	}{}
	for k, v := range raw {
		if len(k) > 8 && k[:8] == "results-" {
			var r []map[string]*struct {
				Score   int      `json:"score"`
				Formats []string `json:"formats"`
			}
			if err := json.Unmarshal(v, &r); err != nil {
				t.Fatal(err)
			}
			res[k[8:]] = r
		}
	}
	return g, res
}

// System A only uses expressions Go can read: every answer (including "cannot tell") must equal Python's.
// System B also has look-around expressions: Go must then say "cannot tell" or give Python's answer, never a different one.
func TestLocalScoreMatchesPython(t *testing.T) {
	g, res := load(t)
	for _, key := range []string{"A-radarr", "A-sonarr", "B-radarr", "B-sonarr"} {
		sn := g.Snapshots[key]
		app := key[2:]
		exact := key[0] == 'A'
		same, unknown, bad, total, known := 0, 0, 0, 0, 0
		for i, c := range g.Cases {
			if c.App != app {
				continue
			}
			for pid, want := range res[key][i] {
				id, _ := strconv.Atoi(pid)
				got, ok := scoring.LocalScore(sn, app, id, scoring.Release{Title: c.Title, Size: c.Size, Languages: c.Languages, Flags: c.Flags})
				total++
				if want != nil {
					known++
				}
				switch {
				case want == nil && !ok:
					same++
				case want != nil && ok && got.Score == want.Score && reflect.DeepEqual(got.Formats, want.Formats):
					same++
				case want != nil && !ok && !exact:
					unknown++
				default:
					bad++
					if bad <= 6 {
						t.Errorf("%s profile %s %q size=%v langs=%v flags=%v:\n go: %+v ok=%v\n py: %+v", key, pid, c.Title, c.Size, c.Languages, c.Flags, got, ok, want)
					}
				}
			}
		}
		t.Logf("%s: %d answers (%d with a real score in Python), %d identical, %d \"cannot tell\" where Python could, %d different", key, total, known, same, unknown, bad)
		if known < 1500 {
			t.Errorf("%s: the test is hollow, Python itself answered only %d of %d", key, known, total)
		}
		if key[0] == 'B' && unknown == 0 {
			t.Errorf("%s: look-around rules should make Go say \"cannot tell\" at least once", key)
		}
		if bad > 0 {
			t.Errorf("%s: %d answers differ from Python", key, bad)
		}
	}
}

func TestPenaltiesMatchPython(t *testing.T) {
	g, _ := load(t)
	bad := 0
	for _, c := range g.Penalties {
		var cf []string
		for _, x := range c.Release.CustomFormats {
			cf = append(cf, x.Name)
		}
		v := releases.View{Video: releases.VideoGuess{Res: c.Video.Res, HDR: c.Video.Hdr, Source: c.Video.Source}}
		got := penalties.VideoBlockReasons(c.Settings, penalties.Release{Title: c.Release.Title, CustomFormats: cf, Score: c.Release.Score}, v, g.PenaltyScores)
		if len(got) == 0 && len(c.Out) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, c.Out) {
			bad++
			if bad <= 6 {
				t.Errorf("%q: go %v, py %v", c.Release.Title, got, c.Out)
			}
		}
	}
	if bad > 0 {
		t.Errorf("%d penalty answers differ from Python (of %d)", bad, len(g.Penalties))
	}
}
