package scoring

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/arr"
)

func cf(id int, name string, specs ...arr.Spec) arr.CustomFormat {
	return arr.CustomFormat{ID: id, Name: name, Specifications: specs}
}

func rule(impl string, value any, negate, required bool) arr.Spec {
	return arr.Spec{Name: impl, Implementation: impl, Negate: negate, Required: required, Fields: []arr.SpecField{{Name: "value", Value: value}}}
}

func TestBuildDiffAndTrust(t *testing.T) {
	cfs := []arr.CustomFormat{cf(1, "Upscaled", rule("ReleaseTitleSpecification", `\bup[ .]?scal(e|ed)\b`, false, false)),
		cf(2, "Remux 2160p", rule("ResolutionSpecification", 2160.0, false, true), rule("QualityModifierSpecification", 5.0, false, true))}
	prof := func(up int) []arr.QualityProfile {
		return []arr.QualityProfile{{ID: 7, Name: "Ultra", CutoffFormatScore: 100,
			FormatItems: []arr.FormatItem{{Format: 1, Name: "Upscaled", Score: up}, {Format: 2, Name: "Remux 2160p", Score: 500}}}}
	}
	a := Build(cfs, prof(-10000), map[string]string{"1": "English"})
	got, ok := LocalScore(a, "radarr", 7, Release{Title: "Film.2013.Upscale.2160p.BluRay.REMUX-GRP"})
	if !ok || got.Score != -9500 || strings.Join(got.Formats, ",") != "Remux 2160p,Upscaled" {
		t.Fatalf("score: %+v %v", got, ok)
	}
	if got, ok := LocalScore(a, "radarr", 7, Release{Title: "Film.2013.1080p.WEB-DL-GRP"}); !ok || got.Score != 0 {
		t.Fatalf("a release with no format must score 0: %+v %v", got, ok)
	}
	if _, ok := LocalScore(a, "radarr", 99, Release{Title: "x"}); ok {
		t.Fatal("an unknown profile cannot be scored")
	}
	if d := Diff(nil, a, "radarr"); len(d) != 1 || !strings.Contains(d[0], "first import") {
		t.Fatalf("first import: %v", d)
	}
	b := Build(cfs, prof(-1000), nil)
	d := Diff(a, b, "radarr")
	if len(d) != 1 || !strings.Contains(d[0], "'Upscaled' -10000 -> -1000") {
		t.Fatalf("diff: %v", d)
	}
	cfs2 := append([]arr.CustomFormat{}, cfs...)
	cfs2[0] = cf(1, "Upscaled", rule("ReleaseTitleSpecification", `\bupscaled\b`, false, false))
	if d := Diff(a, Build(cfs2, prof(-10000), nil), "radarr"); len(d) != 1 || !strings.Contains(d[0], "rules of custom format 'Upscaled' changed") {
		t.Fatalf("rules diff: %v", d)
	}
	if len(Diff(a, Build(cfs, prof(-10000), nil), "radarr")) != 0 {
		t.Fatal("identical copies must show no change")
	}
	// trust needs 10 checks and 95 % agreement
	for _, c := range []struct {
		acc  *Accuracy
		want bool
	}{{nil, false}, {&Accuracy{Checked: 9, Agree: 9}, false}, {&Accuracy{Checked: 20, Agree: 19}, true}, {&Accuracy{Checked: 20, Agree: 18}, false}} {
		a.Accuracy = c.acc
		if Trusted(a) != c.want {
			t.Errorf("Trusted(%+v) = %v", c.acc, !c.want)
		}
	}
}

type fakeSampler []Sample

func (f fakeSampler) SampleReleases(string, int) []Sample { return f }

func TestVerifySavesAccuracyAndExamples(t *testing.T) {
	s := &Store{Path: filepath.Join(t.TempDir(), "scoring.json")}
	cfs := []arr.CustomFormat{cf(1, "Upscaled", rule("ReleaseTitleSpecification", `upscale`, false, false))}
	_ = s.Update(func(d *Data) {
		d.Radarr = Build(cfs, []arr.QualityProfile{{ID: 7, Name: "P", FormatItems: []arr.FormatItem{{Format: 1, Score: -10000}}}}, nil)
	})
	var samples fakeSampler
	for i := 0; i < 12; i++ {
		samples = append(samples, Sample{Title: "Film.Upscale.2160p", Score: -10000, ProfileID: 7}, Sample{Title: "Film.1080p", Score: 0, ProfileID: 7})
	}
	samples = append(samples, Sample{Title: "Wrong.One", Score: 777, ProfileID: 7}) // Radarr says 777, the copy says 0
	checked, agree := s.Verify("radarr", samples, 300)
	if checked != 25 || agree != 24 {
		t.Fatalf("checked %d agree %d", checked, agree)
	}
	sn := s.Load().Radarr
	if !Trusted(sn) || len(sn.Accuracy.Examples) != 1 || sn.Accuracy.Examples[0].Arr != 777 || sn.Accuracy.Examples[0].Local != 0 {
		t.Fatalf("accuracy: %+v", sn.Accuracy)
	}
}
