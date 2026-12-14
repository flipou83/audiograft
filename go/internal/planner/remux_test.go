package planner

import "testing"

func TestRemuxNameDetected(t *testing.T) {
	if !remuxName.MatchString("Movie.2020.2160p.UHD.BluRay.REMUX.HEVC-GRP") || remuxName.MatchString("Movie.2020.2160p.WEB-DL.x265-GRP") {
		t.Fatal("remux detection")
	}
}
