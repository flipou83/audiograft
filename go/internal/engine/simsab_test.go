//go:build cgo

package engine

import (
	"os"
	"path/filepath"
	"testing"
)

// SABnzbd may give the path of the FILE (single-file job) instead of a folder: that file must be taken as it is.
func TestSimulationStorageIsAFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Frozen.2013.UHD.BluRay.2160p.TrueHD.Atmos.7.1.DV.HEVC.HYBRID.REMUX-FraMeSToR.1")
	_ = os.MkdirAll(dir, 0o755)
	f := filepath.Join(dir, "Frozen.2013.UHD.BluRay.2160p.TrueHD.Atmos.7.1.DV.HEVC.HYBRID.REMUX-FraMeSToR.mkv")
	if !isVideo(f) {
		t.Fatal("not seen as a video")
	}
	waits := 0
	if _, ok := waitStorageFile(f, 3, func() { waits++ }); ok {
		t.Fatal("a file that does not exist was found")
	}
	if waits != 2 {
		t.Fatalf("waited %d times", waits)
	}
	// the file appears while we wait (SABnzbd was still moving it)
	waits = 0
	got, ok := waitStorageFile(f, 5, func() {
		waits++
		if waits == 2 {
			_ = os.WriteFile(f, []byte("x"), 0o644)
		}
	})
	if !ok || got != f {
		t.Fatalf("the file that appeared was not found: %v %q", ok, got)
	}
	if _, ok := waitStorageFile(dir, 1, func() {}); ok {
		t.Fatal("a folder is not a file")
	}
}

func TestSimulationSameRelease(t *testing.T) {
	a := "Frozen.2013.UHD.BluRay.2160p.TrueHD.Atmos.7.1.DV.HEVC.HYBRID.REMUX-FraMeSToR"
	if !sameRelease(a, "frozen 2013 UHD BluRay 2160p TrueHD Atmos 7 1 DV HEVC HYBRID REMUX-FraMeSToR") {
		t.Error("the same release under another spelling was not recognised")
	}
	if sameRelease(a, "Frozen.2013.2160p.WEB-DL.DDP5.1.DV.H.265-HHWEB") || sameRelease("", "") {
		t.Error("two different releases were taken for the same one")
	}
}
