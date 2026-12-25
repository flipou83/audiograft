package engine

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/flipou83/audiograft/internal/clients"
)

func ip(n int) *int { return &n }

// Real-life file lists of a finished download: the right video must be picked, never a sample or an extra.
func TestSimulationPickFile(t *testing.T) {
	big, mid, small := int64(60e9), int64(20e9), int64(300e6)
	movie := Item{App: "radarr"}
	ep := func(s, e int) Item { return Item{App: "sonarr", Season: ip(s), Episode: ip(e)} }
	cases := []struct {
		name  string
		files []clients.File
		item  Item
		want  string
		fail  bool
	}{
		{"movie with a sample", []clients.File{{Name: "m.mkv", Size: big}, {Name: "Sample/sample.mkv", Size: small}, {Name: "m.nfo", Size: 1}}, movie, "m.mkv", false},
		{"movie and its trailer", []clients.File{{Name: "Movie.mkv", Size: big}, {Name: "Extras/Trailer.mkv", Size: small}}, movie, "Movie.mkv", false},
		{"upper case extension", []clients.File{{Name: "M.MKV", Size: big}}, movie, "M.MKV", false},
		{"mp4 and m2ts", []clients.File{{Name: "a.mp4", Size: mid}, {Name: "BDMV/STREAM/00000.m2ts", Size: big}}, movie, "BDMV/STREAM/00000.m2ts", false},
		{"only an iso", []clients.File{{Name: "movie.iso", Size: big}}, movie, "", true},
		{"nothing", nil, movie, "", true},
		{"season pack S01E01 vs S01E10", []clients.File{{Name: "Show.S01E10.mkv", Size: mid}, {Name: "Show.S01E01.mkv", Size: mid}}, ep(1, 1), "Show.S01E01.mkv", false},
		{"season pack, episode 10", []clients.File{{Name: "Show.S01E10.mkv", Size: mid}, {Name: "Show.S01E01.mkv", Size: mid}}, ep(1, 10), "Show.S01E10.mkv", false},
		{"episode 1 must not match E11", []clients.File{{Name: "Show.S01E11.mkv", Size: mid}, {Name: "Show.S01E02.mkv", Size: mid}}, ep(1, 1), "", true},
		{"1x05 style", []clients.File{{Name: "Show.1x05.mkv", Size: mid}, {Name: "Show.1x06.mkv", Size: mid}}, ep(1, 5), "Show.1x05.mkv", false},
		{"season 1 must not match season 11", []clients.File{{Name: "Show.S11E01.mkv", Size: mid}, {Name: "Show.S10E01.mkv", Size: mid}}, ep(1, 1), "", true},
		{"S01.E01 with a dot", []clients.File{{Name: "Show.S01.E01.mkv", Size: mid}, {Name: "Show.S01.E02.mkv", Size: mid}}, ep(1, 1), "Show.S01.E01.mkv", false},
		{"single episode with another name", []clients.File{{Name: "weird name.mkv", Size: mid}}, ep(2, 3), "weird name.mkv", false},
	}
	for _, c := range cases {
		f, err := PickFile(c.files, c.item)
		if c.fail != (err != nil) {
			t.Errorf("%s: error=%v, expected failure=%v (got %q)", c.name, err, c.fail, f.Name)
			continue
		}
		if !c.fail && f.Name != c.want {
			t.Errorf("%s: picked %q, wanted %q", c.name, f.Name, c.want)
		}
	}
}

// SABnzbd does not always write the folder name it announces.
func TestSimulationResolveFolder(t *testing.T) {
	root := t.TempDir()
	mk := func(n string) string {
		p := filepath.Join(root, n)
		_ = os.MkdirAll(p, 0o755)
		return p
	}
	mk("Your Name")
	mk("Movie.2020.1080p.WEB-DL-GRP")
	mk("Long.Release.Name.That.Got.Cut.Short.By.The.Disk.2021.2160p")
	mk("Twin.A.2020")
	mk("Twin.A.2020.PROPER")
	cases := []struct{ ask, want string }{
		{"Your Name.", "Your Name"}, // trailing dot dropped by the disk
		{"Your Name ", "Your Name"}, // trailing space
		{"Movie.2020.1080p.WEB-DL-GRP", "Movie.2020.1080p.WEB-DL-GRP"},
		{"Long.Release.Name.That.Got.Cut.Short.By.The.Disk.2021.2160p.HDR.x265-GROUP", "Long.Release.Name.That.Got.Cut.Short.By.The.Disk.2021.2160p"},
		{"Twin.A.2020", "Twin.A.2020"}, // exists as it is
		{"Nothing.Like.This", ""},      // unknown: stays as asked
	}
	for _, c := range cases {
		got := resolveFolder(filepath.Join(root, c.ask))
		want := filepath.Join(root, c.want)
		if c.want == "" {
			want = filepath.Join(root, c.ask)
		}
		if got != want {
			t.Errorf("%q -> %q, wanted %q", c.ask, filepath.Base(got), filepath.Base(want))
		}
	}
}

// What is sent to the indexers: odd titles must not become an empty or broken search.
func TestSimulationSearchQuery(t *testing.T) {
	cases := map[string]string{
		"Frozen (2013)":           "Frozen 2013",
		"WALL·E (2008)":           "WALL E 2008",
		"Your Name. (2016)":       "Your Name 2016",
		"Se7en (1995)":            "Se7en 1995",
		"Tom & Jerry (2021)":      "Tom and Jerry 2021",
		"  Spaced   out  ":        "Spaced out",
		"Amélie (2001)":           "Amelie 2001",
		"Band of Brothers S01E01": "Band of Brothers S01E01",
		"":                        "",
	}
	for in, want := range cases {
		if got := SearchQuery(in); got != want {
			t.Errorf("%q -> %q, wanted %q", in, got, want)
		}
	}
}
