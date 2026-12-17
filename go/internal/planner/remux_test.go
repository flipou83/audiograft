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

// With the codec "critical", a better codec beats a better edition; and the bit rate wish can be the lowest one.
func TestCodecCanOutweighEditionAndBitratePick(t *testing.T) {
	P := Prefs{Video: VideoPrefs{CodecOrder: []string{"av1", "hevc", "h264"}, CodecLevel: "critical",
		EditionOrder: []string{"theatrical", "special"}, EditionLevel: "nice"}}
	score := func(p Prefs, v Vid) float64 {
		_, rows, _ := VideoRows(p, "", v, true)
		s := 0.0
		for _, r := range rows {
			s += r.Pts
		}
		return s
	}
	av1 := score(P, Vid{Codec: "av1", Edition: "special"})
	hevc := score(P, Vid{Codec: "hevc", Edition: "theatrical"})
	if av1 <= hevc {
		t.Fatalf("av1 %v should beat hevc %v", av1, hevc)
	}
	P.Video.MaxMbps = 20
	hi, lo := score(P, Vid{Codec: "hevc", KBPS: 18000}), score(P, Vid{Codec: "hevc", KBPS: 6000})
	P.Video.KbpsPick = "lowest"
	hi2, lo2 := score(P, Vid{Codec: "hevc", KBPS: 18000}), score(P, Vid{Codec: "hevc", KBPS: 6000})
	if !(hi > lo) || !(lo2 > hi2) {
		t.Fatalf("highest: %v %v / lowest: %v %v", hi, lo, hi2, lo2)
	}
	P.LevelPoints = map[string]float64{"critical": 80}
	if score(P, Vid{Codec: "av1"}) < 79 {
		t.Fatal("own points not used")
	}
}
