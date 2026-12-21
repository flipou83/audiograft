package planner

import (
	"compress/gzip"
	"encoding/json"
	"os"
	"strings"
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
	// Dolby comes before a DTS core: a client without DTS reads only the Dolby one
	out, used := AddMissingCores([]Pair{{v, &hd}}, []*Source{d})
	if len(out) != 2 || out[1].T.Cls != "ac3" || !used["d"] {
		t.Fatalf("%+v", out)
	}
	// only a DTS core on offer, and the DTS-HD has none of its own: the core is the last resort
	d2 := &Source{ID: "d2", Tracks: []media.AudioTrack{core}}
	if out, _ := AddMissingCores([]Pair{{v, &hd}}, []*Source{d2}); len(out) != 2 || out[1].T.Cls != "dts" {
		t.Fatalf("%+v", out)
	}
	// its core is inside, but a DTS core plays nowhere without DTS: the Dolby track is still added
	hd.NoCore = false
	if out, _ := AddMissingCores([]Pair{{v, &hd}}, []*Source{d}); len(out) != 2 || out[1].T.Cls != "ac3" {
		t.Fatalf("%+v", out)
	}
	if out, _ := AddMissingCores([]Pair{{v, &hd}}, []*Source{d2}); len(out) != 1 {
		t.Fatal("a DTS core was added although it is no fallback")
	}
	// a language that already has a Dolby track needs nothing; TrueHD alone gets one too
	if out, _ := AddMissingCores([]Pair{{v, &hd}, {d, &d.Tracks[0]}}, []*Source{d}); len(out) != 2 {
		t.Fatal("added without need")
	}
	th := media.AudioTrack{Cls: "truehd", Lang: "eng", Channels: 8}
	if out, _ := AddMissingCores([]Pair{{v, &th}}, []*Source{d}); len(out) != 2 || out[1].T.Cls != "ac3" {
		t.Fatalf("%+v", out)
	}
}

