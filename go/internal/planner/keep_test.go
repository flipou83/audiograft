package planner

import (
	"fmt"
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
