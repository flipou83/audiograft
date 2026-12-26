//go:build cgo

package engine

import (
	"math/rand"
	"os"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
)

// Found by whole runs of the program on a small library of real films (see reports/e2e.md).

// Your own file is damaged and nobody knows it yet: what it gives never comes out the same, whatever is downloaded with it.
func TestAFailureThatComesFromYourFileSaysItIsDamaged(t *testing.T) {
	needTools(t)
	c, dir := newTestCtx(t)
	target := swapReady(t, c, dir, "")
	_ = c.Cfg.Update(config.Map{"integrity": config.Map{"new": true, "library": true, "gpu_device": ""}})
	NewWorker(c, Hooks{})
	makeFilm(t, target, "120", "1")
	b, _ := os.ReadFile(target)
	r := rand.New(rand.NewSource(1))
	for i := 1; i < 12; i++ {
		r.Read(b[len(b)*i/13 : len(b)*i/13+20000])
	}
	write(t, target, string(b))
	sp := &StoredPlan{Keep: []int{0}}
	sp.Base.ID, sp.Base.Path = "existing", target
	storePlan(t, c, "radarr-1", "radarr", target, sp)
	fi, _ := os.Stat(target)
	c.DB.UpdateItem("radarr-1", F{"size": fi.Size(), "mtime": float64(fi.ModTime().UnixNano()) / 1e9})
	if err := c.Finalize("radarr-1"); err == nil {
		t.Fatal("a damaged copy was accepted")
	}
	if it := c.DB.GetItem("radarr-1"); !c.Damaged(*it) {
		t.Fatal("the next try would do the same again")
	}
}
