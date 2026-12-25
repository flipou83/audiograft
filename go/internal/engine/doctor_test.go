package engine

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/flipou83/audiograft/internal/config"
)

func TestDoctorGroupsFailuresByCause(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "Film", "path": "/x.mkv", "status": "failed"})
	for i := 0; i < 3; i++ {
		c.DB.AddChange("radarr:1", "failed", Change{Note: "verification failed (kept track 0 changed; added track 'English TrueHD Atmos 7.1' became ddp (Atmos/DTS:X lost?)) - your original file was NOT touched"})
	}
	c.DB.AddChange("radarr:1", "failed", Change{Note: "15 downloads failed in a row: check SABnzbd"})
	c.DB.AddChange("radarr:1", "applied", Change{})
	rep := c.Diagnose()
	if len(rep.Findings) < 2 || rep.Findings[0].ID != "verify_kept" || rep.Findings[0].Count != 3 || rep.Findings[0].LastHour != 3 {
		t.Fatalf("%+v", rep.Findings)
	}
	if rep.Results["failed"] != 4 || rep.FailRate != 0 || rep.FailRate24 < 0.79 /* the only file succeeded in the end */ {
		t.Fatalf("%v %v", rep.Results, rep.FailRate)
	}
	txt := rep.Text("test")
	if !strings.Contains(txt, "probable cause") || !strings.Contains(txt, "DOCTOR REPORT") {
		t.Fatal(txt)
	}
	c.doctorTick()
	c.doctorTick() // nothing new: no second line
	if len(c.DoctorJournal()) != 1 {
		t.Fatalf("%v", c.DoctorJournal())
	}
}

func TestDoctorLinksAFailureToTheCleanupThatCausedIt(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("radarr:9", F{"app": "radarr", "title": "Dragon", "path": "/x.mkv", "status": "failed"})
	c.DB.AddHistory("radarr:9", "download_removed", "Dragon.1080p | leftover | by janitor")
	c.DB.AddChange("radarr:9", "failed", Change{Note: "Audiograft cannot see the finished folder '/downloads/x'"})
	rep := c.Diagnose()
	found := false
	for _, f := range rep.Findings {
		found = found || (f.ID == "janitor_cause" && f.Count == 1)
	}
	if !found {
		t.Fatalf("%+v", rep.Findings)
	}
}

func TestArchitectFindsSettingMistakesAndAppliesAFix(t *testing.T) {
	c, _ := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"after": config.Map{"protect": "never"}, "search": config.Map{"protocol_priority": "usenet_only"},
		"preferences": config.Map{"video": config.Map{"remux_cap": config.Map{"enabled": true, "percent": 70}},
			"audio": config.Map{"languages": []any{"eng", "deu"}, "remove_languages": []any{"deu"}}}})
	rep := c.Architect()
	ids := map[string]bool{}
	for _, f := range rep.Findings {
		ids[f.ID] = true
	}
	for _, want := range []string{"no_usenet_client", "cap_high", "lang_conflict", "protect_never"} {
		if !ids[want] {
			t.Fatalf("missing %s in %v", want, ids)
		}
	}
	if _, err := c.ApplyAudit("cap_high"); err != nil {
		t.Fatal(err)
	}
	if config.Float(c.Config(), "preferences.video.remux_cap.percent") != 50 {
		t.Fatal("the cap must be 50 now")
	}
	if _, err := c.ApplyAudit("lang_conflict"); err == nil {
		t.Fatal("a finding without a fix cannot be applied")
	}
}

func TestCountSinceCountsByOutcomeAndTime(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "Film", "path": "/x.mkv", "status": "failed"})
	c.DB.AddChange("radarr:1", "failed", Change{Note: "x"})
	c.DB.AddChange("radarr:1", "failed", Change{Note: "y"})
	c.DB.AddChange("radarr:1", "applied", Change{})
	if n := c.DB.CountSince("failed", Now()-3600); n != 2 {
		t.Fatal(n)
	}
	if n := c.DB.CountSince("applied", Now()-3600); n != 1 {
		t.Fatal(n)
	}
	if n := c.DB.CountSince("failed", Now()+3600); n != 0 {
		t.Fatal(n)
	}
	if n := c.DB.CountSince("nothing", 0); n != 0 {
		t.Fatal(n)
	}
}

func TestTheCauseOfAFailureIsNeverCutInsideALetter(t *testing.T) {
	for i := 0; i < 5; i++ {
		if k := genericKey(strings.Repeat("a", 66+i) + " 'Some.Film' is refused"); !utf8.ValidString(k) {
			t.Errorf("%q", k)
		}
	}
}
