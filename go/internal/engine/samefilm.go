//go:build cgo

package engine

import (
	"fmt"
	"math"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
)

// The last locks before a file of the library is replaced: is it the same film, whole, under a name that still says
// which episode it is? A doubt always means "keep the file that is there".

// lengthTolerance is how much shorter or longer (seconds) another version may be ("Duration difference allowed").
func (c *Ctx) lengthTolerance() float64 {
	if v := config.Float(c.Config(), "checks.duration_tolerance_s"); v > 0 {
		return v
	}
	return 15
}

// pictureEnd is where the picture of a file really stops, or "" + why when it stops well before the announced end.
func pictureEnd(mi *media.Info, path string) (float64, string) {
	end, err := media.VideoEnd(path, mi.Duration)
	if err != nil {
		return 0, "its picture cannot be read to the end"
	}
	if miss := mi.Duration - end; miss > math.Max(20, mi.Duration/100) {
		return end, fmt.Sprintf("the picture stops at %.0f s although %.0f s are announced: cut short", end, mi.Duration)
	}
	return end, ""
}

// sameEnd: your own file may have a picture that stops before its sound. That is no fault of the new file.
func sameEnd(basePath string, dur, end float64) bool {
	b, err := media.VideoEnd(basePath, dur)
	return err == nil && math.Abs(b-end) < 2
}

// failPlanBase sets aside the version that gave the picture of a plan.
func (c *Ctx) failPlanBase(key string, plan StoredPlan, why string) {
	c.DB.MarkRelease(key, plan.Base.ID, "failed")
	c.DB.AddAttempt(key, plan.Base.ID, plan.Base.ID, "failed", why)
	c.failCopies(key, plan.Base.ID, why)
}

// failCopies: a version refused for what it holds (another cut, a sound that cannot line up) is refused in all its copies.
// The same files offered by another indexer would be downloaded to give the same answer.
func (c *Ctx) failCopies(key, guid, why string) {
	rows, tried := c.DB.ListReleases(key), c.DB.TriedGuids(key)
	i := slices.IndexFunc(rows, func(r Release) bool { return r.Guid == guid })
	if i < 0 {
		return
	}
	n := 0
	for _, r := range rows {
		if !tried[r.Guid] && r.Guid != guid && sameFiles(r.Title, float64(r.Size)/GB, rows[i].Title, float64(rows[i].Size)/GB) {
			c.DB.MarkRelease(key, r.Guid, "failed")
			c.DB.AddAttempt(key, r.Guid, r.Title, "failed", why)
			n++
		}
	}
	if n > 0 {
		c.Logf(key, "%d copies of the same release are set aside with it", n)
	}
}

var reCut = regexp.MustCompile(`durations too different|sound drifts by|the sound jumps by`)

// refusedCut: versions of exactly this length were downloaded and refused for this file, because their film does not run
// like yours. The others made from the same disc would be refused in the same way ("Taare Zameen Par": eight times 268 ms, on
// 25 December 2026). One is enough when the length was the reason, two for the rest. "" = nothing known.
func (c *Ctx) refusedCut(key string, length float64) string {
	if length <= 0 {
		return ""
	}
	rows := map[string]Release{}
	for _, r := range c.DB.ListReleases(key) {
		rows[r.Guid] = r
	}
	seen := map[string]bool{}
	for _, a := range c.DB.q("SELECT guid,reason FROM attempts WHERE item_key=? AND result='failed'", key) {
		r, why := rows[a.Str(0)], a.Str(1)
		if r.Guid == "" || !reCut.MatchString(why) || math.Abs(viewOf(r).Length-length) > 0.5 {
			continue
		}
		seen[releaseKey(r.Title)] = true
		if len(seen) >= 2 || strings.Contains(why, "durations too different") {
			return why
		}
	}
	return ""
}

// wrongLength: neither a small gap nor a known speed explains the two lengths. It is another cut (or another film), and a
// version whose length was read is not downloaded to find that out. Less than half: the start alone may not say it well.
func wrongLength(yours, its float64) bool {
	if yours <= 0 || its < yours/2 || math.Abs(its-yours) <= 120 {
		return false
	}
	return !slices.ContainsFunc(CandidateRatios(yours, its), func(k Ratio) bool { return math.Abs(k.F()-1) <= 0.01 })
}

