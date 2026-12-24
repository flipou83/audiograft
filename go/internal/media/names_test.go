package media

import "testing"

func TestStandardName(t *testing.T) {
	for want, tr := range map[string]AudioTrack{
		"English TrueHD Atmos 7.1":             {Lang: "eng", Cls: "truehd_atmos", Channels: 8, Title: "英语"},
		"Français DD+ 5.1 (VFQ)":               {Lang: "fre", Cls: "ddp", Channels: 6, Title: "VFQ - Canada"},
		"Français DD 2.0 (commentaire)":        {Lang: "fra", Cls: "ac3", Channels: 2, Title: "Commentaire du réalisateur"},
		"Chinese DD 5.1":                       {Lang: "chi", Cls: "ac3", Channels: 6},
		"English DD 2.0 (commentary)":          {Lang: "eng", Cls: "ac3", Channels: 2, Title: "Director's Commentary"},
		"Japanese AAC 2.0 (audio description)": {Lang: "jpn", Cls: "aac", Channels: 2, Title: "Descriptive audio"},
		"Unknown language DTS-HD MA 5.1":       {Lang: "und", Cls: "dtshd_ma", Channels: 6},
	} {
		if got := tr.StandardName(); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}
