//go:build cgo

package engine

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/flipou83/audiograft/internal/scoring"
)

// The points of the finished files, for the journal. The tag of Audiograft gives them so many points that Radarr stops
// looking for better ones. Before it can be replaced by honest points (so much per sound format, per codec), one must
// know what these files are worth without it, and what the best version found online is worth. This only reads.

type pointsRow struct {
	title         string
	now           *int // what Radarr/Sonarr says, tag included
	plain         int  // the same name without the tag
	known         bool // plain could be worked out here
	best          int
	seen          bool // a version was seen online
	formats, name string
	bestTitle     string
}

// PointsText is the part of the journal about them.
func (c *Ctx) PointsText() string {
	cfg := c.Config()
	rx := markRx(cfg)
	data := c.Scoring.Load()
	var b strings.Builder
	used := map[string]map[int]int{"radarr": {}, "sonarr": {}}
	rows := map[string][]pointsRow{}
	var lost []string
	for _, it := range c.DB.ListItems() {
		if used[it.App] == nil {
			continue
		}
		used[it.App][it.ProfileID]++
		base := strings.TrimSuffix(filepath.Base(it.Path), filepath.Ext(it.Path))
		if MarkTag(cfg) != "off" && c.lostTag(it) {
			lost = append(lost, short(base, 120))
		}
		if MarkTag(cfg) == "off" || !rx.MatchString(base) {
			continue
		}
		r := pointsRow{title: it.Title, now: it.ArrScore, name: base}
		size := it.Size
		if s, ok := scoring.LocalScore(data.Snap(it.App), it.App, it.ProfileID, scoring.Release{Title: withoutMark(cfg, base), Size: &size}); ok {
			r.plain, r.known, r.formats = s.Score, true, strings.Join(s.Formats, ", ")
		}
		for _, o := range c.DB.ListReleases(it.Key) {
			if !r.seen || o.CFScore > r.best {
				r.best, r.bestTitle, r.seen = o.CFScore, o.Title, true
			}
		}
		rows[it.App] = append(rows[it.App], r)
	}
	if held := c.DB.KVPrefix(anchorKey); len(held) > 0 {
		taken := 0
		for k := range held {
			var a anchor
			if c.DB.KVGet(k, &a) && a.Score > 0 {
				taken++
			}
		}
		fmt.Fprintf(&b, "POINTS: %d files keep them whatever their name (scene name), %d refused\n", taken, len(held)-taken)
	}
	if len(lost) > 0 {
		fmt.Fprintf(&b, "POINTS: %d files built here have lost the tag in their name (renamed by Radarr/Sonarr?), for example: %s\n", len(lost), strings.Join(lost[:min(3, len(lost))], " | "))
	}
	for _, app := range []string{"radarr", "sonarr"} {
		sn := data.Snap(app)
		if sn == nil {
			continue
		}
		for _, p := range sn.Profiles {
			if used[app][p.ID] == 0 {
				continue
			}
			scores := scoring.FormatScores(sn, p.ID)
			var l []string
			for n := range scores {
				l = append(l, n)
			}
			sort.Slice(l, func(i, j int) bool {
				if scores[l[i]] != scores[l[j]] {
					return scores[l[i]] > scores[l[j]]
				}
				return l[i] < l[j]
			})
			for i, n := range l {
				l[i] = fmt.Sprintf("%s %+d", n, scores[n])
			}
			fmt.Fprintf(&b, "POINTS %s, profile '%s' (%d files, minimum %d, stops looking at %d): %s\n", app, p.Name, used[app][p.ID], p.Min, p.Cutoff, strings.Join(l, " · "))
		}
		all := rows[app]
		below, unknown := 0, 0
		var known []pointsRow
		for _, r := range all {
			switch {
			case !r.known || !r.seen:
				unknown++
				continue
			case r.plain < r.best:
				below++
			}
			known = append(known, r)
		}
		sort.SliceStable(known, func(i, j int) bool { return known[i].best-known[i].plain > known[j].best-known[j].plain })
		fmt.Fprintf(&b, "POINTS %s: %d finished files; without the tag, %d would be worth less than the best version seen online, %d more or as much, %d not known\n", app, len(all), below, len(known)-below, unknown)
		for i, r := range known {
			if i == 40 {
				fmt.Fprintf(&b, "  (and %d others)\n", len(known)-i)
				break
			}
			now := "?"
			if r.now != nil {
				now = fmt.Sprint(*r.now)
			}
			fmt.Fprintf(&b, "  %s: now %s, without the tag %d [%s], best online %d ('%s') · %s\n", short(r.title, 40), now, r.plain, r.formats, r.best, short(r.bestTitle, 80), short(r.name, 130))
		}
	}
	return b.String()
}
