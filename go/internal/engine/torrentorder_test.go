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
	free := c.takeTorrentSlot("r0", false, func() {})
	got := make(chan string, 4)
	wait := func(k string) {
		done := c.takeTorrentSlot(k, false, func() {})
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
	hold := c.takeTorrentSlot("r0", false, func() {})
	func() {
		defer func() { _ = recover() }()
		c.takeTorrentSlot("r1", false, func() { panic("cancelled") })
	}()
	hold()
	if len(c.torrents.wait) != 0 {
		t.Fatal(c.torrents.wait)
	}
}
