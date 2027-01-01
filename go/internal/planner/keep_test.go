package planner

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/media"
)

func trk(o int, cls string, ch, br int) media.AudioTrack {
	return media.AudioTrack{Ordinal: o, Cls: cls, Codec: cls, Channels: ch, Bitrate: br, Lang: "eng"}
}

func classes(c *Combo) string {
	var s []string
	for _, a := range c.FinalAudio {
		s = append(s, a.Cls)
	}
	return strings.Join(s, " ")
}

func losslessPrefs(videoFirst bool) Prefs {
	p := Prefs{Audio: AudioPrefs{Languages: []string{"eng"}, DropOtherLanguages: true, Requirements: []Wish{{"eng", "lossless", "important"}}}}
	p.Video.VideoFirst = videoFirst
	return p
}

// Real case: 1917. The DD+ Atmos of the file must survive a new video that only brings TrueHD Atmos, DTS-HD and DD.
func TestTheBestLossyTrackIsNeverReplacedByAWorseOne(t *testing.T) {
	for _, first := range []bool{true, false} {
		cur := &Source{ID: "existing", Title: "1917 2019 2160p", Video: Vid{Codec: "hevc", Res: "2160p", HDR: "dv", DV: true, KBPS: 24000}, SizeGB: 22.1, Tracks: []media.AudioTrack{trk(0, "ddp_atmos", 6, 768000)}}
		av1 := &Source{ID: "av1", Title: "1917.2019.2160p.AV1", Video: Vid{Codec: "av1", Res: "2160p", HDR: "hdr10plus", DV: true, HDR10Plus: true, KBPS: 7300}, SizeGB: 13.7,
			Tracks: []media.AudioTrack{trk(0, "truehd_atmos", 8, 4000000), trk(1, "dtshd_ma", 8, 4000000), trk(2, "ac3", 6, 640000)}}
		best, why := Plan(losslessPrefs(first), "eng", cur, []*Source{av1}, Options{})
		if best == nil {
			t.Fatal(why)
		}
		got := classes(best)
		if !strings.Contains(got, "ddp_atmos") || strings.Contains(got, "ac3") || !strings.Contains(got, "truehd_atmos") {
			t.Fatalf("video first %v: %s", first, got)
		}
		// video first: the AV1 video is taken and the sound of your file comes with it
		if first && (best.VideoSource != "av1" || !strings.Contains(got, "dtshd_ma") || fmt.Sprint(best.KeepBase) != "[0 1]" || fmt.Sprint(best.Drop) != "[2]") {
			t.Fatalf("video %s, audio %s, tracks kept %v dropped %v", best.VideoSource, got, best.KeepBase, best.Drop)
		}
	}
}

// Real case: Defiance. A smaller video of the same kind with half the bit rate is never taken, and the size cap does not
// stop the lossless sound from being added to the file's own video.
func TestTheBitRateIsNeverHalvedAndTheCapKeepsYourVideo(t *testing.T) {
	for _, first := range []bool{true, false} {
		cur := &Source{ID: "existing", Title: "Defiance 2008 1080p BluRay", Video: Vid{Codec: "h264", Res: "1080p", HDR: "sdr", KBPS: 21000}, SizeGB: 22.6, Duration: 8200, Tracks: []media.AudioTrack{trk(0, "ddp", 6, 640000)}}
		web := &Source{ID: "web", Title: "Defiance.2008.1080p.WEB-DL", Video: Vid{Codec: "h264", Res: "1080p", HDR: "sdr", KBPS: 10100}, SizeGB: 12.6, Duration: 8200,
			Tracks: []media.AudioTrack{trk(0, "dtshd_ma", 6, 3000000), trk(1, "ac3", 6, 640000)}}
		best, why := Plan(losslessPrefs(first), "eng", cur, []*Source{web}, Options{SizeCaps: map[string]float64{"1080p": 30}})
		if best == nil {
			t.Fatal(why)
		}
		if best.VideoSource != "existing" || !strings.Contains(classes(best), "dtshd_ma") || !strings.Contains(classes(best), "ddp") || strings.Contains(classes(best), "ac3") {
			t.Fatalf("video first %v: video %s, audio %s", first, best.VideoSource, classes(best))
		}
	}
}

