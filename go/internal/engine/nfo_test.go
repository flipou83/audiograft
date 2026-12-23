package engine

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNFOSaysBaked(t *testing.T) {
	for note, want := range map[string]bool{
		"**FEL has been BAKED into the encode**":             true,
		"Source is profile 7 FEL, and the FEL was baked in.": true,
		"The FEL is not baked in.":                           false,
		"Plain encode.":                                      false,
	} {
		d := t.TempDir()
		os.WriteFile(filepath.Join(d, "a.nfo"), []byte(note), 0o644)
		if got := nfoSaysBaked(filepath.Join(d, "a.mkv")); got != want {
			t.Errorf("%q: %v", note, got)
		}
	}
}
