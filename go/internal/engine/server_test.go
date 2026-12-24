//go:build cgo

package engine

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
)

func TestNFSBytesCountsEachServerOnce(t *testing.T) {
	one := "device 192.168.1.10:/mnt/a mounted on /media/Films with fstype nfs4 statvers=1.1\n\topts:\trw\n\tbytes:\t1 2 0 0 5000 700 3 4\n"
	other := "device proc mounted on /proc with fstype proc\ndevice /dev/sda mounted on /config with fstype ext4\n"
	r, w, ok := nfsBytes(other + one + strings.Replace(one, "/media/Films", "/films-again", 1))
	if !ok || r != 5000 || w != 700 {
		t.Fatal(r, w, ok)
	}
	if _, _, ok := nfsBytes(other); ok {
		t.Fatal("no NFS here")
	}
}

func TestCheckLine(t *testing.T) {
	c, _ := newTestCtx(t)
	old := checkTick
	checkTick = 5 * time.Millisecond
	defer func() { checkTick = old }()
	keys := []string{"a", "b", "d", "z"}
	for _, k := range keys {
		c.DB.UpsertItem(k, F{"app": "radarr", "title": k})
		c.Step(k, "x", 0)
	}
	if !c.checks.try(libraryKey, "library film", true) || c.checks.try("y", "another", true) {
		t.Fatal("one at a time")
	}
	enter := func(k string) {
		c.checks.enter(c, k, k, true, one, func(p, of int) { c.Step(k, waitText("the video check", p, of), 0) })
	}
	order := make(chan string, 3)
	for n, k := range keys[:3] {
		go func() {
			enter(k)
			order <- k
			time.Sleep(10 * time.Millisecond)
			c.checks.free(k)
		}()
		for i := 0; i < 400 && c.checks.state().Waiting <= n; i++ {
			time.Sleep(time.Millisecond)
		}
	}
	if !c.checks.wanted() {
		t.Fatal("the check of the library must give its place back")
	}
	c.checks.move(libraryKey, 40)
	if x := c.LineOf("b"); x == nil || x.Place != 2 || x.Of != 3 || x.Line != "check" {
		t.Fatalf("%+v", x)
	}
	if b := c.blocks(ServerState{Check: c.checks.state()}); len(b) != 1 || !strings.Contains(b[0].Text, "3 film(s) wait") || !strings.Contains(b[0].Text, "40 %") {
		t.Fatalf("%+v", b)
	}
	// those who wait live as long as the front of the line moves, and only that long
	w := &Worker{c: c}
	c.checks.mu.Lock()
	c.checks.moved = time.Now().Add(-3 * time.Hour)
	c.checks.mu.Unlock()
	time.Sleep(20 * time.Millisecond)
	if w.StuckFor("finalize", "b") == 0 {
		t.Fatal("the line is frozen: it must be said")
	}
	c.checks.move(libraryKey, 41)
	time.Sleep(20 * time.Millisecond)
	if w.StuckFor("finalize", "b") != 0 {
		t.Fatal("the line moves: a film that waits is not a problem")
	}
	c.checks.free(libraryKey)
	if x, y, z := <-order, <-order, <-order; x+y+z != "abd" {
		t.Fatal("the order is not kept", x, y, z)
	}
	time.Sleep(30 * time.Millisecond)
	if s := c.checks.state(); s.Busy || s.Waiting != 0 {
		t.Fatalf("%+v", s)
	}
	// a cancelled film leaves the line
	c.checks.try("long", "long", false)
	done := make(chan bool, 1)
	go func() {
		defer func() { done <- IsCancelled(recover()) }()
		enter("z")
	}()
	time.Sleep(20 * time.Millisecond)
	c.Cancel("z", false)
	if !<-done || c.checks.wanted() {
		t.Fatal("still in the line after a cancel")
	}
}

func TestPartsWithTheVideoCheck(t *testing.T) {
	c, _ := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"integrity": config.Map{"new": true}})
	c.DB.UpsertItem("k", F{"app": "radarr", "title": "k"})
	plan := StoredPlan{Keep: []int{0}}
	plan.Base.ID = "x"
	c.startParts("k", plan, &media.Info{Audio: []media.AudioTrack{{Cls: "dd", Channels: 6}}}, nil)
	kinds := func() (s string) {
		l, _ := c.Parts("k")
		for _, p := range l {
			s += fmt.Sprintf("%s %.0f, ", p.Kind, p.Pct)
		}
		return s
	}
	c.part("k", "s", partFinal, 40, "Assembling")
	if x := kinds(); x != "video 50, audio 60, final 40, check 0, " {
		t.Fatal(x)
	}
	c.part("k", "s", partCheck, 0, "In the queue")
	if x := kinds(); x != "video 100, audio 100, final 100, check 0, " {
		t.Fatal(x)
	}
	c.part("k", "s", partCheck, 100, "Checked")
	c.part("k", "s", partFinal, 95, "Putting in place")
	if x := kinds(); x != "video 100, audio 100, final 95, check 100, " {
		t.Fatal(x)
	}
}

func TestServerState(t *testing.T) {
	c, _ := newTestCtx(t)
	s := c.Server()
	if s.Cores == 0 || s.MemTotal <= 0 || s.CPU != nil {
		t.Fatalf("%+v", s)
	}
	c.server.prev.at = time.Now().Add(-3 * time.Second)
	time.Sleep(50 * time.Millisecond)
	if s = c.Server(); s.Blocks == nil {
		t.Fatal("blocks must be a list")
	}
}
