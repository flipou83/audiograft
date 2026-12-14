package releases_test

import (
	"compress/gzip"
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/releases"
	"github.com/flipou83/audiograft/internal/titles"
)

type goldenCase struct {
	Title     string          `json:"title"`
	Languages json.RawMessage `json:"languages"`
	Original  string          `json:"original"`
	CF        []string        `json:"cf"`
	View      struct {
		Video struct{ Codec, Res, Hdr string }
		Audio []struct {
			Cls       string
			Channels  int
			Lang      string
			Confirmed bool
			Features  []string
		}
		Multi bool
	} `json:"view"`
	Remux   bool   `json:"remux"`
	Edition string `json:"edition"`
	Compose []struct {
		Tracks []struct {
			Cls      string
			Channels int
			Bitrate  int
		}
		Kinds int
		Title string
	} `json:"compose"`
}

func load(t *testing.T) []goldenCase {
	f, err := os.Open("../../testdata/golden_names.json.gz")
	if err != nil {
		t.Skip("no golden file: run python3 go/testdata/gen_golden.py")
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	var cases []goldenCase
	if err := json.NewDecoder(z).Decode(&cases); err != nil {
		t.Fatal(err)
	}
	return cases
}

func langNames(raw json.RawMessage) []string {
	var items []any
	if json.Unmarshal(raw, &items) != nil {
		return nil
	}
	var out []string
	for _, it := range items {
		switch x := it.(type) {
		case string:
			out = append(out, x)
		case map[string]any:
			s, _ := x["name"].(string)
			out = append(out, s)
		}
	}
	return out
}

// The Go reading of every release name must equal the Python one.
func TestParseTitleMatchesPython(t *testing.T) {
	bad := 0
	for _, c := range load(t) {
		v := releases.ParseTitle(c.Title, langNames(c.Languages), c.Original, c.CF)
		if v.Video.Codec != c.View.Video.Codec || v.Video.Res != c.View.Video.Res || v.Video.HDR != c.View.Video.Hdr || v.Multi != c.View.Multi {
			bad++
			if bad <= 8 {
				t.Errorf("%q video/multi: go %+v %v, py %+v %v", c.Title, v.Video, v.Multi, c.View.Video, c.View.Multi)
			}
			continue
		}
		if len(v.Audio) != len(c.View.Audio) {
			bad++
			if bad <= 8 {
				t.Errorf("%q audio count: go %d, py %d", c.Title, len(v.Audio), len(c.View.Audio))
			}
			continue
		}
		for i, a := range c.View.Audio {
			g := v.Audio[i]
			if g.Cls != a.Cls || g.Channels != a.Channels || g.Lang != a.Lang || g.Confirmed != a.Confirmed || !reflect.DeepEqual(g.Features, a.Features) {
				bad++
				if bad <= 8 {
					t.Errorf("%q audio: go %+v, py %+v", c.Title, g, a)
				}
			}
		}
		if releases.IsRemux(c.Title) != c.Remux || media.EditionOf(c.Title) != c.Edition {
			bad++
			if bad <= 8 {
				t.Errorf("%q remux/edition differ", c.Title)
			}
		}
	}
	if bad > 0 {
		t.Errorf("%d names differ from Python", bad)
	}
}

// The file names Audiograft invents must equal the Python ones, character for character.
func TestComposeTitleMatchesPython(t *testing.T) {
	bad := 0
	for _, c := range load(t) {
		for _, k := range c.Compose {
			var tr []titles.Track
			for _, x := range k.Tracks {
				tr = append(tr, titles.Track{Cls: x.Cls, Channels: x.Channels, Bitrate: x.Bitrate})
			}
			if got := titles.ComposeTitle(c.Title, tr, k.Kinds); got != k.Title {
				bad++
				if bad <= 8 {
					t.Errorf("compose %q kinds=%d\n go: %q\n py: %q", c.Title, k.Kinds, got, k.Title)
				}
			}
		}
	}
	if bad > 0 {
		t.Errorf("%d composed names differ from Python", bad)
	}
}
