package langs

import "testing"

func TestNorm(t *testing.T) {
	cases := map[string]string{"fre": "fra", "FR": "fra", "fr-CA": "fra", "en_US": "eng", "English": "eng", "": "und",
		"und": "und", "mul": "und", "xyz": "xyz", "  ger ": "deu"}
	for in, want := range cases {
		if got := Norm(in); got != want {
			t.Errorf("Norm(%q) = %q, want %q", in, got, want)
		}
	}
	if Name("fra") != "French" || Name("xx") != "Xx" {
		t.Error("Name")
	}
}
