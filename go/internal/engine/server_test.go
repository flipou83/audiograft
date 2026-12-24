//go:build cgo

package engine

import (
	"strings"
	"testing"
	"time"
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
	oldTick, oldMax := checkTick, maxCheckWait
	checkTick, maxCheckWait = 5*time.Millisecond, time.Hour
	defer func() { checkTick, maxCheckWait = oldTick, oldMax }()
	for _, k := range []string{"a", "b", "z"} {
		c.DB.UpsertItem(k, F{"app": "radarr", "title": k})
	}
	if !c.checks.try("library film", true) || c.checks.try("another", true) {
		t.Fatal("one at a time")
	}
	order := make(chan string, 2)
	for _, k := range []string{"a", "b"} {
		go func() {
			if c.checks.enter(c, k, k, true) {
				order <- k
				time.Sleep(10 * time.Millisecond)
				c.checks.free()
			}
		}()
		for i := 0; i < 200 && c.checks.state().Waiting < map[string]int{"a": 1, "b": 2}[k]; i++ {
			time.Sleep(time.Millisecond)
		}
	}
	if !c.checks.wanted() {
		t.Fatal("the check of the library must give its place back")
	}
	if b := c.blocks(ServerState{Check: c.checks.state()}); len(b) != 1 || !strings.Contains(b[0].Text, "2 files wait") {
		t.Fatalf("%+v", b)
	}
	c.checks.free()
	if x, y := <-order, <-order; x != "a" || y != "b" {
		t.Fatal("the order is not kept", x, y)
	}
	time.Sleep(20 * time.Millisecond)
	if s := c.checks.state(); s.Busy || s.Waiting != 0 {
		t.Fatalf("%+v", s)
	}
	// a cancelled file leaves the line, one that waited long enough goes on
	c.checks.try("long", false)
	done := make(chan bool, 1)
	go func() {
		defer func() { done <- IsCancelled(recover()) }()
		c.checks.enter(c, "z", "z", false)
	}()
	time.Sleep(20 * time.Millisecond)
	c.Cancel("z", false)
	if !<-done || c.checks.wanted() {
		t.Fatal("still in the line after a cancel")
	}
	maxCheckWait = 10 * time.Millisecond
	if c.checks.enter(c, "a", "a", false) {
		t.Fatal("must not wait for ever")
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
