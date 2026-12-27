//go:build cgo

package engine

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/mux"
)

func TestTheLinesInAnotherLanguage(t *testing.T) {
	needTools(t)
	c, dir := newTestCtx(t)
	do := func(name string, a ...string) {
		t.Helper()
		if out, err := exec.Command(name, a...).CombinedOutput(); err != nil {
			t.Fatal(name, err, string(out))
		}
	}
	srt := func(name string, n int) string {
		var b strings.Builder
		for i := 0; i < n; i++ {
			s := float64(i) * 100 / float64(n)
			fmt.Fprintf(&b, "%d\n00:%02d:%02d,%03d --> 00:%02d:%02d,%03d\nline %d\n\n", i+1, int(s)/60, int(s)%60, int(s*1000)%1000, int(s+.1)/60, int(s+.1)%60, int((s+.1)*1000)%1000, i)
		}
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	full, few := srt("full.srt", 400), srt("few.srt", 9)
	plain := filepath.Join(dir, "plain.mkv")
	do("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=s=64x64:r=5:d=100", "-f", "lavfi", "-i", "sine=d=100", "-c:v", "libx264", "-c:a", "ac3", "-metadata:s:a:0", "language=eng", plain)
	donor := filepath.Join(dir, "donor.mkv")
	do("mkvmerge", "-q", "-o", donor, plain, "--language", "0:fre", full, "--language", "0:fre", few, "--language", "0:ger", few)

	l, err := mux.Subtitles(donor)
	if err != nil || len(l) != 3 || l[0].Forced || !l[1].Forced || !l[1].Unsaid || l[2].Forced {
		t.Fatalf("nine lines beside four hundred: %+v %v", l, err)
	}
	d := []PlanDonor{{ID: "g", Path: donor, Sync: SyncResult{OK: true, DelayMS: 500}}}
	got := c.lendSigns("k", plain, plain, nil, d)
	if len(got) != 1 || got[0].Langs != "fra" || got[0].DelayMS != 500 || len(got[0].IDs) != 1 || got[0].IDs[0] != l[1].ID {
		t.Fatalf("%+v", got)
	}
	if again := c.lendSigns("k", donor, donor, nil, d); len(again) != 0 {
		t.Fatal("the film has them already", again)
	}
	// only its sound is kept, with these lines
	small, out := filepath.Join(dir, "small.mka"), filepath.Join(dir, "new.mkv")
	do("mkvmerge", append(append([]string{"-q", "-o", small, "--no-video"}, c.signsArgs(donor)...), donor)...)
	if l, _ = mux.Subtitles(small); len(l) != 1 || !l[0].Forced || l[0].Unsaid || l[0].Lang != "fra" {
		t.Fatalf("%+v", l)
	}
	a := &assembly{c: c, basePath: plain, plan: StoredPlan{Signs: c.lendSigns("k", plain, plain, nil, []PlanDonor{{ID: "g", Path: small, Sync: SyncResult{OK: true, DelayMS: 500}}})}}
	spec := mux.Spec{Out: out, Base: plain, KeepAll: true}
	a.signs(&spec)
	cmd, err := mux.BuildCommand(spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = mux.Run(cmd, nil); err != nil {
		t.Fatal(err)
	}
	if l, _ = mux.Subtitles(out); len(l) != 1 || !l[0].Forced || l[0].Unsaid || l[0].Lang != "fra" {
		t.Fatalf("they are in the new film, and shown by themselves: %+v", l)
	}
	first, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "s:0", "-read_intervals", "%+#1", "-show_entries", "packet=pts_time", "-of", "csv=p=0", out).Output()
	if err != nil || !strings.HasPrefix(string(first), "0.5") {
		t.Fatal("moved with the sound of their version:", string(first), err)
	}

	// a film that is already there: it is only marked, once
	_ = c.Cfg.Update(config.Map{"signs": config.Map{"library": true}})
	it := inLibrary(t, c, "radarr-1", donor, "up_to_date")
	w := careWorker(t, c)
	size := it.Size
	c.DB.AddChange("radarr-1", "applied", Change{SizeAfter: &size})
	c.DB.KVSet("dubs:radarr-1", dubNote{File: careID(it.Size, it.MTime), Title: "x"})
	if !w.careOnce() {
		t.Fatal("one film to mark")
	}
	if l, _ = mux.Subtitles(donor); !l[1].Forced || l[1].Unsaid || l[0].Forced || l[2].Forced {
		t.Fatalf("%+v", l)
	}
	it = *c.DB.GetItem("radarr-1")
	if !c.builtHere(it) {
		t.Fatal("it is still a film built here")
	}
	var n dubNote
	if c.DB.KVGet("dubs:radarr-1", &n); n.File != careID(it.Size, it.MTime) {
		t.Fatal("what was measured in the film stays true")
	}
	if w.careOnce() {
		t.Fatal("once is enough")
	}
}
