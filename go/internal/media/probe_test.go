package media

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestFeaturesAndClasses(t *testing.T) {
	cases := []struct {
		codec, profile string
		atmos, dtsx    bool
		want           string
	}{
		{"truehd", "", true, false, "truehd_atmos"}, {"truehd", "", false, false, "truehd"}, {"eac3", "Dolby Digital Plus + Dolby Atmos", false, false, "ddp_atmos"},
		{"ac3", "", false, false, "ac3"}, {"dts", "DTS-HD MA", false, false, "dtshd_ma"}, {"dts", "DTS-HD MA", false, true, "dts_x"},
		{"dts", "DTS-HD HRA", false, false, "dtshd_hra"}, {"dts", "DTS", false, false, "dts"}, {"pcm_s24le", "", false, false, "pcm"}, {"flac", "", false, false, "flac"},
	}
	for _, c := range cases {
		if got := AudioClass(c.codec, c.profile, c.atmos, c.dtsx); got != c.want {
			t.Errorf("AudioClass(%q,%q) = %q, want %q", c.codec, c.profile, got, c.want)
		}
	}
	has := func(cls, f string) bool { return AudioTrack{Cls: cls}.HasFeature(f) }
	if !has("truehd_atmos", "lossless_spatial") || !has("dtshd_ma", "lossy") || has("ac3", "lossless") || !has("ddp_atmos", "lossy_spatial") {
		t.Error("features of the classes are wrong")
	}
	if !LangMatches("und", "original", "eng") || LangMatches("und", "fra", "eng") || !LangMatches("fra", "fre", "eng") {
		t.Error("language matching is wrong")
	}
	if EditionOf("Film.2001.Directors.Cut.1080p") != "directors_cut" || EditionOf("Film.2001.1080p") != "theatrical" {
		t.Error("edition")
	}
}

// Reads a real file made by ffmpeg when ffmpeg is installed (skipped otherwise).
func TestProbeRealFile(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	f := filepath.Join(t.TempDir(), "a.mkv")
	out, err := exec.Command("ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc=size=1920x1080:rate=24:duration=2",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=2", "-f", "lavfi", "-i", "sine=frequency=880:duration=2",
		"-c:v", "libx264", "-c:a", "ac3", "-ac", "6", "-map", "0:v", "-map", "1:a", "-map", "2:a",
		"-metadata:s:a:0", "language=fre", "-metadata:s:a:1", "language=eng", f).CombinedOutput()
	if err != nil {
		t.Skipf("ffmpeg could not make the file: %s", out)
	}
	o := DefaultOptions
	o.MediaInfo = false
	info, err := Probe(f, o)
	if err != nil {
		t.Fatal(err)
	}
	if info.Video == nil || info.Video.Res != "1080p" || info.Video.Codec != "h264" || info.Video.HDR != "sdr" {
		t.Fatalf("video: %+v", info.Video)
	}
	if len(info.Audio) != 2 || info.Audio[0].Cls != "ac3" || info.Audio[0].Channels != 6 || info.Audio[0].Lang != "fra" || info.Audio[1].Lang != "eng" {
		t.Fatalf("audio: %+v", info.Audio)
	}
	md5a, err := StreamMD5(f, "a", 0, 0)
	md5b, _ := StreamMD5(f, "a", 0, 0)
	if err != nil || len(md5a) != 32 || md5a != md5b {
		t.Fatalf("stream hash: %q %q %v", md5a, md5b, err)
	}
	if _, err := Probe(filepath.Join(t.TempDir(), "missing.mkv"), o); err == nil {
		t.Fatal("a missing file must be an error")
	}
}
