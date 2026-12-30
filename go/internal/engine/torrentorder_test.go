//go:build cgo

package engine

import (
	"fmt"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
)

// The places among the torrents follow the alphabetical order, whoever looks first.
func TestThePlacesOfTheTorrentsFollowTheOrder(t *testing.T) {
	c, _ := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"search_order": "alphabetical", "download": config.Map{"torrent_slots": 1}, "search": config.Map{"protocol_priority": "usenet"}, "sabnzbd": config.Map{"url": "http://127.0.0.1:1", "api_key": "k", "enabled": true}, "qbittorrent": config.Map{"url": "http://127.0.0.1:1"}})
	NewWorker(c, Hooks{})
	titles := map[string]string{"r1": "Chicken Run (2000)", "r2": "2 Fast 2 Furious (2003)", "r3": "A Beautiful Mind (2001)", "r4": "Zodiac (2007)"}
	for k, title := range titles {
		c.DB.UpsertItem(k, F{"app": "radarr", "title": title, "status": "ready"})
		c.DB.KVSet(rescueKey+k, Now())
	}
	if !rescues(c.Config()) {
		t.Fatal("Usenet, then torrents")
	}
	c.Sleep = func(time.Duration) { time.Sleep(time.Millisecond) }
	free := c.takeTorrentSlot("r0", 1, false, func() {})
	got := make(chan string, 4)
	wait := func(k string) {
		done := c.takeTorrentSlot(k, 1, false, func() {})
		got <- titles[k]
		time.Sleep(20 * time.Millisecond)
		done()
	}
	go wait("r1")
	for i := 0; i < 1000; i++ {
		c.torrents.mu.Lock()
		n := len(c.torrents.wait)
		c.torrents.mu.Unlock()
		if n == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	// Chicken Run waits: only the very first of those that are prepared may come and wait before it
	if l := c.withoutFullLine(c.DB.ReadyItems()); len(l) != 1 || l[0].Key != "r2" {
		t.Fatal(l)
	}
	go wait("r4")
	go wait("r3")
	go wait("r2")
	time.Sleep(50 * time.Millisecond)
	free()
	var order []string
	for range 4 {
		order = append(order, <-got)
	}
	if s := fmt.Sprint(order); s != "[2 Fast 2 Furious (2003) A Beautiful Mind (2001) Chicken Run (2000) Zodiac (2007)]" {
		t.Fatal(s)
	}
	time.Sleep(50 * time.Millisecond)
	c.torrents.mu.Lock()
	used, line := c.torrents.used, len(c.torrents.wait)
	c.torrents.mu.Unlock()
	if used != 0 || line != 0 {
		t.Fatal(used, line)
	}
	// one that is cancelled while it waits leaves the line
	hold := c.takeTorrentSlot("r0", 1, false, func() {})
	func() {
		defer func() { _ = recover() }()
		c.takeTorrentSlot("r1", 1, false, func() { panic("cancelled") })
	}()
	hold()
	if len(c.torrents.wait) != 0 {
		t.Fatal(c.torrents.wait)
	}
}

// No largest number: as many as the drive can hold once all of them are complete.
func TestTorrentsAreOnlyLimitedByTheRoom(t *testing.T) {
	c, _ := newTestCtx(t)
	c.disk.st = DiskState{Path: "/x", FreeGB: 1200, TotalGB: 1800, KeepGB: 200} // 1000 GB really free, 900 for the torrents
	c.Sleep = func(time.Duration) { time.Sleep(time.Millisecond) }
	var all []func()
	for i := range 40 {
		key := fmt.Sprint("r", i)
		all = append(all, c.takeTorrentSlot(key, 20, false, func() { t.Fatal("there is room for 45:", i) }))
		c.DB.DlAdd("qbit", key, key, "x", 20, "g") // begun: counted once
	}
	if gb, _ := c.torrentSpace(); gb < 99 || gb > 101 {
		t.Fatal(gb)
	}
	looks := 0
	big := make(chan func())
	go func() { big <- c.takeTorrentSlot("big", 150, false, func() { looks++ }) }()
	for { // one that does not fit yet lets a smaller one pass
		c.torrents.mu.Lock()
		n := len(c.torrents.wait)
		c.torrents.mu.Unlock()
		if n == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	c.takeTorrentSlot("small", 10, false, func() {})()
	select {
	case <-big:
		t.Fatal("it does not fit")
	case <-time.After(50 * time.Millisecond):
	}
	for i := range 5 { // five are complete: what they took is taken, what they still had to receive is not
		c.DB.DlRelease("qbit", fmt.Sprint("r", i))
		all[i]()
	}
	select {
	case done := <-big:
		done()
	case <-time.After(5 * time.Second):
		t.Fatal("there is room now")
	}
	for _, f := range all {
		f()
	}
	if c.torrents.used != 0 {
		t.Fatal(c.torrents.used)
	}
	// larger than the whole drive, and nothing else under way: it is not held for ever
	c.disk.st.FreeGB = 210
	c.takeTorrentSlot("huge", 90, false, func() {})()
}

// The drive is full of torrents: the one blocked for the longest time gives its room.
func TestABlockedTorrentGivesItsRoom(t *testing.T) {
	c, _ := newTestCtx(t)
	c.disk.st = DiskState{Path: "/x", FreeGB: 300, TotalGB: 1800, KeepGB: 200}
	c.Sleep = func(time.Duration) { time.Sleep(time.Millisecond) }
	if c.roomWanted() {
		t.Fatal("nobody waits")
	}
	free := c.takeTorrentSlot("a", 60, false, func() {})
	c.DB.DlAdd("qbit", "a", "a", "x", 60, "g")
	for id, h := range map[string]float64{"a": 0.5, "b": 2, "c": 5, "d": 9} {
		c.DB.DlAdd("qbit", id, id, "x", 1, "g")
		c.keepTorrentClock(Handle{Client: "qbit", ID: id}, torrentWatch{progress: 0.2, bytes: 1, idle: time.Duration(h * float64(time.Hour))}, torrentPace{})
	}
	c.DB.DlRoot("qbit", "d", "/x/d") // complete: it is waiting to be used, not blocked
	c.takeTorrentSlot("e", 95, false, func() {
		if !c.roomWanted() {
			t.Error("it waits for room")
		}
		free()
		c.disk.mu.Lock()
		c.disk.st.FreeGB = 900
		c.disk.mu.Unlock()
	})()
	if c.roomWanted() {
		t.Fatal("no more")
	}
	c.dropBlocked()
	if c.dropped("b") || !c.dropped("c") || c.dropped("c") {
		t.Fatal("the longest, once")
	}
}