// theShares are those of the settings.
func theShares(p Prefs) Prefs {
	r := func(a, b float64) ShareRange { return ShareRange{&a, &b} }
	p.Video.RemuxCap.Shares = map[string]map[string]ShareRange{"2160p": {"hevc": r(30, 60), "av1": r(20, 45)}, "1080p": {"h264": r(35, 50), "hevc": r(20, 40), "av1": r(15, 30)}}
	return p
}

// Real case: Black Panther, 18 Mbps in Dolby Vision, was replaced by 4 Mbps because that one had HDR10+ too.
func TestABetterHDRDoesNotExcuseALowerBitRate(t *testing.T) {
	v := func(id string, kbps, est int, codec string, tier int) *Source {
		x := Vid{Codec: codec, Res: "2160p", HDR: "hdr10", KBPS: kbps}
		if tier > 0 {
			x.HDR, x.DV, x.DVProfile = "dv", true, 8
		}
		if tier > 1 {
			x.HDR, x.HDR10Plus = "dv_hdr10plus", true
		}
		return &Source{ID: id, Title: "Black.Panther.2018.2160p.WEB-DL", Video: x, EstKBPS: est, SizeGB: 15, Duration: 8000, Tracks: []media.AudioTrack{trk(0, "ddp_atmos", 6, 768000)}}
	}
	seven := v("existing", 18000, 0, "hevc", 1)
	seven.Video.DVProfile = 7
	remux := Options{VideoCaps: map[string]int{"2160p": 50000}}
	baked := v("n", 4000, 0, "hevc", 2)
	baked.Video.FELBaked = true
	for _, x := range []struct {
		name     string
		cur, new *Source
		o        Options
		ok       bool
	}{
		// the Remux at 50 Mbps: HEVC from 15 to 30, AV1 from 10 to 22.5
		{"four times lower", v("existing", 18000, 0, "hevc", 1), v("n", 4000, 0, "hevc", 2), remux, false},
		{"known only by its size", v("existing", 18000, 0, "hevc", 1), v("n", 0, 4000, "hevc", 2), remux, false},
		{"lower than yours, not too low for the Remux", v("existing", 18000, 0, "hevc", 1), v("n", 16000, 0, "hevc", 2), remux, true},
		{"the same HDR brings nothing", v("existing", 18000, 0, "hevc", 1), v("n", 16000, 0, "hevc", 1), remux, false},
		{"low, but more than yours", v("existing", 5000, 0, "hevc", 1), v("n", 7000, 0, "hevc", 2), remux, true},
		{"yours is over the limit, this one too low", v("existing", 40000, 0, "hevc", 1), v("n", 4000, 0, "hevc", 1), remux, false},
		{"yours is over the limit, this one is fine", v("existing", 40000, 0, "hevc", 1), v("n", 16000, 0, "hevc", 1), remux, true},
		{"a better codec", v("existing", 18000, 0, "hevc", 1), v("n", 11000, 0, "av1", 2), remux, true},
		{"yours is damaged", v("existing", 18000, 0, "hevc", 1), v("n", 4000, 0, "hevc", 2), Options{CurrentBad: true, VideoCaps: remux.VideoCaps}, true},
		// no Remux known: your file is the measure
		{"no Remux, four times lower", v("existing", 18000, 0, "hevc", 1), v("n", 4000, 0, "hevc", 2), Options{}, false},
		{"no Remux, FEL merged in", v("existing", 18000, 0, "hevc", 1), baked, Options{}, false},
		{"no Remux, a little lower", v("existing", 18000, 0, "hevc", 1), v("n", 16800, 0, "hevc", 2), Options{}, true},
		{"no Remux, higher", v("existing", 18000, 0, "hevc", 0), v("n", 22000, 0, "hevc", 1), Options{}, true},
		{"no Remux, a Dolby Vision that TVs cannot read", seven, v("n", 12000, 0, "hevc", 1), Options{}, true},
	} {
		c, why := Plan(theShares(losslessPrefs(true)), "eng", x.cur, []*Source{x.new}, x.o)
		if (c != nil && c.VideoSource == "n") != x.ok {
			t.Errorf("%s: %+v %s", x.name, c, why)
		}
	}
	if c, why := Plan(losslessPrefs(true), "eng", v("existing", 18000, 0, "hevc", 1), []*Source{v("n", 4000, 0, "hevc", 2)}, remux); c == nil {
		t.Errorf("no minimum asked for: %s", why)
	}
}

