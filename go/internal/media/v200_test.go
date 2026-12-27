package media

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMarkFrench(t *testing.T) {
	fr := func(title string) AudioTrack { return AudioTrack{Lang: "fra", Cls: "ac3", Channels: 6, Title: title} }
	for _, x := range []struct {
		name   string
		tracks []AudioTrack
		want   string
	}{
		{"Film.2020.VFQ.1080p.WEB", []AudioTrack{{Lang: "eng"}, fr("")}, "/VFQ"},
		{"Film.2020.VFQ.1080p.WEB", []AudioTrack{fr("Surround 5.1")}, "VFQ"},
		{"Film.2020.MULTi.VF2.VFQ.1080p", []AudioTrack{fr("")}, ""},
		{"Film.2020.VFQ.1080p", []AudioTrack{fr(""), fr("")}, "/"},
		{"Film.2020.VFQ.1080p", []AudioTrack{fr("VFF")}, "VFF"},
		{"Film.2020.VFQ.1080p", []AudioTrack{fr("Français DD 5.1")}, ""}, // named by Audiograft, without a mark
		{"Film.2020.1080p", []AudioTrack{fr("Français (Canada)"), fr("Français (France)")}, "VFQ/VFF"},
		{"Film.2020.TRUEFRENCH.1080p", []AudioTrack{fr("")}, ""},
	} {
		var l []string
		for _, a := range MarkFrench(x.name, x.tracks) {
			l = append(l, a.FrenchVoice())
		}
		if got := strings.Join(l, "/"); got != x.want {
			t.Errorf("%s %v: %q, wanted %q", x.name, x.tracks, got, x.want)
		}
	}
	if n := MarkFrench("x", []AudioTrack{fr("Français (Canada)")})[0].StandardName(); n != "Français (Québec) DD 5.1" {
		t.Error(n)
	}
}

func TestABigHoleIsDamage(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip()
	}
	p := filepath.Join(t.TempDir(), "f.mkv")
	if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=size=640x360:rate=24:duration=100", "-vf", "noise=alls=30:allf=t",
		"-c:v", "libx264", "-preset", "ultrafast", "-g", "24", p).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	mi, err := Probe(p, Options{})
	if err != nil {
		t.Fatal(err)
	}
	good, _ := os.ReadFile(p)
	for _, x := range []struct {
		part  float64
		state string
	}{{0, "ok"}, {0.004, "slight"}, {0.05, "damaged"}, {0.3, "damaged"}} {
		b := append([]byte(nil), good...)
		from := int(0.4 * float64(len(b)))
		clear(b[from : from+int(x.part*float64(len(b)))])
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		r, err := CheckIntegrity(p, mi, CheckOptions{}, nil)
		if err != nil || r.State != x.state {
			t.Errorf("%.1f %% missing: %+v %v, wanted %s", x.part*100, r, err, x.state)
		}
	}
}
