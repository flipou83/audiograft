package engine

import (
	"testing"

	"github.com/flipou83/audiograft/internal/arr"
	"github.com/flipou83/audiograft/internal/releases"
)

// Names of releases as they really look on indexers: does the program see a French sound in them?
func TestSimulationFrenchNames(t *testing.T) {
	cases := []struct {
		name string
		fr   bool
	}{
		{"La.Reine.des.neiges.2013.MULTi.VFF.2160p.UHD.BluRay.x265-FTMVP", true},
		{"Frozen.2013.MULTi.TRUEFRENCH.1080p.BluRay.x264-ROUGH", true},
		{"Frozen.2013.TRUEFRENCH.1080p.WEB-DL.DDP5.1.H264", true},
		{"Frozen.2013.FRENCH.1080p.BluRay.x264", true},
		{"Frozen.2013.VFQ.1080p.WEB.H264", true},
		{"Frozen.2013.VFI.1080p.WEB.H264", true},
		{"Frozen.2013.VF2.1080p.WEB.H264", true},
		{"Frozen.2013.VOF.1080p.WEB.H264", true},
		{"Frozen.2013.MULTi.VF2.2160p.HDR.x265", true},
		{"Frozen.2013.VOSTFR.1080p.BluRay.x264", false},
		{"Frozen.2013.FASTSUB.VOSTFR.1080p.WEB", false},
		{"Frozen.2013.1080p.BluRay.x264.DTS-HD.MA.5.1-GROUP", false},
		{"Frozen.2013.2160p.UHD.BluRay.REMUX.HEVC.TrueHD.Atmos.7.1-FGT", false},
		{"Frozen.2013.GERMAN.1080p.BluRay.x264", false},
		{"Frozen.2013.MULTi.2160p.WEB-DL.DV.HDR.H265", true},
		{"Frozen.2013.SUBFRENCH.1080p.WEB-DL", false},
	}
	for _, c := range cases {
		got := HasNeededLanguage(Rel{Title: c.name}, "eng", []string{"fra"})
		if got != c.fr {
			t.Errorf("%-75s French sound seen: %v, should be %v", c.name, got, c.fr)
		}
	}
}

// French films: the title that people really type in an indexer must be among the first ones tried.
func TestSimulationFrenchTitles(t *testing.T) {
	cases := []struct {
		m    arr.Meta
		want string
	}{
		{arr.Meta{Title: "Frozen", OrigTitle: "Frozen", Alt: []string{"Die Eiskönigin – Völlig unverfroren", "La Reine des neiges", "Frozen: Il regno di ghiaccio", "Холодное сердце"}}, "La Reine des neiges"},
		{arr.Meta{Title: "The Lion King", OrigTitle: "The Lion King", Alt: []string{"Der König der Löwen", "Le Roi lion", "Il re leone"}}, "Le Roi lion"},
		{arr.Meta{Title: "Up", OrigTitle: "Up", Alt: []string{"Là-haut", "Oben", "Up - Altas Aventuras"}}, "Là-haut"},
		{arr.Meta{Title: "Finding Nemo", OrigTitle: "Finding Nemo", Alt: []string{"Le Monde de Nemo", "Buscando a Nemo", "Procurando Nemo"}}, "Le Monde de Nemo"},
		{arr.Meta{Title: "Shrek", OrigTitle: "Shrek", Alt: []string{"Shrek 1"}}, "Shrek 1"},
		{arr.Meta{Title: "Inside Out", OrigTitle: "Inside Out", Alt: []string{"Vice-versa", "Del revés", "Alles steht Kopf"}}, "Vice-versa"},
		{arr.Meta{Title: "The Intouchables", OrigTitle: "Intouchables", Alt: []string{"Intouchables", "Aufbruch ins Leben"}}, "Intouchables"},
	}
	for _, c := range cases {
		m := c.m
		got := otherTitles(&m, 4)
		found := false
		for i, g := range got {
			if g == c.want && i < 2 {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: the French title %q is not among the first two: %v", c.m.Title, c.want, got)
		}
	}
}

func TestSimulationCuriosityClass(t *testing.T) {
	need := []string{"fra"}
	mk := func(title string) (Rel, releases.View) {
		r := Rel{Title: title}
		return r, releases.ParseTitle(title, nil, "eng", nil)
	}
	cases := []struct {
		title string
		want  int
	}{
		{"Frozen.2013.TRUEFRENCH.1080p.BluRay.x264.DTS", 0},
		{"Frozen.2013.MULTi.2160p.WEB-DL.DV.HDR.H265", 1},
		{"Frozen.2013.2160p.UHD.BluRay.REMUX.HEVC-GRP", 2},
		{"Frozen.2013.1080p.BluRay.x264.DTS-HD.MA.5.1-GRP", -1},
		{"Frozen.2013.1080p.WEB-DL.DDP5.1.Atmos.H264-GRP", -1},
	}
	for _, c := range cases {
		r, v := mk(c.title)
		if got := curiosityClass(r, v, "eng", need); got != c.want {
			t.Errorf("%s: class %d, wanted %d", c.title, got, c.want)
		}
	}
}
