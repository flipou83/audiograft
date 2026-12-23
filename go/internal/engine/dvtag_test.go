package engine

import (
	"testing"

	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/releases"
)

func TestWithDVTag(t *testing.T) {
	n := func(i int) *int { return &i }
	v := func(p, c int, el string) *media.Video {
		return &media.Video{Codec: "hevc", DV: &media.DV{Profile: n(p), Compat: n(c), ELType: el}}
	}
	base := "Film.2020.2160p.BluRay.DV.HDR.x265-GRP"
	for _, c := range []struct {
		title, from string
		v           *media.Video
		want        string
	}{
		{base, base, v(8, 1, ""), "Film.2020.2160p.BluRay.DV.P8.1.HDR.x265-GRP"},
		{base, base, v(7, 6, "fel"), "Film.2020.2160p.BluRay.DV.P7.FEL.HDR.x265-GRP"},
		{base, base, v(7, 6, ""), base},
		{base, "Film.2020.2160p.DV.FEL.BAKED-X", v(8, 1, ""), "Film.2020.2160p.BluRay.DV.P8.1.FEL.BAKED.HDR.x265-GRP"},
		{"Film 2020 2160p x265", "x", v(8, 1, ""), "Film 2020 2160p P8.1 x265"},
		{base, base, &media.Video{Codec: "av1", DV: &media.DV{Profile: n(10)}}, base},
	} {
		got := withDVTag(c.title, releases.IsFELBaked(c.from), c.v)
		if got != c.want {
			t.Errorf("%q from %q: %q, want %q", c.title, c.from, got, c.want)
		}
		if again := withDVTag(got, releases.IsFELBaked(c.from), c.v); again != got {
			t.Errorf("written twice: %q", again)
		}
		// the new words must not change what the name says about the sound or the picture
		a, b := releases.ParseTitle(c.title, nil, "", nil), releases.ParseTitle(got, nil, "", nil)
		if a.Video.HDR != b.Video.HDR || a.Video.Codec != b.Video.Codec || len(a.Audio) != len(b.Audio) {
			t.Errorf("%q is read differently from %q", got, c.title)
		}
	}
}
