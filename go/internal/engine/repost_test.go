package engine

import "testing"

// Seen on the real server: the same files posted twice, with and without "-FTP", were downloaded twice to be measured.
func TestRepostsAreTheSameFiles(t *testing.T) {
	same := [][2]string{{"In.Your.Dreams.2025.FRENCH.WEB.X264-HiggsBoson", "In.Your.Dreams.2025.FRENCH.WEB.X264-HiggsBoson-FTP"},
		{"Film.2020.1080p-GRP-xpost", "Film 2020 1080p-GRP"}, {"Film.2020.1080p-GRP[rarbg]", "Film.2020.1080p-GRP"}}
	for _, p := range same {
		if !sameFiles(p[0], 5, p[1], 5.2) {
			t.Errorf("%v", p)
		}
	}
	for _, p := range [][2]string{{"Film.2020.1080p-GRP", "Film.2020.1080p-GRP2"}, {"Film.2020.PROPER.1080p-GRP", "Film.2020.1080p-GRP"}} {
		if sameFiles(p[0], 5, p[1], 5) {
			t.Errorf("%v", p)
		}
	}
	if sameFiles(same[0][0], 5, same[0][1], 9) {
		t.Error("another size")
	}
}
