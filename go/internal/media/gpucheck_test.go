package media

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A chip that is not there: a small program takes its place, does the work with the processor, and says what we want.
func fakeChip(t *testing.T, says, doing string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "ffmpeg")
	real, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is missing")
	}
	script := "#!/bin/sh\nshift 6\n" + says + "\n" + strings.ReplaceAll(doing, "REAL", real) + "\n"
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	old := SystemFFmpeg
	SystemFFmpeg = p
	t.Cleanup(func() { SystemFFmpeg = old })
}

func film(t *testing.T, secs string) (string, *Info) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "f.mkv")
	out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=s=640x360:r=24:d="+secs, "-f", "lavfi", "-i", "anoisesrc=r=48000:a=0.3:d="+secs,
		"-c:v", "libx264", "-preset", "ultrafast", "-g", "48", "-c:a", "ac3", p).CombinedOutput()
	if err != nil {
		t.Skip(string(out))
	}
	mi, err := Probe(p, Options{})
	if err != nil {
		t.Fatal(err)
	}
	return p, mi
}

func spoil(t *testing.T, p string, at ...float64) {
	t.Helper()
	b, _ := os.ReadFile(p)
	for _, f := range at {
		i := int(f * float64(len(b)))
		for j := 0; j < 30000; j++ {
			b[i+j] = 0
		}
	}
	_ = os.WriteFile(p, b, 0o644)
}

func TestChipCheck(t *testing.T) {
	p, mi := film(t, "90")
	o := CheckOptions{Device: "/dev/dri/renderD128", Front: true}

	fakeChip(t, "", `exec REAL "$@"`)
	if r, err := CheckIntegrity(p, mi, o, nil); err != nil || r.State != "ok" || !r.GPU {
		t.Fatalf("a good film: %+v %v", r, err)
	}
	// ffmpeg would go on with the processor without a word: it must be noticed at once, and said
	rateEvery = 10 * time.Millisecond
	defer func() { rateEvery = 3 * time.Second }()
	fakeChip(t, `echo "[hevc @ 0x1] Failed setup for format vaapi: hwaccel initialisation returned error." >&2`, `exec REAL "$@"`)
	var last Rate
	o.Rate = func(r Rate) { last = r }
	if r, err := CheckIntegrity(p, mi, o, nil); err != nil || r.State != "ok" || r.GPU || !strings.Contains(last.Reason, "Failed setup") || last.FPS <= 0 {
		t.Fatalf("a chip that refuses: %+v %+v %v", r, last, err)
	}
	// complaints of the chip about good pictures are checked by the processor, only at these places
	fakeChip(t, "", `REAL "$@"; for i in 1 2 3 4 5 6 7 8; do echo "out_time_us=$((i*10000000))" >&2; echo "hardware accelerator failed to decode picture" >&2; done; echo "out_time_us=90000000" >&2`)
	if r, err := CheckIntegrity(p, mi, o, nil); err != nil || r.State != "ok" || !r.GPU {
		t.Fatalf("false alarms: %+v %v", r, err)
	}
	// it stops half way: the processor reads the picture to the end
	fakeChip(t, "", `REAL -t 40 "$@"; exit 1`)
	if r, err := CheckIntegrity(p, mi, o, nil); err != nil || r.State != "ok" || r.GPU {
		t.Fatalf("half way: %+v %v", r, err)
	}
	// stopped on purpose, also while the sound is still being read
	fakeChip(t, "", `exec REAL "$@"`)
	so := o
	so.Stop = func() bool { return true }
	if _, err := CheckIntegrity(p, mi, so, nil); !errors.Is(err, ErrStopped) {
		t.Fatal(err)
	}
	// the caller gives up in the middle: nothing keeps running
	func() {
		defer func() { recover() }()
		_, _ = CheckIntegrity(p, mi, o, func(float64) { panic("cancelled") })
		t.Error("the panic was lost")
	}()

	// real damage is found, and said the same way with or without a chip
	fakeChip(t, "", `exec REAL "$@"`)
	spoil(t, p, 0.2, 0.4, 0.6, 0.8)
	with, e1 := CheckIntegrity(p, mi, o, nil)
	without, e2 := CheckIntegrity(p, mi, CheckOptions{Front: true}, nil)
	if e1 != nil || e2 != nil || with.State != "damaged" || without.State != "damaged" {
		t.Fatalf("damage: %+v %v / %+v %v", with, e1, without, e2)
	}
}
