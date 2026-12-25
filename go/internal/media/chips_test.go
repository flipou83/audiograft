package media

import (
	"os"
	"path/filepath"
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

func TestTheFilmsOfTheTestsAreWhatTheySay(t *testing.T) {
	for _, k := range Kinds {
		mi, err := Probe("chips/"+k+".mkv", Options{})
		if err != nil || KindOf(mi.Video) != k {
			t.Errorf("%s: %v", k, err)
		}
	}
	if v, err := ProcessorSpeed(); err != nil || v <= 0 {
		t.Error(v, err)
	}
}
