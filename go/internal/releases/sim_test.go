package releases

import "testing"

// Names as they really are on the indexers: what does the guess say?
func TestSimulationReadingNames(t *testing.T) {
	cases := []struct {
		name, codec, res, hdr, cls string
		ch                         int
	}{
		{"Movie.2020.2160p.UHD.BluRay.REMUX.DV.HDR10Plus.HEVC.TrueHD.Atmos.7.1-GRP", "hevc", "2160p", "dv_hdr10plus", "truehd_atmos", 8},
		{"Movie.2020.2160p.WEB-DL.DDP5.1.Atmos.DV.H.265-POLAR", "hevc", "2160p", "dv", "ddp_atmos", 6},
		{"Movie.2020.1080p.NF.WEB-DL.DDP5.1.AV1-Saon", "av1", "1080p", "sdr", "ddp", 6},
		{"Movie.2020.1080p.BluRay.x264.DTS-HD.MA.5.1-GRP", "h264", "1080p", "sdr", "dtshd_ma", 6},
		{"Movie.2020.2160p.BluRay.x265.HDR.DTS-X.7.1-GRP", "hevc", "2160p", "hdr10", "dts_x", 8},
		{"Movie.2020.HDRip.x264.AAC", "h264", "sd", "sdr", "aac", 0},
		{"Movie.2020.720p.HDRip.XviD.AC3", "unknown", "720p", "sdr", "ac3", 0},
		{"Movie.2020.1080p.UHD.BluRay.x265.HDR.DDP5.1", "hevc", "1080p", "hdr10", "ddp", 6},
		{"Movie.2020.4K.WEB-DL.HEVC.HDR10+.EAC3.5.1", "hevc", "2160p", "hdr10plus", "ddp", 6},
		{"Movie.2020.2160p.DoVi.HDR.TrueHD.7.1.Atmos.x265", "hevc", "2160p", "dv", "truehd_atmos", 8},
		{"Movie_2020_1080p_BluRay_x264_AC3_5_1", "h264", "1080p", "sdr", "ac3", 0},
		{"Movie.2020.1080p.WEB-DL.H264.DD5.1", "h264", "1080p", "sdr", "ac3", 6},
		{"Dave.Chappelle.2020.1080p.WEB.H264.AAC", "h264", "1080p", "sdr", "aac", 0},
	}
	for _, c := range cases {
		v := ParseTitle(c.name, nil, "eng", nil)
		cls, ch := "", 0
		if len(v.Audio) > 0 {
			cls, ch = v.Audio[0].Cls, v.Audio[0].Channels
		}
		if v.Video.Codec != c.codec || v.Video.Res != c.res || v.Video.HDR != c.hdr || cls != c.cls || (c.ch != 0 && ch != c.ch) {
			t.Errorf("%s\n   got  %s %s %s %s %dch\n   want %s %s %s %s %dch", c.name, v.Video.Codec, v.Video.Res, v.Video.HDR, cls, ch, c.codec, c.res, c.hdr, c.cls, c.ch)
		}
	}
}
