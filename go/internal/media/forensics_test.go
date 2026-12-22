package media

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPacketComparisonAndUnreadableFile(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	dir := t.TempDir()
	a := filepath.Join(dir, "a.mkv")
	b := filepath.Join(dir, "b.mkv")
	gen := func(out, color string) {
		cmd := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=c="+color+":s=64x64:r=10:d=2", "-c:v", "libx264", "-y", out)
		if o, err := cmd.CombinedOutput(); err != nil {
			t.Skipf("cannot make a test video: %v %s", err, o)
		}
	}
	gen(a, "red")
	gen(b, "blue")
	pa, err := PacketHashes(a, "v", 0)
	if err != nil {
		t.Fatal(err)
	}
	pb, _ := PacketHashes(b, "v", 0)
	if got := ComparePackets(pa, pa); !strings.Contains(got, "identical") {
		t.Errorf("same file must read identical: %s", got)
	}
	if got := ComparePackets(pa, pb); !strings.Contains(got, "differ") {
		t.Errorf("different pictures must differ: %s", got)
	}
	if f := StreamFacts(a, "video", 0); !strings.Contains(f, "codec_name=h264") {
		t.Errorf("facts: %s", f)
	}
	junk := filepath.Join(dir, "x.mkv")
	_ = os.WriteFile(junk, []byte("<html>error page</html>"), 0o644)
	if u := Unreadable(junk); !strings.Contains(u, "text") {
		t.Errorf("a web page saved as video must be named: %s", u)
	}
}