// The Hunchback case: the file has a Dolby track, the other release only DTS-HD. The plan must keep a Dolby track.
func TestDolbyTrackIsNotReplacedByDTSAlone(t *testing.T) {
	cur := &Source{ID: "cur", Video: Vid{Codec: "hevc", Res: "1080p"}, Tracks: []media.AudioTrack{{Ordinal: 0, Cls: "ddp", Lang: "eng", Channels: 6}}}
	hdOnly := &Source{ID: "v", Video: Vid{Codec: "hevc", Res: "1080p"}, Tracks: []media.AudioTrack{{Ordinal: 0, Cls: "dtshd_ma", Lang: "eng", Channels: 6}}}
	if lg, bad := LosesUniversal(cur, []Pair{{hdOnly, &hdOnly.Tracks[0]}}); !bad || lg != "eng" {
		t.Fatal("DTS alone in place of Dolby was accepted")
	}
	if _, bad := LosesUniversal(cur, []Pair{{hdOnly, &hdOnly.Tracks[0]}, {cur, &cur.Tracks[0]}}); bad {
		t.Fatal("DTS with the Dolby track kept was refused")
	}
	if _, bad := LosesUniversal(cur, nil); bad {
		t.Fatal("a language that is gone is not a loss of fallback")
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

// The release the video comes from brings all its languages: only the wished ones (and those of the current file) stay.
func TestDropUnwantedLanguages(t *testing.T) {
	P := Prefs{Audio: AudioPrefs{Languages: []string{"eng", "fra", "original"}, DropOtherLanguages: true}}
	mk := func(l string) media.AudioTrack { return media.AudioTrack{Cls: "ac3", Lang: l, Channels: 6} }
	cur := &Source{ID: "existing", Tracks: []media.AudioTrack{mk("eng"), mk("jpn")}}
	v := &Source{ID: "v", Tracks: []media.AudioTrack{mk("eng"), mk("fra"), mk("deu"), mk("ita"), mk("und"), mk("nld")}}
	var final []Pair
	for i := range cur.Tracks {
		final = append(final, Pair{cur, &cur.Tracks[i]})
	}
	for i := range v.Tracks {
		final = append(final, Pair{v, &v.Tracks[i]})
	}
	out := DropUnwantedLanguages(P, "eng", cur, final)
	var got []string
	for _, pr := range out {
		got = append(got, pr.Src.ID+":"+pr.T.Lang)
	}
	want := "existing:eng existing:jpn v:eng v:fra v:und"
	if strings.Join(got, " ") != want {
		t.Fatalf("%v", got)
	}
	if n := len(DropUnwantedLanguages(Prefs{Audio: AudioPrefs{Languages: []string{"eng"}}}, "eng", cur, final)); n != len(final) {
		t.Fatalf("no wish, nothing dropped: %d", n)
	}
}

// A richer track replaces the plainer one it contains, but TrueHD alone keeps its Dolby fallback.
func TestDropSupersededTracks(t *testing.T) {
	P := Prefs{Audio: AudioPrefs{DropOtherLanguages: true}}
	mk := func(cls string, ch int, lang string) media.AudioTrack {
		return media.AudioTrack{Cls: cls, Lang: lang, Channels: ch}
	}
	base := &Source{ID: "b", Tracks: []media.AudioTrack{{Ordinal: 0, Cls: "ddp", Lang: "eng", Channels: 6}, {Ordinal: 1, Cls: "ddp", Lang: "fra", Channels: 6}}}
	don := &Source{ID: "d", Tracks: []media.AudioTrack{mk("ddp_atmos", 8, "eng"), mk("truehd", 6, "eng"), mk("dts_x", 8, "fra"), mk("dtshd_ma", 6, "fra")}}
	var final []Pair
	for i := range base.Tracks {
		final = append(final, Pair{base, &base.Tracks[i]})
	}
	for i := range don.Tracks {
		final = append(final, Pair{don, &don.Tracks[i]})
	}
	out, dropped := DropSupersededTracks(P, final, base)
	var got []string
	for _, pr := range out {
		got = append(got, pr.T.Lang+":"+pr.T.Cls)
	}
	if strings.Join(got, " ") != "fra:ddp eng:ddp_atmos eng:truehd fra:dts_x" || len(dropped) != 1 || dropped[0] != 0 {
		t.Fatalf("%v %v", got, dropped)
	}
}

func TestCommentaryTracksAreDropped(t *testing.T) {
	P := Prefs{Audio: AudioPrefs{DropOtherLanguages: true}}
	b := &Source{ID: "b", Tracks: []media.AudioTrack{{Ordinal: 0, Cls: "dtshd_ma", Lang: "eng", Channels: 6}, {Ordinal: 1, Cls: "ac3", Lang: "eng", Channels: 2, Title: "Director's Commentary"}}}
	final := []Pair{{b, &b.Tracks[0]}, {b, &b.Tracks[1]}}
	out, dropped := DropSupersededTracks(P, final, b)
	if len(out) != 1 || len(dropped) != 1 || dropped[0] != 1 {
		t.Fatalf("%v %v", out, dropped)
	}
}

// A file already made keeps only the languages you asked for: the others are taken out of it.
func TestOwnUnwantedLanguagesAreRemoved(t *testing.T) {
	P := Prefs{Audio: AudioPrefs{Languages: []string{"eng", "fra", "original"}, DropOtherLanguages: true}}
	tr := func(l string) media.AudioTrack {
		return media.AudioTrack{Cls: "ac3", Lang: l, Channels: 6, Codec: "ac3"}
	}
	cur := &Source{ID: "existing", Kind: "existing", Video: Vid{Codec: "hevc", Res: "1080p"}, SizeGB: 8,
		Tracks: []media.AudioTrack{tr("eng"), tr("fra"), tr("deu"), tr("ita")}}
	for i := range cur.Tracks {
		cur.Tracks[i].Ordinal = i
	}
	if ul := UnwantedLanguages(P, "eng", cur.Tracks); len(ul) != 2 {
		t.Fatalf("%v", ul)
	}
	combo, why := Plan(P, "eng", cur, nil, Options{})
	if combo == nil || len(combo.Drop) != 2 {
		t.Fatalf("want deu and ita dropped, got %+v (%s)", combo, why)
	}
}

// A version that only keeps its sound is marked "video refused": it can still give its audio tracks to the file, in the
// same way, but it can never be chosen as the video. Real cases where a donor's audio is used while the video stays.
func TestSoundOnlySourceStillGivesItsAudio(t *testing.T) {
	f, err := os.Open("testdata/golden_planner.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zr, _ := gzip.NewReader(f)
	var cases []goldenCase
	if err := json.NewDecoder(zr).Decode(&cases); err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, c := range cases {
		if c.Opts.Scorer || c.Opts.SizeCaps != nil {
			continue
		}
		cur := c.Current.source()
		var cands []*Source
		for _, g := range c.Candidates {
			cands = append(cands, g.source())
		}
		o := Options{}
		plan, _ := Plan(c.Prefs, c.Orig, cur, cands, o)
		if plan == nil || plan.VideoSource != cur.ID || len(plan.Donors) != 1 || len(plan.Donors[0].Tracks) == 0 {
			continue
		}
		id := plan.Donors[0].Source
		for _, x := range cands {
			if x.ID == id {
				x.VideoBlocked = []string{"only the sound of this version was kept"}
			}
		}
		again, why := Plan(c.Prefs, c.Orig, cur, cands, o)
		if again == nil || len(again.Donors) != 1 || again.Donors[0].Source != id || len(again.Donors[0].Tracks) != len(plan.Donors[0].Tracks) {
			t.Fatalf("a sound-only donor was not used the same way: %+v (%s)", again, why)
		}
		if checked++; checked >= 40 {
			break
		}
	}
	if checked < 5 {
		t.Fatalf("only %d usable cases", checked)
	}
}

func TestVideoFirstOrder(t *testing.T) {
	P := Prefs{}
	v := func(res, codec string, dv, h10p bool, kbps int) Vid {
		return Vid{Res: res, Codec: codec, DV: dv, HDR10Plus: h10p, KBPS: kbps}
	}
	cases := []struct {
		name string
		a, b Vid
		want int
	}{
		{"4K HEVC beats 1080p AV1", v("2160p", "hevc", false, false, 0), v("1080p", "av1", false, false, 0), 1},
		{"AV1 beats HEVC at the same resolution", v("2160p", "av1", false, false, 0), v("2160p", "hevc", false, false, 0), 1},
		{"1080p HEVC beats 1080p H.264 even without HDR", v("1080p", "hevc", false, false, 0), v("1080p", "h264", false, false, 0), 1},
		{"Dolby Vision + HDR10+ beats plain at the same codec", v("2160p", "av1", true, true, 0), v("2160p", "av1", false, false, 0), 1},
		{"Dolby Vision beats HDR10+", v("2160p", "av1", true, false, 0), v("2160p", "av1", false, true, 0), 1},
		{"a clearly higher bit rate wins", v("2160p", "av1", false, false, 20000), v("2160p", "av1", false, false, 12000), 1},
		{"within 10 % is the same", v("2160p", "av1", false, false, 12500), v("2160p", "av1", false, false, 12000), 0},
		{"codec beats HDR", v("2160p", "av1", false, false, 0), v("2160p", "hevc", true, true, 0), 1},
	}
	for _, c := range cases {
		if got := compareVideo(P, c.a, c.b); got != c.want {
			t.Errorf("%s: got %d want %d", c.name, got, c.want)
		}
		if got := compareVideo(P, c.b, c.a); got != -c.want {
			t.Errorf("%s (reversed): got %d want %d", c.name, got, -c.want)
		}
	}
}

// With "video first", a better video is taken even when the sound that comes with it is worse.
func TestVideoFirstTakesTheBetterVideoWhateverTheSound(t *testing.T) {
	P := Prefs{Video: VideoPrefs{VideoFirst: true}, Audio: AudioPrefs{Languages: []string{"eng", "original"}}}
	good := media.AudioTrack{Ordinal: 0, Cls: "truehd_atmos", Lang: "eng", Channels: 8, Codec: "truehd", Confirmed: true}
	poor := media.AudioTrack{Ordinal: 0, Cls: "ac3", Lang: "eng", Channels: 6, Codec: "ac3", Confirmed: true}
	cur := &Source{ID: "cur", Kind: "existing", Video: Vid{Res: "1080p", Codec: "h264"}, SizeGB: 30, Tracks: []media.AudioTrack{good}, Duration: 7200}
	cand := &Source{ID: "web", Kind: "release", Title: "Movie.2020.2160p.WEB-DL.AV1", Video: Vid{Res: "2160p", Codec: "av1", HDR: "hdr10"}, SizeGB: 12,
		Tracks: []media.AudioTrack{poor}, Duration: 7200}
	combo, why := Plan(P, "eng", cur, []*Source{cand}, Options{})
	if combo == nil || combo.VideoSource != "web" {
		t.Fatalf("the 4K AV1 should be taken: %+v (%s)", combo, why)
	}
	P.Video.VideoFirst = false
	if combo, _ := Plan(P, "eng", cur, []*Source{cand}, Options{}); combo != nil && combo.VideoSource == "web" {
		t.Log("without video first the same video is also taken here")
	}
}

// With "video first" a 720p version can still give its sound to a 1080p file (it can never become the video).
func TestVideoFirstLetsALowResolutionVersionGiveItsSound(t *testing.T) {
	f, err := os.Open("testdata/golden_planner.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zr, _ := gzip.NewReader(f)
	var cases []goldenCase
	if err := json.NewDecoder(zr).Decode(&cases); err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, c := range cases {
		if c.Opts.Scorer || c.Opts.SizeCaps != nil {
			continue
		}
		cur := c.Current.source()
		if resRank[cur.Video.Res] < 3 {
			continue
		}
		for _, g := range c.Candidates {
			d := g.source()
			plan, _ := Plan(c.Prefs, c.Orig, cur, []*Source{d}, Options{})
			if plan == nil || plan.VideoSource != cur.ID || len(plan.Donors) != 1 || len(plan.Donors[0].Tracks) == 0 {
				continue
			}
			low := *d
			low.Video.Res = "720p"
			if again, _ := Plan(c.Prefs, c.Orig, cur, []*Source{&low}, Options{}); again != nil {
				t.Fatal("without video first a 720p version must still be left out")
			}
			P := c.Prefs
			P.Video.VideoFirst = true
			again, why := Plan(P, c.Orig, cur, []*Source{&low}, Options{})
			if again == nil || len(again.Donors) != 1 || again.Donors[0].Source != d.ID || again.VideoSource != cur.ID {
				t.Fatalf("the 720p donor was not used with video first: %+v (%s)", again, why)
			}
			if checked++; checked >= 25 {
				return
			}
			break
		}
	}
	if checked < 3 {
		t.Fatalf("only %d usable cases", checked)
	}
}

// The order of the kinds of sound: lossless first (TrueHD Atmos, DTS:X, TrueHD, DTS-HD MA, FLAC), then DD+ Atmos, DTS-HD HRA,
// DD+, Opus, DTS core, DD, AAC, MP3.
func TestClassRankOrder(t *testing.T) {
	order := []string{"truehd_atmos", "dts_x", "truehd", "dtshd_ma", "flac", "ddp_atmos", "dtshd_hra", "ddp", "opus", "dts", "ac3", "aac", "mp3"}
	for i := 1; i < len(order); i++ {
		if ClassRank[order[i-1]] <= ClassRank[order[i]] {
			t.Errorf("%s should rank above %s", order[i-1], order[i])
		}
	}
}

func lossT(ord int, cls, lang string, ch int) media.AudioTrack {
	return media.AudioTrack{Ordinal: ord, Cls: cls, Lang: lang, Channels: ch, Bitrate: 1000}
}

// One lossless track per family and language: TrueHD Atmos beats TrueHD, DTS:X beats DTS-HD MA, FLAC only without them,
// PCM / ALAC / WavPack / Monkey's Audio never (unless they are all a language has).
func TestCodecPolicyKeepsOneLosslessPerFamily(t *testing.T) {
	v := &Source{ID: "v"}
	d := &Source{ID: "d"}
	all := []media.AudioTrack{lossT(0, "truehd_atmos", "eng", 8), lossT(1, "truehd", "eng", 8), lossT(2, "dts_x", "eng", 8), lossT(3, "dtshd_ma", "eng", 8),
		lossT(4, "flac", "eng", 6), lossT(5, "pcm", "eng", 6), lossT(6, "ddp", "eng", 6), lossT(7, "dtshd_ma", "fra", 6), lossT(8, "flac", "fra", 2), lossT(9, "alac", "deu", 2)}
	v.Tracks, d.Tracks = all[:5], all[5:]
	var final []Pair
	for i := range v.Tracks {
		final = append(final, Pair{v, &v.Tracks[i]})
	}
	for i := range d.Tracks {
		final = append(final, Pair{d, &d.Tracks[i]})
	}
	out, dropped := ApplyCodecPolicy(final, v)
	var got []string
	for _, p := range out {
		got = append(got, p.T.Lang+":"+p.T.Cls)
	}
	want := "eng:truehd_atmos eng:dts_x eng:ddp fra:dtshd_ma deu:alac"
	if strings.Join(got, " ") != want {
		t.Fatalf("got %v, want %s", got, want)
	}
	if len(dropped) != 3 || dropped[0] != 1 || dropped[1] != 3 || dropped[2] != 4 {
		t.Fatalf("dropped from the video's own file: %v", dropped)
	}
	// FLAC stays when no TrueHD / DTS exists for the language
	f := &Source{ID: "f", Tracks: []media.AudioTrack{lossT(0, "flac", "eng", 6), lossT(1, "pcm", "eng", 6)}}
	out, _ = ApplyCodecPolicy([]Pair{{f, &f.Tracks[0]}, {f, &f.Tracks[1]}}, f)
	if len(out) != 1 || out[0].T.Cls != "flac" {
		t.Fatalf("%+v", out)
	}
	// a donor's PCM is never offered
	pcmOnly := &Source{ID: "p", Tracks: []media.AudioTrack{lossT(0, "pcm", "eng", 6), lossT(1, "ddp", "eng", 6)}}
	if c := withoutNever(pcmOnly); len(c.Tracks) != 1 || c.Tracks[0].Cls != "ddp" || len(pcmOnly.Tracks) != 2 {
		t.Fatal("PCM offered by a donor")
	}
}

// The tracks are ordered by codec first, English before French inside the same codec.
func TestTracksAreOrderedByCodecThenEnglishFirst(t *testing.T) {
	P := Prefs{Audio: AudioPrefs{Languages: []string{"fra", "eng"}}}
	s := &Source{ID: "s", Tracks: []media.AudioTrack{lossT(0, "ddp", "eng", 6), lossT(1, "truehd_atmos", "fra", 8), lossT(2, "dts_x", "eng", 8),
		lossT(3, "truehd_atmos", "eng", 8), lossT(4, "dts_x", "fra", 8), lossT(5, "ddp", "fra", 6)}}
	var final []Pair
	for i := range s.Tracks {
		final = append(final, Pair{s, &s.Tracks[i]})
	}
	var got []string
	for _, p := range OrderTracks(P, "eng", final) {
		got = append(got, p.T.Lang+":"+p.T.Cls)
	}
	if want := "eng:truehd_atmos fra:truehd_atmos eng:dts_x fra:dts_x eng:ddp fra:ddp"; strings.Join(got, " ") != want {
		t.Fatalf("got %v", got)
	}
}
