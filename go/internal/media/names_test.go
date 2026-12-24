package media

import "testing"

func TestStandardName(t *testing.T) {
	for want, tr := range map[string]AudioTrack{
		"Anglais TrueHD Atmos 7.1":      {Lang: "eng", Cls: "truehd_atmos", Channels: 8, Title: "英语"},
		"Chinois DD 5.1":                {Lang: "chi", Cls: "ac3", Channels: 6},
		"Anglais DD 2.0 (commentaire)":  {Lang: "eng", Cls: "ac3", Channels: 2, Title: "Director's Commentary"},
		"Langue inconnue DTS-HD MA 5.1": {Lang: "und", Cls: "dtshd_ma", Channels: 6},
	} {
		if got := tr.StandardName(); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}
