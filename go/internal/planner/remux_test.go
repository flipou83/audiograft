package planner

import (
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
