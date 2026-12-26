package media

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Two graphics chips: a film goes to the one that reads its codec.
func TestEachFilmGoesToTheChipThatReadsIt(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "renderD128"), filepath.Join(dir, "renderD129")
	for _, p := range []string{a, b} {
		_ = os.WriteFile(p, nil, 0o600)
	}
	nodes, nv, try := renderNodes, nvidiaNode, chipTry
	defer func() { renderNodes, nvidiaNode, chipTry = nodes, nv, try }()
	renderNodes, nvidiaNode = filepath.Join(dir, "renderD*"), filepath.Join(dir, "none")
	for _, d := range []string{a, b} { // they work
		gpuSeen[d], gpuAt[d] = "", time.Now()
	}
	tries := 0
	chipTry = func(d, film string) bool {
		tries++
		k := filepath.Base(film)
		return k == "h264_8.mkv" || k == "hevc_8.mkv" || k == "hevc_10.mkv" || d == b && (k == "av1_8.mkv" || k == "av1_10.mkv")
	}
	v := func(c, p string) *Video { return &Video{Codec: c, PixFmt: p} }
	for _, x := range []struct {
		v    *Video
		pref string
		want string
	}{{v("hevc", "yuv420p10le"), a, a}, {v("av1", "yuv420p10le"), a, b}, {v("h264", "yuv420p"), b, b}, {v("h264", "yuv420p10le"), a, ""}, {v("hevc", "yuv422p10le"), a, ""},
		{v("hevc", "yuv420p"), "", ""}, {nil, a, ""}} {
		if got := ChipFor(x.v, x.pref); got != x.want {
			t.Errorf("%+v: %q, wanted %q", x.v, got, x.want)
		}
	}
	gpuSeen[a] = "the graphics chip does not answer" // the chosen one is out of order: the other takes over
	if got := ChipFor(v("hevc", "yuv420p"), a); got != b {
		t.Error("the other chip must take over:", got)
	}
	if tries != 2*len(Kinds) {
		t.Error("each chip is tried once for each kind:", tries)
	}
	if l := Chips(); len(l) != 2 || l[0].OK || !l[1].Reads["av1_10"] {
		t.Error(l)
	}
}

func TestTheModelSaysWhatToExpect(t *testing.T) {
	for id, want := range map[string]string{
		"8086 5912": "HD Graphics 630|hevc_10", "8086 46d1": "|av1_10", "8086 56a0": "|av1_10", "8086 1912": "|hevc_8", "8086 1616": "|h264_8",
		"10de 2204": "|av1_10", "10de 2704": "|av1_10", "10de 1b80": "|hevc_10", "10de 1e87": "|hevc_10",
		"1002 73bf": "|av1_10", "1002 743f": "|hevc_10", "1002 744c": "|av1_10", "1002 67df": "|hevc_10", "8086 9999": "|",
	} {
		v, d := id[:4], id[5:]
		name, best, _ := strings.Cut(want, "|")
		if name != "" && modelName(v, d) != name {
			t.Error(id, modelName(v, d))
		}
		got, last := expected(v, d), ""
		for _, k := range []string{"h264_8", "hevc_8", "hevc_10", "av1_10"} {
			if got[k] {
				last = k
			}
		}
		if last != best {
			t.Errorf("%s (%s): up to %q, wanted %q", id, models()[id], last, best)
		}
	}
	// a card that should read AV1 and does not: said, and the test wins
	dir := t.TempDir()
	class, nodes, nv, try := drmClass, renderNodes, nvidiaNode, chipTry
	defer func() { drmClass, renderNodes, nvidiaNode, chipTry = class, nodes, nv, try }()
	node := filepath.Join(dir, "renderD200")
	drmClass, renderNodes, nvidiaNode = dir+"/class", dir+"/renderD*", dir+"/none"
	_ = os.WriteFile(node, nil, 0o600)
	_ = os.MkdirAll(drmClass+"/renderD200/device", 0o755)
	_ = os.WriteFile(drmClass+"/renderD200/device/vendor", []byte("0x8086\n"), 0o600)
	_ = os.WriteFile(drmClass+"/renderD200/device/device", []byte("0x56a0\n"), 0o600)
	gpuSeen[node], gpuAt[node] = "", time.Now()
	chipTry = func(_, film string) bool { return !strings.Contains(film, "av1") }
	l := Chips()
	if len(l) != 1 || l[0].Name != "Intel" || l[0].Model == "" || strings.Join(l[0].Lacks, ",") != "av1_8,av1_10" {
		t.Errorf("%+v", l)
	}
	if ChipFor(&Video{Codec: "av1", PixFmt: "yuv420p"}, node) != "" {
		t.Error("the test wins over the model")
	}
	old := readsAgain
	readsAgain, chipTry = 0, func(_, _ string) bool { return true } // it had only been a busy moment
	defer func() { readsAgain = old }()
	if ChipFor(&Video{Codec: "av1", PixFmt: "yuv420p"}, node) != node {
		t.Error("what its maker says it reads is tried again")
	}
}

func TestTheFilmsOfTheTestsAreWhatTheySay(t *testing.T) {
	for _, k := range Kinds {
		mi, err := Probe("chips/"+k+".mkv", Options{})
		if err != nil || KindOf(mi.Video) != k {
			t.Errorf("%s: %v", k, err)
		}
	}
	if v, err := ProcessorSpeed(1); err != nil || v <= 0 {
		t.Error(v, err)
	}
}

// ffmpeg 5 reads AV1 with the processor when it is asked for the chip: the decoder that only works with a chip is named.
func TestAChipThatCannotReadAV1SaysSo(t *testing.T) {
	a := strings.Join(chipArgs("/dev/dri/renderD128", "av1"), " ")
	if !strings.HasSuffix(a, "-c:v av1") || strings.Contains(strings.Join(chipArgs("/dev/dri/renderD128", "hevc"), " "), "-c:v") {
		t.Fatal(a)
	}
	// without any chip at all, this decoder gives no picture, and its complaint is understood
	out, err := exec.Command(Exe("ffmpeg"), "-v", "error", "-nostdin", "-c:v", "av1", "-i", "chips/av1_10.mkv", "-map", "0:v:0", "-f", "null", "-").CombinedOutput()
	if err == nil && framesRead.Match(out) || !refused.Match(out) {
		t.Fatalf("%v %s", err, out)
	}
}
