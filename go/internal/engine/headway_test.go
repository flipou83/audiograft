//go:build cgo

package engine

import (
	"fmt"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
)

// Each file is in one place only, and what a former round said does not count, unless a file was really made.
func TestHowFarTheLibraryHasCome(t *testing.T) {
	c, _ := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"search_priority": "movies", "recheck_days": 90})
	now, day := Now(), 86400.0
	n := 0
	add := func(app, status string, checked float64, show, count int) (keys []string) {
		for range count {
			n++
			k := fmt.Sprintf("%s-%d", app, n)
			c.DB.UpsertItem(k, F{"app": app, "title": k, "path": "/" + k, "status": status, "checked": checked, "series_id": show})
			keys = append(keys, k)
		}
		return
	}
	said := func(keys []string, outcome string, ts float64) {
		for _, k := range keys {
			_ = c.DB.x("INSERT INTO changes(item_key,title,app,ts,outcome) VALUES(?,?,?,?,?)", k, k, "x", ts, outcome)
		}
	}
	said(add("radarr", "done", now-4*day, 0, 50), "applied", now-4*day)
	said(add("radarr", "up_to_date", now-2*day, 0, 20), "nothing", now-2*day)
	add("radarr", "failed", now-2*day, 0, 1)
	said(add("radarr", "wanted", 0, 0, 7), "applied", now-3*day)  // put back in line
	said(add("radarr", "wanted", 0, 0, 5), "nothing", now-20*day) // what the former round said
	said(add("radarr", "wanted", 0, 0, 2), "applied", now-20*day) // but these files were made
	add("radarr", "running", 0, 0, 3)
	add("radarr", "wanted", 0, 0, 12)
	gone := add("radarr", "wanted", 0, 0, 1)
	c.DB.KVSet("replace:"+gone[0], asked{Why: whyMissing}) // no file yet: it is not counted
	add("sonarr", "done", now-day, 1, 2)
	add("sonarr", "done", now-day, 2, 1)
	add("sonarr", "wanted", 0, 2, 3)
	hs := c.Headways()
	f, s := *hs["radarr"], *hs["sonarr"]
	if f.Total != 100 || f.Rest != 71 || f.Again != 9 || f.Now != 3 || f.Never != 17 || f.After || f.Days <= 0 {
		t.Errorf("films: %+v", f)
	}
	if f.PerDay < 17 || f.PerDay > 21 { // 78 in the four days of this round
		t.Error("pace:", f.PerDay)
	}
	if s.Total != 6 || s.Rest != 3 || s.Never != 3 || s.Shows != 2 || s.ShowsDone != 1 || !s.After {
		t.Errorf("series: %+v", s)
	}
}