// Black Panther as it was left: a picture too far under the Remux gives its place to a better one, whatever its HDR10+.
func TestAPictureTooFarUnderTheRemuxIsRepaired(t *testing.T) {
	v := func(id, codec, res string, kbps int, plus bool, dv bool) *Source {
		x := Vid{Codec: codec, Res: res, HDR: "hdr10", KBPS: kbps}
		if dv {
			x.HDR, x.DV, x.DVProfile = "dv", true, 8
		}
		if plus {
			x.HDR, x.HDR10Plus = "dv_hdr10plus", true
		}
		return &Source{ID: id, Title: "Black.Panther.2018." + res + ".WEB-DL", Video: x, SizeGB: 15, Duration: 8000, Tracks: []media.AudioTrack{trk(0, "ddp_atmos", 6, 768000)}}
	}
	caps := map[string]int{"2160p": 50000, "1080p": 30000}
	score := func(V *Source, _ []media.AudioTrack) (*int, string) { // Radarr likes HDR10+ better
		n := 1000
		if V.Video.HDR10Plus {
			n = 2000
		}
		return &n, ""
	}
	for _, x := range []struct {
		name     string
		cur, new *Source
		ok       bool
	}{
		{"18 instead of 4, without HDR10+", v("existing", "hevc", "2160p", 4000, true, true), v("n", "hevc", "2160p", 18000, false, true), true},
		{"over the limit", v("existing", "hevc", "2160p", 4000, true, true), v("n", "hevc", "2160p", 36000, false, true), false},
		{"still too low", v("existing", "hevc", "2160p", 4000, true, true), v("n", "hevc", "2160p", 9000, false, true), false},
		{"the Dolby Vision is never lost", v("existing", "hevc", "2160p", 4000, true, true), v("n", "hevc", "2160p", 18000, false, false), false},
		{"yours is fine", v("existing", "hevc", "2160p", 16000, true, true), v("n", "hevc", "2160p", 22000, false, true), false},
		{"an AV1 needs less: 11 of 50 is fine", v("existing", "av1", "2160p", 11000, true, true), v("n", "av1", "2160p", 18000, false, true), false},
		{"an AV1 at 3 of 50 is not", v("existing", "av1", "2160p", 3000, true, true), v("n", "av1", "2160p", 12000, false, true), true},
		{"never for an older codec", v("existing", "av1", "2160p", 3000, true, true), v("n", "hevc", "2160p", 18000, true, true), false},
		{"an AV1 too low does not replace a good HEVC", v("existing", "hevc", "2160p", 18000, false, true), v("n", "av1", "2160p", 5000, true, true), false},
	} {
		p := theShares(losslessPrefs(true))
		p.Video.HDROrder = []string{"dv_hdr10plus", "dv", "hdr10"}
		c, why := Plan(p, "eng", x.cur, []*Source{x.new}, Options{VideoCaps: caps, Scorer: score, ArrWeight: 1, NoLower: true})
		if (c != nil && c.VideoSource == "n") != x.ok {
			t.Errorf("%s: %+v %s", x.name, c, why)
		}
	}
	rc := theShares(Prefs{}).Video.RemuxCap
	for _, x := range []struct {
		codec, res  string
		least, most float64
	}{{"hevc", "2160p", 30, 60}, {"av1", "2160p", 20, 45}, {"h264", "2160p", 30, 60}, {"h264", "1080p", 35, 50}, {"mpeg2", "576p", 35, 50}, {"hevc", "720p", 20, 40}, {"av1", "1080p", 15, 30}} {
		v := Vid{Codec: x.codec, Res: x.res}
		if a, b := LeastShare(rc, v), CapPercent(rc, v); a != x.least || b != x.most {
			t.Errorf("%s %s: %v to %v", x.codec, x.res, a, b)
		}
	}
}

