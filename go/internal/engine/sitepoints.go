//go:build cgo

package engine

import (
	"strconv"

	"github.com/flipou83/audiograft/internal/config"
)

// The points of the streaming sites in the profiles of the person, as decided on 30 December 2026: Bravia Core sends up
// to 80 Mbps and Apple TV+ comes next, yet both were rated under Disney+. Only a number that is still the one of that day
// is changed: whatever is chosen by hand afterwards stays.
type sitePoint struct {
	app, profile, format string
	was, now             int
}

var sitePoints = []sitePoint{
	{"radarr", "Movies 2160p", "BCORE", 25, 100},
	{"radarr", "Movies 2160p HQ", "BCORE", -500, 100},
	{"radarr", "Movies 2160p", "ATVP", 25, 60},
	{"radarr", "Movies 2160p HQ", "ATVP", 25, 60},
	{"sonarr", "TV 2160p", "ATVP", 75, 100},
}

// sitesKey: done once in this application (forgotten when Profilarr writes its own numbers again).
const sitesKey = "site_points|"

func (c *Ctx) putSitePoints(app string) {
	if c.DB.KVGet(sitesKey+app, new(float64)) || !config.Bool(c.Config(), app+".enabled") {
		return
	}
	markMu.Lock()
	defer markMu.Unlock()
	a := c.Arr(app)
	var profs []map[string]any
	if a.Req("GET", "qualityprofile", nil, nil, 0, &profs) != nil {
		return // not answering: the next round
	}
	for _, p := range profs {
		items, _ := p["formatItems"].([]any)
		var done []sitePoint
		for _, x := range items {
			m, _ := x.(map[string]any)
			for _, s := range sitePoints {
				if m != nil && s.app == app && s.profile == jstr(p, "name") && s.format == jstr(m, "name") && int(toF(m["score"])) == s.was {
					m["score"] = s.now
					done = append(done, s)
				}
			}
		}
		if len(done) == 0 {
			continue
		}
		if err := a.Req("PUT", "qualityprofile/"+strconv.Itoa(jint(p, "id")), nil, p, 0, nil); err != nil {
			c.Warn("", "%s, profile '%s': the points of the streaming sites could not be changed: %v", capital(app), jstr(p, "name"), err)
			return
		}
		for _, s := range done {
			c.Logf("", "%s, profile '%s': %s goes from %d to %d points", capital(app), s.profile, s.format, s.was, s.now)
		}
	}
	c.DB.KVSet(sitesKey+app, Now())
}
