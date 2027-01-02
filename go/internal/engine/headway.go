package engine

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/flipou83/audiograft/internal/config"
)

// How far the library has come. The line alone does not say it: new films enter it every day, and some that were treated
// come back. Here each file is in one place only.

// Headway is where the films, or the episodes, stand.
type Headway struct {
	Total int `json:"total"`
	Rest  int `json:"rest"`  // treated, and left alone until they are looked at again
	Now   int `json:"now"`   // being worked on, or prepared
	Again int `json:"again"` // treated once, and back in line
	Never int `json:"never"`

	Shows     int `json:"shows,omitempty"`      // series in all
	ShowsDone int `json:"shows_done,omitempty"` // those without any episode that was never treated

	PerDay float64 `json:"per_day"`         // files treated per day, over the last week
	Days   float64 `json:"days,omitempty"`  // what is left at that pace (0 = not known)
	After  bool    `json:"after,omitempty"` // the series wait for the films, or the other way round
}

// roundKey: when the library began to be treated as it is now. Results older than that were given by a former round, whose
// files were all put back in line: they count only when a file was really made.
const roundKey = "headway_since"

func (c *Ctx) roundSince(items []Item) float64 {
	var since float64
	if c.DB.KVGet(roundKey, &since) && since > 0 {
		return since
	}
	var at []float64
	for _, it := range items {
		if it.Checked > 0 {
			at = append(at, it.Checked)
		}
	}
	if len(at) == 0 {
		return Now()
	}
	slices.Sort(at)
	since = at[len(at)/50] // the oldest answers that still stand (a few may be much older: left aside by their owner)
	if len(at) >= 50 {
		c.DB.KVSet(roundKey, since)
	}
	return since
}

// Headways tells it for radarr and sonarr.
func (c *Ctx) Headways() map[string]*Headway {
	cfg, now := c.Config(), Now()
	items := c.DB.ListItems()
	since := c.roundSince(items)
	first := c.DB.FirstResults(since)
	due := now - recheckDays(cfg)*86400
	out := map[string]*Headway{}
	week := map[string]int{}
	type show struct {
		app string
		id  int64
	}
	missing := map[string]bool{}
	for k, v := range c.DB.KVPrefix("replace:") {
		var a asked
		if json.Unmarshal([]byte(v), &a) == nil && a.Why == whyMissing {
			missing[strings.TrimPrefix(k, "replace:")] = true
		}
	}
	shows := map[show]bool{} // true = an episode was never treated
	for _, it := range items {
		if missing[it.Key] { // there is no file yet
			continue
		}
		h := out[it.App]
		if h == nil {
			h = &Headway{}
			out[it.App] = h
		}
		h.Total++
		at, treated := first[it.Key]
		if !treated && it.Checked > 0 {
			at, treated = it.Checked, true
		}
		if last := max(at, it.Checked); treated && now-last < 7*86400 { // (the last time: those that come back count as work as well)
			week[it.App]++
		}
		never := false
		switch it.Status {
		case "queued", "running", "ready", "awaiting_approval":
			h.Now++
			never = !treated
		case "skipped", "failed":
			h.Rest++
		default:
			switch {
			case it.Checked >= due && it.Checked > 0:
				h.Rest++
			case treated:
				h.Again++
			default:
				h.Never++
				never = true
			}
		}
		if it.App == "sonarr" && it.SeriesID != 0 {
			s := show{it.App, int64(it.SeriesID)}
			shows[s] = shows[s] || never
		}
	}
	for s, left := range shows {
		out[s.app].Shows++
		if !left {
			out[s.app].ShowsDone++
		}
	}
	span := max(1, min(7, (now-since)/86400))
	before := map[string]string{"movies": "radarr", "series": "sonarr"}[config.Str(cfg, "search_priority")]
	for app, h := range out {
		h.PerDay = roundTo(float64(week[app])/span, 1)
		if b := out[before]; before != "" && before != app && b != nil && b.Never+b.Again > 0 && h.Never+h.Again > 0 {
			h.After = true
		} else if h.PerDay > 0 {
			h.Days = roundTo(float64(h.Never+h.Again)/h.PerDay, 1)
		}
	}
	return out
}

// HeadwayDays is how long a treated file is left alone.
func (c *Ctx) HeadwayDays() float64 { return recheckDays(c.Config()) }

// headwayLines is the same for the journal.
func (c *Ctx) headwayLines() string {
	var b strings.Builder
	hs := c.Headways()
	var since float64
	c.DB.KVGet(roundKey, &since)
	fmt.Fprintf(&b, "HEADWAY (counted since %s):\n", time.Unix(int64(since), 0).Format("2006-01-02 15:04"))
	for _, app := range []string{"radarr", "sonarr"} {
		if h := hs[app]; h != nil {
			fmt.Fprintf(&b, "  %s: %d files, %d treated and at rest, %d under way, %d treated and back in line, %d never treated; %.1f a day", app, h.Total, h.Rest, h.Now, h.Again, h.Never, h.PerDay)
			if h.Shows > 0 {
				fmt.Fprintf(&b, "; %d series of %d complete", h.ShowsDone, h.Shows)
			}
			b.WriteString("\n")
		}
	}
	return b.String()
}