// The limit is on the video bit rate only: a light video with heavy sound passes, a heavy video is refused, and the sound
// added to your own video never counts.
func TestTheRemuxLimitLooksAtTheVideoOnly(t *testing.T) {
	cur := &Source{ID: "existing", Title: "Film 1080p", Video: Vid{Codec: "h264", Res: "1080p", HDR: "sdr", KBPS: 8000}, SizeGB: 8, Duration: 7200, Tracks: []media.AudioTrack{trk(0, "ddp", 6, 640000)}}
	rel := func(kbps int) *Source {
		return &Source{ID: "web", Title: "Film.1080p.AV1", Video: Vid{Codec: "av1", Res: "1080p", HDR: "sdr", KBPS: kbps}, SizeGB: 60, Duration: 7200, Tracks: []media.AudioTrack{trk(0, "truehd_atmos", 8, 20000000)}}
	}
	o := Options{VideoCaps: map[string]int{"1080p": 30000}}
	if best, why := Plan(losslessPrefs(true), "eng", cur, []*Source{rel(14000)}, o); best == nil || best.VideoSource != "web" {
		t.Fatalf("a video under the limit is refused: %v", why)
	}
	best, _ := Plan(losslessPrefs(true), "eng", cur, []*Source{rel(16000)}, o)
	if best == nil || best.VideoSource != "existing" || !strings.Contains(classes(best), "truehd_atmos") {
		t.Fatalf("over the limit: %+v", best)
	}
}

// The one lossy track follows the quality list; a DTS or Opus winner gets a Dolby or AAC backup; the format before the channels.
func TestTheLossyListIsFollowed(t *testing.T) {
	channelsFirst.Store(false)
	for _, c := range []struct {
		name string
		have []media.AudioTrack
		want string
	}{
		{"DD+ Atmos beats everything, alone", []media.AudioTrack{trk(0, "ac3", 6, 640000), trk(1, "dtshd_hra", 8, 2000000), trk(2, "ddp_atmos", 8, 768000)}, "ddp_atmos"},
		{"then DTS-HD HRA, with a Dolby backup", []media.AudioTrack{trk(0, "ddp", 6, 640000), trk(1, "dtshd_hra", 6, 2000000), trk(2, "ac3", 6, 640000)}, "dtshd_hra ddp"},
		{"then DD+, alone", []media.AudioTrack{trk(0, "ac3", 6, 640000), trk(1, "ddp", 6, 640000), trk(2, "opus", 6, 500000)}, "ddp"},
		{"then Opus, with a backup", []media.AudioTrack{trk(0, "aac", 6, 384000), trk(1, "opus", 6, 500000), trk(2, "dts", 6, 1500000)}, "aac opus"},
		{"then DTS, with a DD backup rather than AAC", []media.AudioTrack{trk(0, "aac", 6, 384000), trk(1, "dts", 6, 1500000), trk(2, "ac3", 6, 640000)}, "dts ac3"},
		{"then DD before AAC and MP3", []media.AudioTrack{trk(0, "mp3", 2, 320000), trk(1, "aac", 6, 384000), trk(2, "ac3", 6, 640000)}, "ac3"},
		{"the format before the channels", []media.AudioTrack{trk(0, "ddp", 2, 640000), trk(1, "ac3", 6, 640000)}, "ddp"},
		{"a DTS-HD HRA beside a DTS-HD MA brings nothing", []media.AudioTrack{trk(0, "dtshd_ma", 6, 4000000), trk(1, "dtshd_hra", 6, 2000000), trk(2, "ac3", 6, 640000)}, "dtshd_ma ac3"},
		{"nor beside a DTS:X", []media.AudioTrack{trk(0, "dts_x", 8, 4000000), trk(1, "dtshd_hra", 6, 2000000)}, "dts_x"},
		{"a DTS core already inside DTS-HD MA is not added again", []media.AudioTrack{trk(0, "dtshd_ma", 8, 4000000), trk(1, "dts", 6, 1500000), trk(2, "ac3", 6, 640000)}, "dtshd_ma ac3"},
	} {
		src := &Source{ID: "existing", Tracks: c.have}
		var final []Pair
		for i := range src.Tracks {
			final = append(final, Pair{src, &src.Tracks[i]})
		}
		out, _, _ := KeepBestLossy(final, nil, src, src, map[string]bool{})
		var got []string
		for _, p := range out {
			got = append(got, p.T.Cls)
		}
		want := strings.Fields(c.want) // the final order of the tracks is set later
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", c.name, strings.Join(got, " "), c.want)
		}
	}
}

