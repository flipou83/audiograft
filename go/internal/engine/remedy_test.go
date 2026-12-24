//go:build cgo

package engine

import (
	"fmt"
	"strings"
	"testing"
)

const broken = "mkvmerge cannot read the file"

func failOnce(c *Ctx, key, release, note string) {
	c.DB.UpdateItem(key, F{"status": "failed", "note": note})
	if release != "" {
		c.DB.AddSource(key, key, release, "Geek", "usenet", 5, nil, "failed", note)
	}
	c.recordChange(key, "failed", note)
}

func TestRemediesGrow(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("k", F{"app": "radarr", "title": "k"})
	for _, g := range []string{"a", "b", "z"} {
		c.DB.SaveRelease("k", Rel{GUID: g, Title: "Film-" + g, Protocol: "usenet", Size: 5 << 30})
	}
	for i, w := range []string{remedyAgain, remedyOther, remedyOther, remedyOther, remedyFresh, remedyStop} {
		failOnce(c, "k", "Film-a", broken)
		if got, class := c.remedyFor(*c.DB.GetItem("k")); got != w || class != "mkv_unreadable" {
			t.Fatalf("failure %d: %s (%s), want %s", i+1, got, class, w)
		}
	}
	if n := c.setAside(*c.DB.GetItem("k"), broken); n != 1 || !c.DB.TriedGuids("k")["a"] || c.DB.TriedGuids("k")["b"] {
		t.Fatal("only the version used must be set aside", n, c.DB.TriedGuids("k"))
	}
	// a success forgets the past
	c.DB.AddChange("k", "applied", Change{})
	failOnce(c, "k", "Film-b", broken)
	if got, _ := c.remedyFor(*c.DB.GetItem("k")); got != remedyAgain {
		t.Fatal(got)
	}
	// a full drive is never the fault of a version
	c.DB.UpsertItem("d", F{"app": "radarr", "title": "d"})
	for i := 0; i < 8; i++ {
		failOnce(c, "d", "Film-a", "not enough free disk space")
	}
	if got, _ := c.remedyFor(*c.DB.GetItem("d")); got != remedyAgain {
		t.Fatal(got)
	}
}

func TestRemediesLearn(t *testing.T) {
	c, _ := newTestCtx(t)
	for i := 0; i < 9; i++ {
		k := fmt.Sprint("k", i)
		c.DB.UpsertItem(k, F{"app": "radarr", "title": k})
		c.noteRemedy(k, "mkv_unreadable", remedyAgain)
		failOnce(c, k, "", broken)
	}
	if s := c.remedyScores()["mkv_unreadable"][remedyAgain]; s.N != 9 || s.OK != 0 {
		t.Fatalf("%+v", s)
	}
	c.DB.UpsertItem("new", F{"app": "radarr", "title": "new"})
	failOnce(c, "new", "", broken)
	if got, _ := c.remedyFor(*c.DB.GetItem("new")); got != remedyOther {
		t.Fatal("the same again never helped: go straight to another version, got", got)
	}
	// ten different films within the hour: that is a wave, until one succeeds
	if w := c.Waves(); len(w) != 1 || w[0].Files != 10 {
		t.Fatalf("%+v", w)
	}
	if x := c.Diagnose().Text("x"); !strings.Contains(x, "the same again 0/9") || !strings.Contains(x, "MANY FILES") {
		t.Fatal(x)
	}
	c.DB.UpdateItem("new", F{"status": "done"})
	c.DB.AddChange("new", "applied", Change{})
	if w := c.Waves(); len(w) != 0 {
		t.Fatalf("%+v", w)
	}
	for _, f := range c.Diagnose().Findings {
		if f.ID == "mkv_unreadable" && (f.Files != 10 || f.Healed != 1) {
			t.Fatalf("%+v", f)
		}
	}
}
