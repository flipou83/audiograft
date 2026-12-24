//go:build cgo

package engine

import (
	"fmt"
	"math"
	"path/filepath"
	"regexp"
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
	cfg := c.Config()
	res := c.syncer().Measure(curPath, a.Ordinal, nwPath, b.Ordinal, cur.Duration, nw.Duration, MeasureOpts{
		MaxShift: config.Float(cfg, "checks.max_shift_s"), TolMS: config.Float(cfg, "checks.sync_tolerance_ms"),
		Every: config.Float(cfg, "checks.sync_every_min") * 60})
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
	reSeasonEp = regexp.MustCompile(`(?i)\bS(\d{1,4})[ ._-]?((?:[ ._-]?E\d{1,4})+)(?:-(\d{1,4})\b)?`)
	reEpNum    = regexp.MustCompile(`(?i)E(\d{1,4})`)
)

// episodesIn reads the episodes written in a name: "S02E05-E06" is "2:5,6"; "" when it says none.
func episodesIn(name string) string {
	m := reSeasonEp.FindStringSubmatch(strings.ReplaceAll(name, "_", "."))
	if m == nil {
		return ""
	}
	n, _ := strconv.Atoi(m[1])
	out := fmt.Sprint(n, ":")
	for _, e := range reEpNum.FindAllStringSubmatch(m[2], -1) {
		x, _ := strconv.Atoi(e[1])
		out += fmt.Sprint(x, ",")
	}
	if m[3] != "" {
		x, _ := strconv.Atoi(m[3])
		out += fmt.Sprint(x, ",")
	}
	return out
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
