package titles

import "testing"

// The sound of the old version leaves the name entirely, however it was written.
func TestTheOldSoundLeavesTheName(t *testing.T) {
	for name, want := range map[string]string{
		"Film.1988.2160p.MAX.WEB-DL.DDPA.5.1.DV.H.265-GRP": "Film.1988.2160p.MAX.WEB-DL.DV.H.265.DDP.5.1-GRP",
		"Film_2_2015_1080p_NF_WEB-DL_AAC5_1_AV1-Saon":      "Film_2_2015_1080p_NF_WEB-DL.AV1.DDP.5.1-Saon",
		"Film 2016 2160p Netflix WEBRip DD5 1 x264-GRP":    "Film 2016 2160p Netflix WEBRip x264 DDP 5.1-GRP",
		"Film.2009.1080p.BluRay.DTS-HD.HR.5.1.x264-GRP":    "Film.2009.1080p.BluRay.x264.DDP.5.1-GRP",
		"Film.2009.1080p.BluRay.DTS.MA.5.1.x264-GRP":       "Film.2009.1080p.BluRay.x264.DDP.5.1-GRP",
		"Film.2009.1080p.BluRay.DTS-HD.MA.5.1.x264-GRP":    "Film.2009.1080p.BluRay.x264.DDP.5.1-GRP",
		"Film.2020.2160p.WEB-DL.DDP5.1.H.265-GRP":          "Film.2020.2160p.WEB-DL.H.265.DDP.5.1-GRP",
	} {
		if got := ComposeTitle(name, []Track{{Cls: "ddp", Channels: 6}}, 1); got != want {
			t.Errorf("%s\n got  %s\n want %s", name, got, want)
		}
	}
}
