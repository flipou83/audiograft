package releases

import "testing"

func soundOf(name string, formats ...string) (string, int) {
	v := ParseTitle(name, nil, "eng", formats)
	if len(v.Audio) == 0 {
		return "", 0
	}
	return v.Audio[0].Cls, v.Audio[0].Channels
}

// The sound as the indexers write it (the definitions of the TRaSH Guides are the reference).
func TestTheSoundOfAName(t *testing.T) {
	for _, x := range []struct {
		name, cls string
		ch        int
	}{
		{"Film.2020.1080p.WEB-DL.AAC2.0.H.264-GRP", "aac", 2},
		{"Film_2015_1080p_NF_WEB-DL_AAC5_1_AV1-Saon", "aac", 6},
		{"Film.2020.1080p.WEB-DL.DD2.0.H.264-GRP", "ac3", 2},
		{"Film.2020.1080p.BluRay.DD.2.0.x264-GRP", "ac3", 2},
		{"Film.1950.1080p.BluRay.DD1.0.x264-GRP", "ac3", 1},
		{"Film.2020.1080p.BluRay.AC-3.5.1.x264-GRP", "ac3", 6},
		{"Film.2020.1080p.BluRay.AC35.1.x264-GRP", "ac3", 6},
		{"Film.2020.1080p.BluRay.E-AC-3.5.1.x264-GRP", "ddp", 6},
		{"Film.1950.1080p.BluRay.FLAC2.0.x264-GRP", "flac", 2},
		{"Film.2020.1080p.WEB.Opus5.1.AV1-GRP", "opus", 6},
		{"Film.2020.1080p.BluRay.DTS5.1.x264-GRP", "dts", 6},
		{"Film.2020.1080p.BluRay.DTS-ES.6.1.x264-GRP", "dts", 7},
		{"Film.2009.1080p.BluRay.x264.DTS-HDChina", "dts", 0}, // names of groups
		{"Film.2009.1080p.BluRay.x264.DTS-HDC", "dts", 0},
		{"Film.2009.1080p.BluRay.x264.DTS-HDMaNiAcS", "dts", 0},
		{"Film.2009.1080p.BluRay.x264.DTS-MaG", "dts", 0},
		{"Film.2020.2160p.BluRay.DTS.HDR.x265-GRP", "dts", 0},
		{"Film.2009.1080p.BluRay.DTS-HDMA5.1.x264-GRP", "dtshd_ma", 6},
		{"Film.2009.1080p.BluRay.DTS-HD.MA5.1.x264-GRP", "dtshd_ma", 6},
		{"Film.2009.1080p.BluRay.DTS-HD.MA.7.1.x264-GRP", "dtshd_ma", 8},
		{"Film.2009.1080p.BluRay.DTS-MA.5.1.x264-GRP", "dtshd_ma", 6},
		{"Film.2009.1080p.BluRay.DTSHD.5.1.x264-GRP", "dtshd_ma", 6},
		{"Film.2009.1080p.BluRay.DTS-HD.HRA.5.1.x264-GRP", "dtshd_hra", 6},
		{"Film.2009.1080p.BluRay.DTS-HR.5.1.x264-GRP", "dtshd_hra", 6},
		{"Film.2020.1080p.BluRay.DTS-X.7.1.x264-GRP", "dts_x", 8},
		{"Film.2020.1080p.BluRay.DTS-X7.1.x264-GRP", "dts_x", 8},
		{"Film.2020.1080p.BluRay.DTS.x264-GRP", "dts", 0},
		{"Film.1988.2160p.MAX.WEB-DL.DDPA.5.1.DV.H.265-PiRaTeS", "ddp_atmos", 6},
		{"Film.1988.2160p.WEB-DL.DDPA5.1.H.265-GRP", "ddp_atmos", 6},
		{"Film.2020.2160p.WEB-DL.DDP5.1.Atmos.H.265-GRP", "ddp_atmos", 6},
		{"Film.2020.2160p.BluRay.TrueHD.7.1.x265-GRP", "truehd", 8},
	} {
		if cls, ch := soundOf(x.name); cls != x.cls || ch != x.ch {
			t.Errorf("%s: %s %d, want %s %d", x.name, cls, ch, x.cls, x.ch)
		}
	}
}

