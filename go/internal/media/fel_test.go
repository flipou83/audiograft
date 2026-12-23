package media

import "testing"

func TestELTypeOf(t *testing.T) {
	for in, want := range map[string]string{
		"Summary:\n  Frames: 3\n  Profile: 7 (FEL)\n": "fel",
		"  Profile: 7 (MEL)\n":                        "mel",
		"  Profiles: 7 (FEL, MEL), 8\n":               "fel",
		"  Profile: 8\n":                              "",
		"":                                            "",
	} {
		if got := elTypeOf(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
