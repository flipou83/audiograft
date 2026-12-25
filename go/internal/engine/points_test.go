//go:build cgo

package engine

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/scoring"
)

func TestThePointsWithoutTheTag(t *testing.T) {
	c, dir := newTestCtx(t)
	c.Scoring = &scoring.Store{Path: filepath.Join(dir, "sc.json")}
	word := func(id int, name, re string) scoring.Format {
		return scoring.Format{ID: id, Name: name, Specs: []scoring.Spec{{Name: name, Impl: "ReleaseTitleSpecification", Fields: map[string]any{"value": re}}}}
	}
	_ = c.Scoring.Update(func(d *scoring.Data) {
		d.Radarr = &scoring.Snapshot{Formats: []scoring.Format{word(1, "Tag", `\bAudioGraft\b`), word(2, "HDR", `\bHDR\b`), word(3, "TrueHD", `TrueHD`)},
			Profiles: []scoring.Profile{{ID: 4, Name: "Films", Cutoff: 10000, Scores: map[string]int{"1": 9000, "2": 500, "3": -100}}}}
	})
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "Film", "path": "/m/Film (2020) HDR TrueHD 7.1.AudioGraft-GRP.mkv", "profile_id": 4, "arr_score": 9400})
	c.DB.UpsertItem("radarr:2", F{"app": "radarr", "title": "Other", "path": "/m/Other.mkv", "profile_id": 4})
	c.DB.SaveRelease("radarr:1", Rel{GUID: "a", Title: "Film.2020.HDR-X", CFScore: 1500})
	c.DB.SaveRelease("radarr:1", Rel{GUID: "b", Title: "Film.2020-Y", CFScore: 20})
	before := c.Cfg.Get()
	s := c.PointsText()
	for _, w := range []string{"'Films' (2 files, minimum 0, stops looking at 10000): Tag +9000 · HDR +500 · TrueHD -100", "1 finished files; without the tag, 1 would be worth less",
		"now 9400, without the tag 400 [HDR, TrueHD], best online 1500 ('Film.2020.HDR-X')"} {
		if !strings.Contains(s, w) {
			t.Fatalf("%q is missing in:\n%s", w, s)
		}
	}
	if config.Str(before, "after.name_tag") != config.Str(c.Cfg.Get(), "after.name_tag") {
		t.Fatal("it only reads")
	}
}
