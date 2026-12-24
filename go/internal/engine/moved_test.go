package engine

import "testing"

// A file replaced by Radarr during the work is not a failure: it is looked at again at once, not in 90 days.
func TestAFileChangedMeanwhileIsLookedAtAgain(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "Film", "status": "running"})
	c.RunGuarded("radarr:1", func(string) error { return skipf("the file changed since the plan was made - search again") })
	it := c.DB.GetItem("radarr:1")
	if it.Status != "wanted" || it.Checked != 0 {
		t.Fatalf("status %s, checked %v", it.Status, it.Checked)
	}
	if n := c.DB.CountSince("failed", 0); n != 0 {
		t.Fatalf("%d failures counted", n)
	}
}
