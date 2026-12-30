//go:build cgo

package engine

import (
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
)

func TestTorrentsAreARescue(t *testing.T) {
	rel := func(guid, proto, title string) map[string]any {
		return map[string]any{"guid": guid, "title": title, "protocol": proto, "indexer": "Idx", "seeders": float64(40),
			"size": float64(20 << 30), "downloadUrl": "http://x/" + guid, "customFormatScore": float64(200), "rejections": []any{}}
	}
	const good, poor = "Film.2000.1080p.BluRay.TrueHD.Atmos.7.1.x264-GRP", "Film.2000.CAM.x264-BAD"
	const key = "radarr:1"
	run := func(rels ...map[string]any) (*Ctx, *fakeRadarr) {
		c, f, _ := setup(t, rels)
		qb, _ := fakeTorrents(t)
		_ = c.Cfg.Update(config.Map{"search": config.Map{"protocol_priority": "usenet"}, "qbittorrent": config.Map{"url": qb}})
		c.RunGuarded(key, c.PrepareItem)
		return c, f
	}
	c, f := run(rel("t", "torrent", good), rel("u", "usenet", good))
	if it := c.DB.GetItem(key); it.Status != "ready" || c.onRescue(key) || f.calls["release"] != 1 {
		t.Fatal("Usenet has it: no torrent", it.Status, it.Note, f.calls)
	}
	if p := c.protocols(*c.DB.GetItem(key)); len(p) != 1 || p[0] != "usenet" {
		t.Fatal(p)
	}
	c, f = run(rel("t", "torrent", good), rel("u", "usenet", poor))
	it := c.DB.GetItem(key)
	if it.Status != "ready" || !c.onRescue(key) || f.calls["release"] != 2 {
		t.Fatal("Usenet has nothing better: the torrent is prepared", it.Status, it.Note, f.calls)
	}
	if p := c.protocols(*it); len(p) != 1 || p[0] != "torrent" {
		t.Fatal(p)
	}
	// its place in the line: none left -> it stays prepared, the others go on
	other := Item{Key: "radarr:2"}
	c.disk.st = DiskState{Path: "/x", FreeGB: 350, TotalGB: 1800, KeepGB: 200}
	_ = c.Cfg.Update(config.Map{"download": config.Map{"torrent_slots": 1}})
	if l := c.withoutFullLine([]Item{*it, other}); len(l) != 2 {
		t.Fatal("a place is free", l)
	}
	free := c.takeTorrentSlot("k", 1, false, func() { t.Fatal("free") })
	if l := c.withoutFullLine([]Item{*it, other}); len(l) != 1 || l[0].Key != "radarr:2" {
		t.Fatal(l)
	}
	c.DB.DlAdd("qbit", "h", key, "x", 1, "t")
	if l := c.withoutFullLine([]Item{*it}); len(l) != 1 {
		t.Fatal("one under way goes on")
	}
	free()
	// qBittorrent away: it waits, and new files are not sent there
	c.serviceAway(&Away{"qBittorrent", "x"})
	if l := c.withoutTorrentWaits([]Item{*it, other}); len(l) != 1 {
		t.Fatal(l)
	}
	c, _ = run(rel("t", "torrent", poor))
	if it := c.DB.GetItem(key); it.Status != "up_to_date" || c.onRescue(key) {
		t.Fatal("nothing anywhere", it.Status, it.Note)
	}
	// the torrents have just been allowed: what Usenet could not improve is looked at again, once
	c.rescueStarts(c.Config())
	if c.DB.GetItem(key).Checked != 0 {
		t.Fatal("looked at again")
	}
	c.DB.UpdateItem(key, F{"checked": Now()})
	c.rescueStarts(c.Config())
	if c.DB.GetItem(key).Checked == 0 {
		t.Fatal("only once")
	}
}

func TestTorrentPatienceFollowsTheDrive(t *testing.T) {
	c, _ := newTestCtx(t)
	qb, _ := fakeTorrents(t)
	c.disk.st = DiskState{Path: "/x", FreeGB: 1700, TotalGB: 1800, KeepGB: 200}
	if r, slow := c.torrentRules(0.5); r != torrentRulesFrom(c.Config()) || slow != 0 || c.torrentPlaces() != 0 {
		t.Fatal("the settings, as before, for the other choices")
	}
	_ = c.Cfg.Update(config.Map{"search": config.Map{"protocol_priority": "usenet"}, "qbittorrent": config.Map{"url": qb},
		"sabnzbd": config.Map{"enabled": true, "url": "http://127.0.0.1:1", "api_key": "k"}})
	roomy, slowA := c.torrentRules(0.5)
	if c.torrentPlaces() != 0 {
		t.Fatal("no number of its own", c.torrentPlaces())
	}
	c.disk.st.FreeGB = 260
	tight, slowB := c.torrentRules(0.5)
	if !(tight.stall < roomy.stall && tight.max < roomy.max && slowB < slowA && tight.stall >= 30*time.Minute && tight.max >= 24*time.Hour) {
		t.Fatal(roomy, tight, slowA, slowB)
	}
	c.disk.st.FreeGB = 1700
	c.teach(func(l *Learned) {
		for range 60 {
			l.silence("start", 7, true) // here, torrents often come back after seven hours
		}
	})
	if r, _ := c.torrentRules(0.5); r.stall <= roomy.stall {
		t.Fatal("learned:", r.stall, roomy.stall)
	}
	var p torrentPace
	t0 := time.Now()
	if p.see(t0, 0.1, false) != 0 || p.see(t0.Add(time.Hour), 0.11, false) != 0 {
		t.Fatal("too early to say")
	}
	if left := p.see(t0.Add(2*time.Hour), 0.12, false); left < 87 || left > 89 {
		t.Fatal(left)
	}
}
