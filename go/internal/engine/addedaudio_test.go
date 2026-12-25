//go:build cgo

package engine

import (
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/flipou83/audiograft/internal/media"
)

// A donor sound moved earlier is written without its first packets: that must not look like damage, while a really
// different sound must still be refused.
func TestAddedAudioMatchesWithAnEarlierMove(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	dir := t.TempDir()
	donor := filepath.Join(dir, "donor.mkv")
	other := filepath.Join(dir, "other.mkv")
	for path, freq := range map[string]string{donor: "440", other: "880"} {
		if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=frequency="+freq+":duration=20", "-c:a", "ac3", "-y", path).CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg: %v %s", err, out)
		}
	}
	md5Of := func(p string) string {
		s, err := media.StreamMD5(p, "a", 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	// what mkvmerge writes for a move of 1000 ms earlier: the donor without the packets starting before zero
	k, err := media.CutPackets(donor, 0, -1000, nil)
	if err != nil || k == 0 {
		t.Fatalf("cut: %d %v", k, err)
	}
	cut := filepath.Join(dir, "cut.mkv")
	if out, err := exec.Command("ffmpeg", "-v", "error", "-i", donor, "-map", "0:a:0", "-c", "copy", "-bsf:a", `noise=drop=lt(n\,`+strconv.Itoa(k)+`)`, "-y", cut).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	tr := PlanTrack{Ordinal: 0, DelayMS: -1000.4}
	if same, n, shift, err := addedAudioMatches(donor, tr, md5Of(cut), true, 0, nil, nil); err != nil || !same || n != k || shift != -1000 {
		t.Errorf("cut sound refused: same=%v cut=%d shift=%d err=%v", same, n, shift, err)
	}
	// one packet more or less at the edge of the cut is allowed for
	cut1 := filepath.Join(dir, "cut1.mkv")
	if out, err := exec.Command("ffmpeg", "-v", "error", "-i", donor, "-map", "0:a:0", "-c", "copy", "-bsf:a", `noise=drop=lt(n\,`+strconv.Itoa(k+1)+`)`, "-y", cut1).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if same, _, _, _ := addedAudioMatches(donor, tr, md5Of(cut1), true, 0, nil, nil); !same {
		t.Error("a packet more at the edge should be allowed")
	}
	// a different sound, or the whole donor when a cut was expected far beyond one packet, is refused
	if same, _, _, _ := addedAudioMatches(donor, tr, md5Of(other), true, 0, nil, nil); same {
		t.Error("a different sound was accepted")
	}
	// no move, or a move later: the whole sound must be identical
	if same, n, _, _ := addedAudioMatches(donor, PlanTrack{Ordinal: 0, DelayMS: -0.4}, md5Of(donor), true, 0, nil, nil); !same || n != 0 {
		t.Error("an unmoved sound must match as a whole")
	}
	if same, _, _, _ := addedAudioMatches(donor, PlanTrack{Ordinal: 0, DelayMS: 0}, md5Of(cut), true, 0, nil, nil); same {
		t.Error("a cut sound without a move must be refused")
	}
}

func TestDTSHDMayReadAsCoreAfterMuxing(t *testing.T) {
	for _, w := range []string{"dtshd_ma", "dtshd_hra", "dts_x"} {
		if !readsAsCore(w, "dts") {
			t.Errorf("%s reported as dts must not fail on its own", w)
		}
	}
	if readsAsCore("truehd_atmos", "truehd") || readsAsCore("ddp_atmos", "ddp") || readsAsCore("dts", "ac3") {
		t.Error("only a DTS-HD track read as its core is tolerated")
	}
}