// Nothing is downloaded for a DTS-HD HRA when the same language has a DTS-HD MA; a Dolby track is still worth it.
func TestNoDownloadForALesserDTS(t *testing.T) {
	for cls, want := range map[string]bool{"dtshd_hra": false, "dts": false, "ddp": true} {
		cur := &Source{ID: "existing", Title: "Film 1080p", Video: Vid{Codec: "h264", Res: "1080p", HDR: "sdr", KBPS: 8000}, SizeGB: 8, Duration: 7200, Tracks: []media.AudioTrack{trk(0, "dtshd_ma", 6, 4000000)}}
		web := &Source{ID: "web", Kind: "release", Title: "Film.1080p.WEB", Video: Vid{Codec: "h264", Res: "1080p", HDR: "sdr", KBPS: 5000}, SizeGB: 5, Duration: 7200, Tracks: []media.AudioTrack{trk(0, cls, 6, 2000000)}}
		best, why := Plan(Prefs{Audio: AudioPrefs{Languages: []string{"eng"}, DropOtherLanguages: true}}, "eng", cur, []*Source{web}, Options{})
		if (best != nil) != want {
			t.Errorf("%s: %v %+v", cls, why, best)
		}
	}
}

// A version that brings nothing but a better lossy track is worth a download on its own.
func TestABetterLossyTrackAloneIsWorthADownload(t *testing.T) {
	for _, better := range []string{"ddp", "ddp_atmos"} {
		cur := &Source{ID: "existing", Title: "Film 1080p", Video: Vid{Codec: "h264", Res: "1080p", HDR: "sdr", KBPS: 8000}, SizeGB: 8, Duration: 7200, Tracks: []media.AudioTrack{trk(0, "ac3", 6, 640000)}}
		web := &Source{ID: "web", Kind: "release", Title: "Film.1080p.WEB", Video: Vid{Codec: "h264", Res: "1080p", HDR: "sdr", KBPS: 5000}, SizeGB: 5, Duration: 7200, Tracks: []media.AudioTrack{trk(0, better, 6, 768000)}}
		best, why := Plan(Prefs{Audio: AudioPrefs{Languages: []string{"eng"}, DropOtherLanguages: true}}, "eng", cur, []*Source{web}, Options{})
		if best == nil || best.VideoSource != "existing" || classes(best) != better {
			t.Fatalf("%s: %v %+v", better, why, best)
		}
	}
}

// Your order: 4K AV1, 4K HEVC, 1080p AV1, 1080p HEVC, 1080p H.264. Never a 4K in H.264 or without HDR.
func TestThe4KRules(t *testing.T) {
	cur := &Source{ID: "existing", Title: "Film 1080p", Video: Vid{Codec: "h264", Res: "1080p", HDR: "sdr", KBPS: 8000}, SizeGB: 8, Duration: 7200, Tracks: []media.AudioTrack{trk(0, "ddp", 6, 640000)}}
	rel := func(id, codec, res, hdr string) *Source {
		return &Source{ID: id, Kind: "release", Title: "Film." + id, Video: Vid{Codec: codec, Res: res, HDR: hdr, KBPS: 9000}, SizeGB: 9, Duration: 7200, Tracks: []media.AudioTrack{trk(0, "ddp", 6, 640000)}}
	}
	p := losslessPrefs(true)
	p.Audio.Requirements = nil
	order := []*Source{rel("uhd-av1", "av1", "2160p", "hdr10"), rel("uhd-hevc", "hevc", "2160p", "hdr10"), rel("hd-av1", "av1", "1080p", "sdr"), rel("hd-hevc", "hevc", "1080p", "sdr")}
	bad := []*Source{rel("uhd-h264", "h264", "2160p", "hdr10"), rel("uhd-sdr", "hevc", "2160p", "sdr")}
	for i, want := range order {
		best, why := Plan(p, "eng", cur, append(append([]*Source{}, order[i:]...), bad...), Options{})
		if best == nil || best.VideoSource != want.ID {
			t.Fatalf("want %s: %v %+v", want.ID, why, best)
		}
	}
	if best, _ := Plan(p, "eng", cur, bad, Options{}); best != nil && best.VideoSource != "existing" {
		t.Fatalf("a refused 4K was taken: %s", best.VideoSource)
	}
}
