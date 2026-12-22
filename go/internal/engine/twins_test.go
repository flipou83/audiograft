package engine

import (
	"testing"

	"github.com/flipou83/audiograft/internal/releases"
)

// The case seen on 22 December: four posts of one release, 7.3 / 7.4 / 7.1 / 7.3 GB, were all downloaded one after the other.
func TestCopiesOfAMeasuredReleaseAreNotDownloadedAgain(t *testing.T) {
	name := "The.Perfect.Storm.2000.1080p.PCOK.WEB-DL.DDP.5.1.H.264-PiRaTeS"
	measured := releases.View{Probed: 2, Cache: &releases.Cache{Path: "/x"}}
	rows := []twinRow{
		{title: name, size: 7.3},
		{title: name, size: 7.4, probed: 2, view: measured},
		{title: "The Perfect Storm 2000 1080p PCOK WEB DL DDP 5 1 H 264 PiRaTeS", size: 7.1},
		{title: name, size: 7.3},
		{title: "The.Perfect.Storm.2000.1080p.HMAX.WEB-DL.DDP.5.1.H264-SPWEB", size: 7.6},
		{title: name, size: 20}, // same name, far bigger: not the same files
	}
	changed := shareMeasurements(rows)
	if len(changed) != 3 {
		t.Fatalf("three copies should learn from the measured one, got %v", changed)
	}
	if rows[0].probed != 2 || rows[0].view.Cache != nil {
		t.Fatal("a copy is known, but it has no file of its own")
	}
	if rows[4].probed != 0 || rows[5].probed != 0 {
		t.Fatal("another release must still be measured")
	}
	stays := onePerMeasuredRelease(rows)
	want := []bool{false, true, false, false, true, true}
	for i := range want {
		if stays[i] != want[i] {
			t.Fatalf("row %d: stays=%v", i, stays[i])
		}
	}
}

func TestAFailedCopyDoesNotHideTheOthers(t *testing.T) {
	rows := []twinRow{{title: "A.1080p-X", size: 5, probed: 2}, {title: "A.1080p-X", size: 5}} // the first could not be downloaded
	if len(shareMeasurements(rows)) != 0 {
		t.Fatal("nothing was measured: the other copy is still worth trying")
	}
	if s := onePerMeasuredRelease(rows); !s[0] || !s[1] {
		t.Fatal("both stay")
	}
}
