package media

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func chipThat(t *testing.T, script string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "ffmpeg")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	old, pause := SystemFFmpeg, chipPause
	SystemFFmpeg, chipPause = p, 10*time.Millisecond
	t.Cleanup(func() { SystemFFmpeg, chipPause = old, pause })
}

func filmWithSound(t *testing.T) (string, *Info) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "f.mkv")
	if out, err := exec.Command(Exe("ffmpeg"), "-v", "error", "-f", "lavfi", "-i", "testsrc=s=160x90:d=20", "-f", "lavfi", "-i", "sine=d=20", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "ac3", p).CombinedOutput(); err != nil {
		t.Skip(string(out))
	}
	mi, err := Probe(p, DefaultOptions)
	if err != nil {
		t.Fatal(err)
	}
	return p, mi
}

// The chip is given back as soon as the picture is read: the sound and the second looks are for the processor.
func TestTheChipIsGivenBackAfterThePicture(t *testing.T) {
	p, mi := filmWithSound(t)
	chipThat(t, `printf 'frame=500\nout_time_us=20000000\nprogress=end\n' >&2`)
	free := 0
	r, err := CheckIntegrity(p, mi, CheckOptions{Device: "/dev/x", Front: true, ChipFree: func() { free++ }}, nil)
	_ = r
	if err != nil || free != 1 {
		t.Fatalf("%v %v, given back %d times", r, err, free)
	}
}

// A chip that fails to start at a busy moment is asked again before the processor is given the whole picture; one that
// says that it cannot read this kind of film is not asked again for the next ones.
func TestTheChipIsAskedTwiceButNotForever(t *testing.T) {
	p, mi := filmWithSound(t)
	mark := filepath.Join(t.TempDir(), "asked")
	chipThat(t, `if [ ! -e `+mark+` ]; then touch `+mark+`; echo "Device setup failed: busy" >&2; exit 1; fi
printf 'frame=500\nout_time_us=20000000\nprogress=end\n' >&2`)
	if r, err := CheckIntegrity(p, mi, CheckOptions{Device: "/dev/y"}, nil); err != nil || !r.GPU {
		t.Fatalf("%+v %v", r, err)
	}
	chipThat(t, `echo "Failed setup for format vaapi: hwaccel initialisation returned error." >&2; sleep 1`)
	why := ""
	old := rateEvery
	rateEvery = time.Nanosecond
	defer func() { rateEvery = old }()
	r, err := CheckIntegrity(p, mi, CheckOptions{Device: "/dev/z", Rate: func(x Rate) { why = x.Reason }}, nil)
	if err != nil || r.GPU || r.State == "damaged" || !strings.Contains(why, "cannot read this film") {
		t.Fatalf("%+v %v %q", r, err, why)
	}
	if _, no := refusals.Load("/dev/z" + KindOf(mi.Video)); !no {
		t.Error("the refusal must be remembered")
	}
}

// A test that failed at a busy moment is made again later; one the maker confirms is not.
func TestAFailedChipTestIsMadeAgain(t *testing.T) {
	oldTry, oldAgain := chipTry, readsAgain
	defer func() {
		chipTry, readsAgain = oldTry, oldAgain
		delete(reads, "/dev/busy")
		delete(readsAt, "/dev/busy")
	}()
	busy, asked := true, 0
	chipTry = func(_, _ string) bool { asked++; return !busy }
	if r := chipReads("/dev/busy"); len(r) != 0 || asked != len(Kinds) {
		t.Fatal(r, asked)
	}
	busy, readsAgain = false, 0
	if chipReads("/dev/busy"); asked != len(Kinds) {
		t.Fatal("nobody says that an unknown chip should read more: asked again for nothing")
	}
}
