//go:build cgo

package engine

import (
	"testing"
)

// dueNow says whether the preparation line would take this file by itself.
func dueNow(c *Ctx, key string) bool {
	for _, i := range c.DB.DueItems(Now() - recheckDays(c.Config())*86400) {
		if i.Key == key {
			return true
		}
	}
	return false
}

// A file that failed is being tried again when the program restarts (an automatic update): the new try is not lost. It
// used to come back as "wanted" with the date of its failure, that is, not looked at again before three months.
func TestARetryInterruptedByARestartIsNotLost(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film", "path": "/x.mkv", "status": "no_source", "note": "not enough free disk space next to the file", "checked": Now() - 1000})
	w := NewWorker(c, Hooks{})
	w.Submit("prepare", "radarr-1") // what autoRetry does
	c.DB.ResetStale()               // the restart
	if it := c.DB.GetItem("radarr-1"); it.Status != "wanted" || !dueNow(c, "radarr-1") {
		t.Fatalf("status %s, checked %.0f s ago: nothing will look at it", it.Status, Now()-it.Checked)
	}
}

// The same when a service goes away during the new try.
func TestARetryInterruptedByAnOutageIsNotLost(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film", "path": "/x.mkv", "status": "running", "checked": Now() - 1000})
	c.RunGuarded("radarr-1", func(string) error { return &Away{"Radarr", "restarting"} })
	if it := c.DB.GetItem("radarr-1"); it.Status != "wanted" || !dueNow(c, "radarr-1") {
		t.Fatalf("status %s, checked %.0f s ago: nothing will look at it", it.Status, Now()-it.Checked)
	}
}
