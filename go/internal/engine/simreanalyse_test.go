//go:build cgo

package engine

import "testing"

// "Analyse everything again": every finished or failed file goes back, nothing that is being worked on is touched.
func TestSimulationReanalyseAll(t *testing.T) {
	c, _ := newTestCtx(t)
	statuses := []string{"failed", "no_source", "skipped", "up_to_date", "done", "satisfied", "wanted", "queued", "running", "ready", "awaiting_approval"}
	for i, s := range statuses {
		k := "radarr:" + string(rune('a'+i))
		c.DB.UpsertItem(k, F{"app": "radarr", "title": k, "status": s, "checked": 123.0, "fail_count": 3})
	}
	n := c.ReanalyseAll()
	if n != 7 {
		t.Fatalf("%d files put back, wanted 7", n)
	}
	for i, s := range statuses {
		it := c.DB.GetItem("radarr:" + string(rune('a'+i)))
		if it == nil {
			t.Fatalf("%s lost", s)
		}
		busy := s == "queued" || s == "running" || s == "ready" || s == "awaiting_approval"
		if busy && (it.Status != s || it.Checked == 0) {
			t.Errorf("%s: a file being worked on was touched (%s, checked %v)", s, it.Status, it.Checked)
		}
		if !busy && it.Checked != 0 {
			t.Errorf("%s: still marked as checked", s)
		}
		switch s {
		case "failed", "no_source", "skipped", "up_to_date":
			if it.Status != "wanted" {
				t.Errorf("%s -> %s, wanted 'wanted'", s, it.Status)
			}
		case "done", "satisfied", "wanted":
			if it.Status != s {
				t.Errorf("%s changed to %s: only the check date should be reset", s, it.Status)
			}
		}
	}
	if c.ReanalyseAll() != 7 { // can be repeated
		t.Error("second run differs")
	}
}
