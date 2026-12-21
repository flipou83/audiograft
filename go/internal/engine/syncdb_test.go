//go:build cgo

package engine

import "testing"

func TestSyncsAreKeptPerVersion(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.AddSync("radarr:1", "A", true, "ok", `{"ok":true}`)
	c.DB.AddSync("radarr:1", "B", false, "drifts", `{"ok":false}`)
	c.DB.AddSync("radarr:1", "A", true, "ok", `{"ok":true,"again":1}`) // the last measure of a version replaces the old one
	got := c.DB.Syncs("radarr:1")
	if len(got) != 2 || got[0]["title"] != "A" || got[1]["ok"] != false {
		t.Fatalf("%v", got)
	}
	for i := 0; i < 20; i++ {
		c.DB.AddSync("radarr:1", string(rune('a'+i)), true, "", "{}")
	}
	if n := len(c.DB.Syncs("radarr:1")); n != 12 {
		t.Fatalf("at most 12 are kept, got %d", n)
	}
	if len(c.DB.Syncs("none")) != 0 {
		t.Fatal("unknown item")
	}
}
