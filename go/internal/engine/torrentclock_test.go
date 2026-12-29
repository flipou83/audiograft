//go:build cgo

package engine

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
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
		c.keepTorrentClock(h, torrentWatch{progress: 0.2, bytes: 200, cut: cutPatience - 20*time.Millisecond}, torrentPace{})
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

// twoClients: two qBittorrent that write in the same folder; the first one can lose its VPN, or stop answering.
type pretendQbit struct {
	has  map[string]float64 // hash -> progress
	off  bool               // no VPN
	dead bool               // no answer at all
	log  []string
}

func (q *pretendQbit) serve(t *testing.T, disk map[string]float64) string {
	return fakeQbitRaw(t, func(w http.ResponseWriter, r *http.Request) {
		if q.dead {
			w.WriteHeader(502)
			return
		}
		switch strings.TrimPrefix(r.URL.Path, "/api/v2/") {
		case "app/version":
			fmt.Fprint(w, "v5.3.1")
		case "app/defaultSavePath":
			fmt.Fprint(w, "/downloads/complet/torrents")
		case "transfer/info":
			fmt.Fprintf(w, `{"connection_status":%q}`, map[bool]string{true: "disconnected", false: "connected"}[q.off])
		case "torrents/info":
			var l []string
			for h, p := range q.has {
				l = append(l, fmt.Sprintf(`{"hash":%q,"name":"Film","state":"stalledDL","progress":%v,"downloaded":%d,"save_path":"/downloads/complet/torrents/audiograft"}`, h, p, int(p*1000)))
			}
			fmt.Fprint(w, "["+strings.Join(l, ",")+"]")
		case "torrents/files":
			fmt.Fprintf(w, `[{"index":0,"name":"Film.mkv","size":1000,"progress":%v}]`, q.has["h"])
		case "torrents/export":
			fmt.Fprint(w, "d4:infoe")
		case "torrents/add":
			q.log = append(q.log, "add "+r.FormValue("savepath"))
			q.has["h"] = disk["h"]
			fmt.Fprint(w, "Ok.")
		case "torrents/delete":
			q.log = append(q.log, "delete files="+r.FormValue("deleteFiles"))
			delete(q.has, "h")
			if r.FormValue("deleteFiles") == "true" {
				delete(disk, "h")
			}
		}
	})
}

func fakeQbitRaw(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s.URL
}

func TestATorrentIsHandedOverWithWhatItHas(t *testing.T) {
	c, _ := newTestCtx(t)
	c.Sleep = func(time.Duration) {}
	disk := map[string]float64{"h": 0.6}
	a, b := &pretendQbit{has: map[string]float64{"h": 0.6}, off: true}, &pretendQbit{has: map[string]float64{}}
	setClients(t, c, a.serve(t, disk), b.serve(t, disk))
	c.DB.DlAdd("qbit", "h", "radarr-1", "Film", 10, "guid1")
	if !c.handOver(Handle{Client: "qbit", ID: "h"}) {
		t.Fatal("not handed over", a.log, b.log)
	}
	if b.has["h"] != 0.6 || len(a.has) != 0 || fmt.Sprint(a.log) != "[delete files=false]" || fmt.Sprint(b.log) != "[add /downloads/complet/torrents/audiograft]" {
		t.Fatal(a, b)
	}
	if h := c.Reattach(Item{Key: "radarr-1"}, "guid1"); h == nil || h.Client != "qbit2" {
		t.Fatal("it must be picked up in the other one:", h)
	}
}

// Its client is stopped: it is taken again by the other one, and the files stay when the first one comes back.
func TestATorrentLeavesAClientThatDoesNotAnswer(t *testing.T) {
	c, _ := newTestCtx(t)
	c.Sleep = func(time.Duration) {}
	disk := map[string]float64{"h": 0.6}
	a, b := &pretendQbit{has: map[string]float64{"h": 0.6}, dead: true}, &pretendQbit{has: map[string]float64{}}
	setClients(t, c, a.serve(t, disk), b.serve(t, disk))
	c.DB.DlAdd("qbit", "h", "radarr-1", "Film", 10, "guid1")
	old := Handle{Client: "qbit", ID: "h"}
	if c.handOver(old) {
		t.Fatal("it cannot be asked for its torrent file")
	}
	c.letGo(old, "test")
	if h := c.Reattach(Item{Key: "radarr-1"}, "guid1"); h != nil {
		t.Fatal("the film would wait for it again:", h)
	}
	b.has["h"] = 0.6
	c.DB.DlAdd("qbit2", "h", "radarr-1", "Film", 10, "guid1")
	a.dead = false
	if left := c.DeleteDownloads([]Handle{old}, "cleanup"); len(left) != 0 || fmt.Sprint(a.log) != "[delete files=false]" || disk["h"] != 0.6 {
		t.Fatal(left, a.log, disk)
	}
	if h := c.Reattach(Item{Key: "radarr-1"}, "guid1"); h == nil || h.Client != "qbit2" {
		t.Fatal(h)
	}
}

func TestTheSteadierClientGoesFirst(t *testing.T) {
	c, _ := newTestCtx(t)
	a, b := &pretendQbit{has: map[string]float64{}}, &pretendQbit{has: map[string]float64{}}
	setClients(t, c, a.serve(t, nil), b.serve(t, nil))
	c.watchClients()
	if got, _ := c.pickTorrentClient(); got != torrentMain {
		t.Fatal(got)
	}
	c.DB.KVSet(clientHealth+torrentMain, health{0.4, Now()}) // connected now, but it comes and goes
	if got, _ := c.pickTorrentClient(); got != torrentBackup {
		t.Fatal(got)
	}
	b.off = true
	if got, _ := c.pickTorrentClient(); got != torrentMain {
		t.Fatal("better than one without Internet:", got)
	}
}
