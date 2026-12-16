package planner

import "testing"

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
