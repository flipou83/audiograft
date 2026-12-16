package planner

import (
	"testing"

	"github.com/flipou83/audiograft/internal/media"
)

func TestRemuxNameDetected(t *testing.T) {
	if !remuxName.MatchString("Movie.2020.2160p.UHD.BluRay.REMUX.HEVC-GRP") || remuxName.MatchString("Movie.2020.2160p.WEB-DL.x265-GRP") {
		t.Fatal("remux detection")
	}
}

func TestUntouchedDiscDetection(t *testing.T) {
	yes := []struct {
		n string
		v Vid
	}{{"Movie.2020.2160p.UHD.BluRay.REMUX.HEVC-GRP", Vid{}}, {"Movie.2008.1080p.BluRay.AVC.DTS-HD.MA.5.1-GRP", Vid{}},
		{"Movie.2008.COMPLETE.BLURAY-GRP", Vid{}}, {"Some.Movie.1080p.WEB-DL", Vid{Res: "1080p", KBPS: 30000}}}
	for _, c := range yes {
		if !IsUntouchedDisc(c.n, c.v) {
			t.Errorf("%s should be refused", c.n)
		}
	}
	no := []struct {
		n string
		v Vid
	}{{"Movie.2020.2160p.WEB-DL.x265-GRP", Vid{Res: "2160p", KBPS: 18000}}, {"Movie.1080p.BluRay.x264-GRP", Vid{Res: "1080p", KBPS: 12000}},
		{"Movie.2160p.UHD.BluRay.x265.HDR-GRP", Vid{Res: "2160p", KBPS: 30000}}}
	for _, c := range no {
		if IsUntouchedDisc(c.n, c.v) {
			t.Errorf("%s should be accepted", c.n)
		}
	}
}

func TestMissingDTSCoreGetsALossyCompanion(t *testing.T) {
	hd := media.AudioTrack{Cls: "dtshd_ma", Lang: "eng", Channels: 8, NoCore: true}
	core := media.AudioTrack{Cls: "dts", Lang: "eng", Channels: 6, Bitrate: 1_500_000}
	dd := media.AudioTrack{Cls: "ac3", Lang: "eng", Channels: 6}
	v := &Source{ID: "v"}
	d := &Source{ID: "d", Tracks: []media.AudioTrack{dd, core}}
	out, used := AddMissingCores([]Pair{{v, &hd}}, []*Source{d})
	if len(out) != 2 || out[1].T.Cls != "dts" || !used["d"] {
		t.Fatalf("%+v", out)
	}
	hd.NoCore = false // its core is inside: nothing to add
	if out, _ := AddMissingCores([]Pair{{v, &hd}}, []*Source{d}); len(out) != 1 {
		t.Fatal("added without need")
	}
}