// sameFilm compares a version that would bring the picture with the library file it would replace: length, picture whole
// to the end and, when both hold a track in the same language, the sound all along the film. "" = the same film.
func (c *Ctx) sameFilm(cur *media.Info, curPath string, nw *media.Info, nwPath, orig string, episode bool) string {
	if cur.Duration <= 0 || nw.Duration <= 0 {
		return "the length of one of the two files is unknown"
	}
	if _, why := pictureEnd(nw, nwPath); why != "" {
		return why
	}
	if cur.Approx {
		return aboutTheLength(cur.Duration, nw.Duration)
	}
	tol := c.lengthTolerance()
	diff, speed := lengthGap(cur.Duration, nw.Duration)
	if diff < -tol { // shorter: something is missing (another cut, one episode of two)
		return fmt.Sprintf("durations too different (%.0fs vs %.0fs): another cut?", cur.Duration, nw.Duration)
	}
	a, b := pickRef(cur.Audio, nw.Audio, orig)
	if a == nil || b == nil || a.Lang != b.Lang { // no sound to compare: only the length can tell
		if diff > tol || !speed.isOne() {
			return fmt.Sprintf("durations too different (%.0fs vs %.0fs): another cut?", cur.Duration, nw.Duration)
		}
		if episode { // the other episodes last the same: the pictures tell
			if same, seen := sameLooks(curPath, nwPath, cur.Duration, nw.Duration); seen >= 5 && same*4 <= seen {
				return fmt.Sprintf("another episode: only %d of %d pictures are alike", same, seen)
			}
		}
		return ""
	}
	res := c.sameSound(soundOf{curPath, a.Ordinal, cur.Duration}, soundOf{nwPath, b.Ordinal, nw.Duration}, nil)
	if !res.OK {
		return "not the same film as your file (" + res.Reason + ")"
	}
	return ""
}

// lengthGap is how many seconds the new length is over (or under) the old one, once a known speed difference (24 against
// 25 images per second...) is taken into account.
func lengthGap(old, nw float64) (float64, Ratio) {
	best, speed := nw-old, Ratio{1, 1}
	for _, k := range CandidateRatios(old, nw) {
		if d := nw - old*k.F(); math.Abs(d) < math.Abs(best)-5 { // a clear gain only: equal speeds are the normal case
			best, speed = d, k
		}
	}
	return best, speed
}

var (
	reSeasonEp = regexp.MustCompile(`(?i)\bS(\d{1,4})[ ._-]?((?:[ ._-]?E\d{1,5})+(?:-\d{1,5}\b)*)`)
	reEpNum    = regexp.MustCompile(`\d+`)
)

// episodesIn reads the episodes written in a name, as Sonarr does: "S02E05-E06" and "S02E05 - S02E06" are "2:5,6,",
// "S02E05-E08" is "2:5,6,7,8,"; "" when it says none.
func episodesIn(name string) string {
	name = strings.ReplaceAll(name, "_", ".")
	season, last, out := -1, 0, ""
	for from := 0; ; {
		m := reSeasonEp.FindStringSubmatchIndex(name[from:])
		if m == nil || season >= 0 && strings.Trim(name[from:from+m[0]], " .-") != "" { // the second one follows at once
			return out
		}
		n, _ := strconv.Atoi(name[from+m[2] : from+m[3]])
		if season >= 0 && n != season {
			return out
		}
		if season < 0 {
			season, out = n, fmt.Sprint(n, ":")
		}
		for _, e := range reEpNum.FindAllString(name[from+m[4]:from+m[5]], -1) {
			x, _ := strconv.Atoi(e)
			if last > 0 && (x <= last || x > last+30) { // "S12E13-3 Acts": not an episode
				continue
			}
			for i := last + 1; last > 0 && i < x; i++ {
				out += fmt.Sprint(i, ",")
			}
			out += fmt.Sprint(x, ",")
			last = x
		}
		from += m[1]
	}
}

// keepsEpisode says whether an episode's new name still says the same episodes as its present one. A season pack does
// not: Sonarr would lose the episode.
func keepsEpisode(item Item, newName, oldPath string) bool {
	if item.App != "sonarr" {
		return true
	}
	old := episodesIn(filepath.Base(oldPath))
	return old != "" && old == episodesIn(newName)
}
