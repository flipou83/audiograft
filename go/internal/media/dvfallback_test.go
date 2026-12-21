package media

import "testing"

func TestHasHDR10Fallback(t *testing.T) {
	i := func(n int) *int { return &n }
	cases := []struct {
		name string
		v    *Video
		want bool
	}{
		{"no video", nil, false},
		{"no dolby vision", &Video{}, false},
		{"profile 8.1", &Video{DV: &DV{Profile: i(8), Compat: i(1)}}, true},
		{"profile 5", &Video{DV: &DV{Profile: i(5), Compat: i(0)}}, false},
		{"profile 7 uhd blu-ray", &Video{DV: &DV{Profile: i(7), Compat: i(6)}}, true},
		{"profile 8.2 sdr", &Video{DV: &DV{Profile: i(8), Compat: i(2)}}, false},
		{"profile 8.4 hlg", &Video{DV: &DV{Profile: i(8), Compat: i(4)}}, false},
		{"profile 8 compat unknown", &Video{DV: &DV{Profile: i(8)}}, false},
		{"nothing known", &Video{DV: &DV{}}, false},
	}
	for _, c := range cases {
		if got, why := HasHDR10Fallback(c.v); got != c.want || why == "" {
			t.Errorf("%s: got %v (%q), wanted %v", c.name, got, why, c.want)
		}
	}
}