// The names of the custom formats complete a name, they are not glued to one another: "DTS" then "HD Bluray Tier 01" is no
// DTS-HD.
func TestCustomFormatsAreReadOneByOne(t *testing.T) {
	for _, x := range []struct {
		name, cls string
		formats   []string
	}{
		{"Show.S01E02.1080p.BluRay.DTS.x264-GRP", "dts", []string{"DTS", "HD Bluray Tier 01"}},
		{"Show.S01E02.1080p.WEB-DL.H.264-GRP", "ddp", []string{"Dolby Digital +", "WEB Tier 01"}},
		{"Show.S01E02.1080p.WEB-DL.H.264-GRP", "ac3", []string{"Dolby Digital", "WEB Tier 01"}},
	} {
		if cls, _ := soundOf(x.name, x.formats...); cls != x.cls {
			t.Errorf("%s %v: %s, want %s", x.name, x.formats, cls, x.cls)
		}
	}
}

// The words of the title of the film say nothing of the release.
func TestTheTitleOfTheFilmSaysNothing(t *testing.T) {
	if cls, _ := soundOf("Mr.Hollands.Opus.1995.1080p.BluRay.DTS.x264-GRP"); cls != "dts" {
		t.Error("Opus is the title:", cls)
	}
	if ParseTitle("Dual.2022.1080p.WEB.H264-GRP", nil, "eng", nil).Multi {
		t.Error("Dual is the title")
	}
	for _, n := range []string{"Ludovic.2020.1080p.WEB.H264-GRP", "Show.S01E02.Ludovic.1080p.WEB.H264-GRP"} {
		if v := ParseTitle(n, nil, "eng", nil).Video; v.HDR != "sdr" {
			t.Error("no Dolby Vision in", n, v.HDR)
		}
	}
	for name, want := range map[string]string{
		"The.French.Dispatch.2021.1080p.WEB":       "2021.1080p.WEB",
		"Show.of.French.S02E03.720p":               "S02E03.720p",
		"Dual S01 1080p MULTi":                     "S01 1080p MULTi",
		"Valana la Movie TRUEFRENCH BluRay 2016 x": "Valana la Movie TRUEFRENCH BluRay 2016 x", // the words come before the year
		"Film.MULTi.1080p.BluRay.x264":             "Film.MULTi.1080p.BluRay.x264",
		"1917.2019.MULTi.1080p":                    "1917.2019.MULTi.1080p",
		"Film.FRENCH.DVDRip.2006":                  "Film.FRENCH.DVDRip.2006",
	} {
		if got := AfterTitle(name); got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
	}
}

func TestThePictureOfAName(t *testing.T) {
	for _, x := range []struct{ name, res, hdr string }{
		{"[Grp]_Film!!_(1920x1080_Blu-ray_FLAC)_[8370CB8F]", "1080p", "sdr"},
		{"Film.2020.3840x2160.HDR.HEVC-GRP", "2160p", "hdr10"},
		{"[Grp] Film - 07 (1280x720 Hi10P AAC)", "720p", "sdr"},
		{"Show.S01E08.1440p.WEB-DL.H.264-LiGHT", "1080p", "sdr"},
		{"Film 04 VOSTFR FHD", "1080p", "sdr"},
		{"Film.2010.FRENCH.720p.BluRay.x264-FHD", "720p", "sdr"}, // a group
		{"Film.2020.1080p.BluRay.UHD.x265-GRP", "1080p", "sdr"},
		{"Film.2020.2160p.WEB-DL.HDR10P.H.265-GRP", "2160p", "hdr10plus"},
		{"Film.2020.2160p.WEB-DL.HDR10+.H.265-GRP", "2160p", "hdr10plus"},
		{"Film.2020.2160p.WEB-DL.DV.HDR10P.H.265-GRP", "2160p", "dv_hdr10plus"},
	} {
		if v := ParseTitle(x.name, nil, "eng", nil).Video; v.Res != x.res || v.HDR != x.hdr {
			t.Errorf("%s: %s %s, want %s %s", x.name, v.Res, v.HDR, x.res, x.hdr)
		}
	}
	for _, n := range []string{"Film.2016.UHDRemux.2160p.HEVC", "Film 2022 (BDRemux 1080p HEVC FLAC)", "Film.2016.REMUX.1080p"} {
		if !IsRemux(n) {
			t.Error("a Remux:", n)
		}
	}
}
