//go:build cgo

package engine

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
)

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("never: " + what)
		}
	}
}

// The long reading of your own file, after a refused verification, must not keep the place of the assembly.
func TestLookingAtYourFileLeavesTheAssemblyLine(t *testing.T) {
	c, dir := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"integrity": config.Map{"library": true, "gpu_device": ""}})
	path := filepath.Join(dir, "Film.mkv")
	if out, err := exec.Command(media.Exe("ffmpeg"), "-v", "error", "-f", "lavfi", "-i", "testsrc=d=3:s=128x72", "-pix_fmt", "yuv420p", path).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "Film", "path": path, "size": fi.Size(), "mtime": float64(fi.ModTime().Unix())})
	NewWorker(c, Hooks{})
	c.builds.try("radarr:1", "Film", false)
	c.checks.try("other", "Other", false)
	c.parts = map[string]*partState{"radarr:1": {}}
	done := make(chan struct{})
	go func() { defer close(done); c.lookAtYourFile("radarr:1") }()
	until(t, "waiting for the video check, the assembly place given back", func() bool {
		at, _ := c.builds.count()
		_, waiting := c.checks.count()
		return at == 0 && waiting == 1
	})
	c.mu.Lock()
	_, stale := c.parts["radarr:1"]
	c.mu.Unlock()
	if stale {
		t.Fatal("the pieces of the refused file would hide the progress")
	}
	c.checks.free("other")
	<-done
	if at, waiting := c.checks.count(); at != 0 || waiting != 0 {
		t.Fatalf("the check place must be given back: %d %d", at, waiting)
	}
}

// A film that waits is not stuck while the one ahead is alive, even in a step that does not move the line.
func TestAWaitingFilmFollowsTheStepOfTheOneAhead(t *testing.T) {
	c, _ := newTestCtx(t)
	c.builds.try("ahead", "Ahead", false)
	c.builds.moved = time.Now().Add(-time.Hour)
	c.Step("ahead", "Verifying sound alignment in the new file", 50)
	c.Step("behind", "Waiting for the assembly: number 1 of 1", 0)
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.builds.enter(c, "behind", "Behind", false, one, func(int, int) {})
	}()
	until(t, "the clock of the waiting film is recent", func() bool {
		_, waiting := c.builds.count()
		_, m, _ := c.StepClock("behind")
		_, a, _ := c.StepClock("ahead")
		return waiting == 1 && m.Equal(a)
	})
	c.builds.free("ahead")
	<-done
}
