package releases

import "testing"

func TestProfile7FromName(t *testing.T) {
	for name, want := range map[string]int{
		"Film.2020.2160p.BluRay.DV.P7.x265-GRP":       7,
		"Film.2020.2160p.DV.FEL.HDR.x265-GRP":         7,
		"Film 2020 2160p Dolby Vision Profile 7 x265": 7,
		"Film.2020.2160p.DV.FEL.BAKED.x265-GRP":       0,
		"Film.2020.2160p.DV.P8.1.FEL.BAKED.x265-GRP":  0,
		"Film.2020.2160p.BluRay.DV.HDR.x265-GRP":      0,
		"Mel.Brooks.Film.1980.2160p.DV.HDR.x265-GRP":  0,
	} {
		if got := ParseTitle(name, nil, "", nil).Video.DVProfile; got != want {
			t.Errorf("%q: %d, want %d", name, got, want)
		}
	}
}
