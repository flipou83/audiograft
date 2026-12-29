//go:build cgo

package engine

import (
	"strings"
	"testing"
)

func TestTheJournalNamesTheLighterPictures(t *testing.T) {
	c, _ := harmonyCtx(t)
	add := func(title, was, now string) {
		_ = c.DB.x("INSERT INTO changes(item_key,title,app,ts,outcome,video_before,video_after) VALUES(?,?,?,?,?,?,?)", "k-"+title, title, "radarr", Now(), "applied", was, now)
	}
	add("Black Panther", "hevc 2160p dv ~18.0 Mbps", "hevc 2160p dv_hdr10plus ~4.1 Mbps")
	add("New codec", "hevc 2160p dv ~18.0 Mbps", "av1 2160p dv ~9.0 Mbps")
	add("Heavier", "hevc 2160p dv ~8.0 Mbps", "hevc 2160p dv ~18.0 Mbps")
	add("Same", "hevc 2160p dv ~8.0 Mbps", "hevc 2160p dv ~8.0 Mbps")
	s := c.LighterText()
	if !strings.Contains(s, "lower): 1\n") || !strings.Contains(s, "Black Panther: hevc 2160p dv ~18.0 Mbps -> hevc 2160p dv_hdr10plus ~4.1 Mbps") {
		t.Fatal(s)
	}
}
