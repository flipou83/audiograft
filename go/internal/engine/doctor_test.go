package engine

import (
	"strings"
	"testing"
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
	if rep.Results["failed"] != 4 || rep.FailRate < 0.79 || rep.FailRate > 0.81 {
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
