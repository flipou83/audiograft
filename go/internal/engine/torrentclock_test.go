//go:build cgo

package engine

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
)

// An update of Audiograft gave every torrent a new start: with one update a day, a silent one held its place for a week.
func TestTheClockOfATorrentOutlivesAnUpdate(t *testing.T) {
	c, _ := newTestCtx(t)
	u := fakeQbit(t, func(p string, r *http.Request) string {
		switch p {
		case "torrents/info":
			return `[{"hash":"h","name":"Film","state":"stalledDL","progress":0.5,"downloaded":500}]`
		case "torrents/files":
			return `[{"index":0,"name":"a.mkv","size":1000,"progress":0.5}]`
		case "transfer/info":
			return `{"connection_status":"connected"}`
		}
		return "Ok."
	})
	setClients(t, c, u, "")
	h := Handle{Client: "qbit", ID: "h", File: &DlFile{0, "a.mkv", 1000}}
	c.Sleep = func(time.Duration) { time.Sleep(5 * time.Millisecond) }
	_ = c.Cfg.Update(config.Map{"download": config.Map{"torrent_stall_hours": 24}})

	// silent for a day less a moment before the update
	c.keepTorrentClock(h, torrentWatch{progress: 0.5, bytes: 500, idle: 24*time.Hour - 30*time.Millisecond}, torrentPace{begun: true, progress: 0.4, run: time.Hour})
	if w, p := c.torrentClock(h); w.idle < 23*time.Hour || p.run != time.Hour || p.progress != 0.4 || !w.last.IsZero() || !p.last.IsZero() {
		t.Fatal(w, p)
	}
	_, err := c.WaitDone(h, Item{Key: "k"}, func(float64, string) {}, time.Hour, time.Hour)
	if AsTooSlow(err) == false || !strings.Contains(err.Error(), "24 h") {
		t.Fatalf("%T %v", err, err)
	}
	c.DeleteDownloads([]Handle{h}, "test")
	if len(c.DB.KVPrefix(clockKey)) != 0 {
		t.Fatal("the clock of a torrent that is gone stays")
	}
	if !strings.Contains(linesFor(c, h), "silent for") {
		t.Fatal(linesFor(c, h))
	}
}

func linesFor(c *Ctx, h Handle) string {
	c.DB.DlAdd(h.Client, h.ID, "k", "Film", 1, "")
	return c.torrentLines()
}

// The speed was measured over two hours in a row without Usenet: on a busy server that never happened.
func TestThePaceOfATorrentSurvivesUsenet(t *testing.T) {
	var p torrentPace
	now, left := time.Now(), 0.0
	p.see(now, 0.1, false)
	for i := range 300 {
		now = now.Add(time.Minute)
		if x := p.see(now, 0.1+float64(i)*0.00001, i%3 == 0); x > 0 {
			left = x
			if i < 150 || i > 200 {
				t.Fatal("two hours of its own turn are three hours here:", i)
			}
			break
		}
	}
	if left < 500 {
		t.Fatal(left)
	}
}

// Its qBittorrent has lost its VPN for good: the other one takes the torrent over.
func TestATorrentLeavesAClientWithoutInternet(t *testing.T) {
	c, _ := newTestCtx(t)
	client := func(status *string) string {
		return fakeQbit(t, func(p string, r *http.Request) string {
			switch p {
			case "torrents/info":
				return `[{"hash":"h","name":"Film","state":"stalledDL","progress":0.2,"downloaded":200}]`
			case "torrents/files":
				return `[{"index":0,"name":"a.mkv","size":1000,"progress":0.2}]`
			case "transfer/info":
				return fmt.Sprintf(`{"connection_status":%q}`, *status)
			}
			return "v5.3.1"
		})
	}
	off, other := "disconnected", "disconnected"
	setClients(t, c, client(&off), "")
	_ = c.Cfg.Update(config.Map{"qbittorrent2": config.Map{"url": client(&other)}})
	h := Handle{Client: "qbit", ID: "h", File: &DlFile{0, "a.mkv", 1000}}
	run := func() (err error) {
		n := 0
		c.Sleep = func(time.Duration) {
			time.Sleep(5 * time.Millisecond)
			if n++; n > 30 {
				panic("still waiting")
			}
		}
		defer func() {
			if r := recover(); r != nil && r != "still waiting" {
				panic(r)
			}
		}()
		c.keepTorrentClock(h, torrentWatch{progress: 0.2, bytes: 200, cut: 3*time.Hour - 20*time.Millisecond}, torrentPace{})
		_, err = c.WaitDone(h, Item{Key: "k"}, func(float64, string) {}, time.Hour, time.Hour)
		return err
	}
	if err := run(); err != nil {
		t.Fatal("the other one has no way out either: it waits", err)
	}
	other = "connected"
	var cut *cutOff
	if err := run(); !errors.As(err, &cut) {
		t.Fatalf("%T %v", err, err)
	}
}
