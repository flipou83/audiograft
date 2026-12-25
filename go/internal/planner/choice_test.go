package planner

import (
	"fmt"
	"testing"

	"github.com/flipou83/audiograft/internal/media"
)

func snd(lang, cls string, ch int) media.AudioTrack {
	return media.AudioTrack{Lang: lang, Codec: cls, Cls: cls, Channels: ch, Features: media.FeaturesOf(cls)}
}

func version(id, title string, v Vid, tracks ...media.AudioTrack) *Source {
	for i := range tracks {
		tracks[i].Ordinal = i
	}
	return &Source{ID: id, Title: title, Video: v, Tracks: tracks, SizeGB: 5, Duration: 7000}
}

func serverPrefs(langs ...string) Prefs {
	p := Prefs{Fallback: "keep_current"}
	p.Video.VideoFirst = true
	p.Audio.Languages, p.Audio.AnySound, p.Audio.DropOtherLanguages, p.Audio.PreferVFQ = langs, true, true, true
	return p
}

// An extended film finds its French in the only extended version that has it, however many versions of the other cut
// are online with a better French.
func TestTheLendersAreChosenAmongTheSameCut(t *testing.T) {
	v := Vid{Codec: "hevc", Res: "1080p", HDR: "sdr", KBPS: 9000}
	low := Vid{Codec: "h264", Res: "720p", HDR: "sdr"}
	for _, others := range []int{3, 30} {
		cur := version("existing", "Film.2020.Extended.1080p.x265-ME", v, snd("eng", "dtshd_ma", 6), snd("eng", "ddp", 6))
		l := []*Source{version("ext", "Film.2020.Extended.FRENCH.720p.x264-A", low, snd("fra", "ac3", 6))}
		for i := range others {
			l = append(l, version(fmt.Sprint("t", i), fmt.Sprintf("Film.2020.FRENCH.720p.x264-T%d", i), low, snd("fra", "truehd_atmos", 8)))
		}
		plan, why := Plan(serverPrefs("fra", "eng"), "eng", cur, l, Options{NoRemux: true, Lightest: true})
		if plan == nil || len(plan.Donors) != 1 || plan.Donors[0].Source != "ext" {
			t.Errorf("%d versions of the other cut: %+v %s", others, plan, why)
		}
	}
}

// The same for the Québec voices: a plain VFQ of the right cut counts more than a better one of another cut.
func TestTheVFQIsLookedForInTheSameCut(t *testing.T) {
	v, low := Vid{Codec: "hevc", Res: "1080p", HDR: "sdr", KBPS: 9000}, Vid{Codec: "h264", Res: "720p", HDR: "sdr"}
	vfq := func(cls string) media.AudioTrack { x := snd("fra", cls, 6); x.Title = "VFQ"; return x }
	cur := version("existing", "Film.2020.Extended.1080p.x265-ME", v, snd("eng", "ddp", 6), snd("fra", "ddp", 6))
	l := []*Source{version("ext", "Film.2020.Extended.VFQ.720p.x264-A", low, vfq("ac3"))}
	for i := range 4 { // a better French of the right cut takes the places of the ordinary wishes
		l = append(l, version(fmt.Sprint("f", i), fmt.Sprintf("Film.2020.Extended.VFF.720p.x264-F%d", i), low, snd("fra", "ddp", 8)))
	}
	for i := range 12 {
		l = append(l, version(fmt.Sprint("t", i), fmt.Sprintf("Film.2020.VFQ.720p.x264-T%d", i), low, vfq("truehd_atmos")))
	}
	plan, why := Plan(serverPrefs("fra", "eng"), "eng", cur, l, Options{NoRemux: true, Lightest: true})
	if plan == nil || !plan.vfq {
		t.Errorf("%+v %s", plan, why)
	}
}

// A French TrueHD goes with a French Dolby Digital that every player reads: the only version that has one is not
// forgotten because many others hold a TrueHD.
func TestThePlainDolbyIsNotCrowdedOut(t *testing.T) {
	v, low := Vid{Codec: "hevc", Res: "1080p", HDR: "sdr", KBPS: 9000}, Vid{Codec: "h264", Res: "720p", HDR: "sdr"}
	for _, others := range []int{3, 30} {
		cur := version("existing", "Film.2020.1080p.x265-ME", v, snd("eng", "ddp", 6))
		l := []*Source{version("dd", "Film.2020.FRENCH.720p.DD5.1.x264-A", low, snd("fra", "ac3", 6))}
		for i := range others {
			l = append(l, version(fmt.Sprint("t", i), fmt.Sprintf("Film.2020.FRENCH.720p.TrueHD.x264-T%d", i), low, snd("fra", "truehd", 6)))
		}
		plan, why := Plan(serverPrefs("fra", "eng"), "eng", cur, l, Options{NoRemux: true, Lightest: true})
		if plan == nil || len(plan.Donors) != 2 {
			t.Errorf("%d versions in TrueHD: %s %s", others, why, zzSay(plan))
		}
	}
}

// Two versions lend a sound worth the same: the one already downloaded is taken, else the smaller one, whoever
// answered first. The choice made while the work goes on stays the same one.
func TestAtTheSameScoreTheLighterOneWins(t *testing.T) {
	v, low := Vid{Codec: "hevc", Res: "1080p", HDR: "sdr", KBPS: 9000}, Vid{Codec: "h264", Res: "720p", HDR: "sdr"}
	for _, here := range []bool{false, true} {
		plans := map[string]bool{}
		for _, turned := range []bool{false, true} {
			cur := version("existing", "Film.2020.1080p.x265-ME", v, snd("eng", "ddp", 6))
			small := version("small", "Film.2020.FRENCH.720p.x264-A", low, snd("fra", "ddp", 6))
			big := version("big", "Film.2020.FRENCH.720p.x264-B", low, snd("fra", "ddp", 8))
			big.SizeGB, big.Here = 20, here
			l := []*Source{small, big}
			if turned {
				l = []*Source{big, small}
			}
			plan, why := Plan(serverPrefs("fra", "eng"), "eng", cur, l, Options{NoRemux: true, Lightest: true})
			if plan == nil {
				t.Fatal(why)
			}
			plans[plan.Donors[0].Source] = true
		}
		want := map[bool]string{false: "small", true: "big"}[here]
		if len(plans) != 1 || !plans[want] {
			t.Errorf("downloaded=%v: %v", here, plans)
		}
	}
}

// The same release in Usenet and in torrent: the copy of the protocol that comes first, whichever was answered first.
func TestTheCopyOfThePreferredProtocolIsKept(t *testing.T) {
	copyOf := func(id string, penalty float64) *Source {
		s := version(id, "Film.2020.FRENCH.1080p.x264-A", Vid{Codec: "h264", Res: "1080p"}, snd("fra", "ddp", 6))
		s.Penalty = penalty
		return s
	}
	for _, l := range [][]*Source{{copyOf("torrent", 0.3), copyOf("usenet", 0)}, {copyOf("usenet", 0), copyOf("torrent", 0.3)}} {
		if got := Dedupe(l); len(got) != 1 || got[0].ID != "usenet" {
			t.Errorf("%s kept", got[0].ID)
		}
	}
}
