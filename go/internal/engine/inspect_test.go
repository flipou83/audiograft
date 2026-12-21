package engine

import "testing"

func TestStepNameIgnoresProgress(t *testing.T) {
	if stepName("Downloading (35%)") != "Downloading" || stepName("Verifying") != "Verifying" || stepName("") != "" {
		t.Fatal("step names")
	}
}

func TestInspectExplainsAndActs(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("radarr:2", F{"app": "radarr", "title": "Frozen 2", "path": "/f.mkv", "status": "failed", "note": "x"})
	c.DB.AddChange("radarr:2", "failed", Change{Note: "verification failed (kept track 0 changed)",
		Sources: []any{map[string]any{"guid": "g1", "release": "Frozen.II.2019.AV1"}}})
	c.DB.SetStage("radarr:2", "prepare", 12)
	c.DB.AddStage("radarr:2", "s:Verifying", 20)
	c.DB.AddStage("radarr:2", "s:Verifying", 5)
	in := c.Inspect("radarr:2")
	if in.Failure == nil || in.Failure.Cause == "" || len(in.Failure.Releases) != 1 || len(in.Phases) != 1 || len(in.Steps) != 1 || in.Steps[0].Secs != 25 {
		t.Fatalf("%+v %+v", in, in.Failure)
	}
	if _, err := c.Act("radarr:2", "avoid"); err != nil {
		t.Fatal(err)
	}
	if !c.DB.TriedGuids("radarr:2")["g1"] || c.DB.GetItem("radarr:2").Status != "wanted" {
		t.Fatal("the failing version must be banned and the file searched again")
	}
	if _, err := c.Act("radarr:2", "flag"); err != nil || len(c.FlaggedList()) != 1 || !c.Inspect("radarr:2").Flagged {
		t.Fatal("flag")
	}
	if _, err := c.Act("radarr:2", "unflag"); err != nil || len(c.FlaggedList()) != 0 {
		t.Fatal("unflag")
	}
	if _, err := c.Act("radarr:2", "nonsense"); err == nil {
		t.Fatal("unknown action must fail")
	}
}
