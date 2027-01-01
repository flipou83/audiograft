//go:build cgo

package engine

import (
	"fmt"
	"testing"

	"github.com/flipou83/audiograft/internal/arr"
)

// A file put first again goes first: its old place, further down, does not count any more.
func TestAFilePutFirstAgainGoesFirst(t *testing.T) {
	c, _ := newTestCtx(t)
	w := NewWorker(c, Hooks{})
	w.SetPinned([]string{"a", "b", "c"})
	w.SetPinned(append([]string{"c"}, w.Pinned()...))
	if got := fmt.Sprint(w.Pinned()); got != "[c a b]" {
		t.Fatal(got)
	}
}

// Sonarr gives a renamed episode another number: what is known of the file follows, and goes with it.
func TestTheNotesOfAFileFollowItsNumber(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("sonarr-1", F{"app": "sonarr", "title": "S", "path": "/a", "status": "done"})
	for _, k := range []string{"chapters:", anchorKey, "replace:"} {
		c.DB.KVSet(k+"sonarr-1", "x")
	}
	c.DB.Rekey("sonarr-1", "sonarr-2")
	var s string
	for _, k := range []string{"chapters:", anchorKey, "replace:"} {
		if !c.DB.KVGet(k+"sonarr-2", &s) || c.DB.KVGet(k+"sonarr-1", &s) {
			t.Error("left behind:", k)
		}
	}
	c.DB.DeleteItem("sonarr-2")
	c.DB.KVSet("true_picture|radarr-9", "x")
	c.DB.Prune(30, 1000)
	if c.DB.KVGet("true_picture|radarr-9", &s) {
		t.Error("the notes of the measure given up in 2.81 stay")
	}
	if c.DB.KVGet("chapters:sonarr-2", &s) {
		t.Error("the note of a file that is gone stays for ever")
	}
}

// Radarr that restarts is away: no film is to blame. An answer that says no is one.
func TestRadarrThatRestartsIsAway(t *testing.T) {
	for code, want := range map[int]bool{0: true, 503: true, 404: false, 400: false} {
		if AsAway(awayOr("Radarr", &arr.Error{Msg: "x", Code: code})) != want {
			t.Error(code)
		}
	}
	if awayOr("Radarr", nil) != nil {
		t.Error("nothing is wrong")
	}
}

// The percentage written for the page is the one just given, not the one before.
func TestTheStepSaysItsOwnPercentage(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "F", "status": "running"})
	c.Stage("radarr-1", "s", "Reading", "run", "", 10)
	c.Stage("radarr-1", "s", "", "run", "", 60)
	if p := c.DB.GetItem("radarr-1").Progress; p != 60 {
		t.Fatal(p)
	}
}
