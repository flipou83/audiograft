//go:build cgo

package engine

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/planner"
	"github.com/flipou83/audiograft/internal/titles"
)

// The points of every sound track.
//
// Radarr and Sonarr give their points from the NAME of a file and only look at its first sound track: a film with an
// English TrueHD, a French DTS-HD MA and an English DD+ Atmos earns the points of one sound at best (and with many
// profiles none at all, or a penalty, because the formats exclude one another). Audiograft counts each track, in each
// language you want, and adds what they do not see: a number in the name (…AudioGraft2500…), and a few custom formats
// that together are worth that number (1750 = 250 + 500 + 1000: eight formats, each worth twice the one before).
//
//	total = the picture, the group and the rest, as Radarr/Sonarr rate them + every track
//	number in the name = total - what Radarr/Sonarr give for the name alone
//
// This replaces the single tag, which had to be worth more and more for all the files at once.

const (
	bonusStep  = 250
	bonusBits  = 8
	bonusMax   = bonusStep * (1<<bonusBits - 1)
	bonusName  = "Audiograft +%d"
	bonusAbove = 250 // above the best version seen online, which Audiograft has judged and found no better
)

// TrackPointsOn: the points of the tracks are counted (settings; on unless switched off, or without the tag).
func TrackPointsOn(cfg config.Map) bool {
	return MarkManaged(cfg) && config.At(cfg, "after.track_points") != false
}

// The points of the TRaSH Guides, the reference for Radarr and Sonarr. Each can be changed in the settings.
var formatPoints = map[string]int{
	"truehd_atmos": 5000, "dts_x": 4500, "ddp_atmos": 3000, "truehd": 2750, "dtshd_ma": 2500, "flac": 2250, "pcm": 2250,
	"dtshd_hra": 2000, "ddp": 1750, "dts": 1250, "aac": 1000, "ac3": 750, "mp3": 500, "opus": 250,
}

// PointsOfFormats are the points of each sound format in force.
func PointsOfFormats(cfg config.Map) map[string]int {
	out := map[string]int{}
	for f, n := range formatPoints {
		out[f] = n
		if v, ok := config.At(cfg, "after.points_"+f).(float64); ok {
			out[f] = max(0, int(v))
		}
	}
	return out
}

// trackPoints adds up the tracks: each format once per language, commentaries never. The languages you did not ask for
// count for the share given in the settings (nothing by default).
func (c *Ctx) trackPoints(item Item, tracks []media.AudioTrack) (total int, detail []string) {
	cfg := c.Config()
	pts := PointsOfFormats(cfg)
	wanted := planner.PlainLanguages(c.EffectivePrefs(item), item.OrigLang)
	seen := map[string]bool{}
	for _, t := range tracks {
		if planner.Extra(&t) || seen[t.Lang+"|"+t.Cls] {
			continue
		}
		seen[t.Lang+"|"+t.Cls] = true
		n := pts[t.Cls]
		if !slices.Contains(wanted, t.Lang) {
			n = n * config.Int(cfg, "after.points_other_languages") / 100
		}
		if n > 0 {
			total += n
			detail = append(detail, fmt.Sprintf("%s +%d", t.Label(), n))
		}
	}
	return total, detail
}

func markRx(cfg config.Map) *regexp.Regexp {
	return regexp.MustCompile(`\.` + regexp.QuoteMeta(MarkTag(cfg)) + `(\d*)\b`)
}

// pointed: the name carries its own number of points.
func pointed(cfg config.Map, path string) bool {
	m := markRx(cfg).FindStringSubmatch(filepath.Base(path))
	return m != nil && m[1] != ""
}

// withoutMark is the name as it would be without the tag.
func withoutMark(cfg config.Map, name string) string { return markRx(cfg).ReplaceAllString(name, "") }

var reAV1 = regexp.MustCompile(`(?i)[ .]AV1\b`)

func (c *Ctx) nameScore(item Item, name string) (int, bool) {
	if s := c.localScore(item.App, item.ProfileID, name); s != nil {
		return *s, true
	}
	if p := c.Parse(item.App, name); p != nil && p.Score != nil {
		return *p.Score, true
	}
	return 0, false
}

// bonusOf is the number that goes in the name of a file, and how it was worked out. gap: what Radarr/Sonarr give to the
// file is so much less than what they give to its name.
func (c *Ctx) bonusOf(item Item, name string, tracks []media.AudioTrack, gap int) (n int, why string, ok bool) {
	plain := withoutMark(c.Config(), name)
	seen, ok1 := c.nameScore(item, plain)
	silent := titles.ComposeTitle(plain, nil, 0)
	rest, ok2 := c.nameScore(item, silent)
	if !ok1 || !ok2 {
		return 0, "", false
	}
	// a name without any sound may be punished for that ("No Audio" -10000), which hid all the points of the tracks
	if s, k := c.nameScore(item, titles.ComposeTitle(plain, []titles.Track{{Cls: "aac", Channels: 2}}, 1)); k {
		rest = max(rest, s)
	}
	if reAV1.MatchString(silent) { // you want AV1: a profile that punishes it does not count here
		if s, k := c.nameScore(item, reAV1.ReplaceAllString(silent, "")); k {
			rest = max(rest, s)
		}
	}
	sound, detail := c.trackPoints(item, tracks)
	total := rest + sound
	why = fmt.Sprintf("Points: %d for the picture and the rest", rest)
	if len(detail) > 0 {
		why += " · " + strings.Join(detail, " · ")
	}
	why += fmt.Sprintf(" = %d", total)
	floor, from := 0, ""
	if item.ProfileID != 0 {
		if p, err := c.ProfileSummary(item.App, item.ProfileID); err == nil && p != nil {
			floor = max(floor, p.MinScore)
		}
	}
	for _, r := range c.DB.ListReleases(item.Key) {
		if r.CFScore+bonusAbove > floor {
			floor, from = r.CFScore+bonusAbove, r.Title
		}
	}
	if s := c.replacedScore(item); s+bonusAbove > floor { // whatever its points, the file that was replaced was no better
		floor, from = s+bonusAbove, "the file it takes the place of"
	}
	if total < floor {
		total = floor
		if from != "" {
			why += fmt.Sprintf(", raised to %d: above '%s', which was judged and is no better", floor, short(from, 70))
		}
	}
	n = (total - seen + gap + bonusStep - 1) / bonusStep * bonusStep
	if n == 2000 { // Radarr would read a year in it
		n += bonusStep
	}
	return max(bonusStep, min(n, bonusMax)), why, true
}

// replacedScore is the best score of the files that this one takes the place of. Their releases are still online and Radarr
// would take one back if the new file were worth less (All the President's Men, 26 December 2026: 3965, then 2550). Those made
// here count too: a score never goes down (A Minecraft Movie, the same day: 7940, then 5440).
func (c *Ctx) replacedScore(item Item) int {
	best := 0
	if item.ArrScore != nil && !newsFor(item) { // about to be replaced
		best = *item.ArrScore
	}
	for _, ch := range c.DB.ChangesOf(item.Key) {
		if ch.ScoreBefore != nil && ch.ScoreAfter != nil {
			best = max(best, *ch.ScoreBefore)
		}
	}
	return best
}

// bonusRx recognises the numbers that contain one step (its bit), and nothing else.
func bonusRx(tag string, bit int) string {
	var l []string
	for n := bonusStep; n <= bonusMax; n += bonusStep {
		if n/bonusStep>>bit&1 == 1 {
			l = append(l, strconv.Itoa(n))
		}
	}
	return `\b` + tag + `(?:` + strings.Join(l, "|") + `)\b`
}

// EnsureBonus creates the formats when missing and gives them their points in every profile of the application, where
// something changed them (Profilarr puts back at 0 what it does not know).
func (c *Ctx) EnsureBonus(app string) error {
	_, err := c.putBonus(app)
	return err
}

// putBonus: reset = the points were there and somebody (Profilarr, Recyclarr) had put them back at 0.
func (c *Ctx) putBonus(app string) (reset bool, err error) {
	markMu.Lock()
	defer markMu.Unlock()
	a := c.Arr(app)
	tag := MarkTag(c.Config())
	var formats []map[string]any
	if err := a.Req("GET", "customformat", nil, nil, 0, &formats); err != nil {
		return false, err
	}
	ids := map[int]int{} // format -> points
	for bit := range bonusBits {
		pts := bonusStep << bit
		name, rx, id := fmt.Sprintf(bonusName, pts), bonusRx(tag, bit), 0
		body := map[string]any{"name": name, "includeCustomFormatWhenRenaming": false, "specifications": []any{map[string]any{
			"name": "Audiograft points", "implementation": "ReleaseTitleSpecification", "negate": false, "required": false,
			"fields": []any{map[string]any{"name": "value", "value": rx}}}}}
		for _, f := range formats {
			if f["name"] == name {
				id = int(toF(f["id"]))
				if !strings.Contains(fmt.Sprint(f["specifications"]), rx) {
					body["id"] = id
					if err := a.Req("PUT", "customformat/"+strconv.Itoa(id), nil, body, 0, nil); err != nil {
						return false, fmt.Errorf("cannot update the custom format: %w", err)
					}
				}
			}
		}
		if id == 0 {
			var made map[string]any
			if err := a.Req("POST", "customformat", nil, body, 0, &made); err != nil {
				return false, fmt.Errorf("cannot create the custom format: %w", err)
			}
			id = int(toF(made["id"]))
			c.Logf("", "Created the custom format '%s' in %s", name, capital(app))
		}
		ids[id] = pts
	}
	var profs []map[string]any
	if err := a.Req("GET", "qualityprofile", nil, nil, 0, &profs); err != nil {
		return false, err
	}
	for _, p := range profs {
		var before map[string]bool
		mark := fmt.Sprintf("bonus|%s|%d", app, int(toF(p["id"])))
		c.DB.KVGet(mark, &before)
		items, _ := p["formatItems"].([]any)
		have := map[int]bool{}
		changed := false
		for _, x := range items {
			m, _ := x.(map[string]any)
			id := int(toF(m["format"]))
			if pts, ok := ids[id]; ok {
				have[id] = true
				if int(toF(m["score"])) != pts {
					m["score"], changed = pts, true
					reset = reset || before["set"]
				}
			}
		}
		for id, pts := range ids {
			if !have[id] {
				items, changed = append(items, map[string]any{"format": id, "name": fmt.Sprintf(bonusName, pts), "score": pts}), true
			}
		}
		if !changed {
			if !before["set"] {
				c.DB.KVSet(mark, map[string]bool{"set": true})
			}
			continue
		}
		p["formatItems"] = items
		if err := a.Req("PUT", "qualityprofile/"+strconv.Itoa(int(toF(p["id"]))), nil, p, 0, nil); err != nil {
			return false, fmt.Errorf("cannot set the points in the profile '%v': %w", p["name"], err)
		}
		c.Logf("", "%s, profile '%v': the points of the sound tracks are in place", capital(app), p["name"])
		c.DB.KVSet(mark, map[string]bool{"set": true})
	}
	return reset, nil
}

// pointedName puts the number in a name that carries the tag, once Radarr/Sonarr have confirmed that they count it as
// planned. "" = keep the name as it is.
func (c *Ctx) pointedName(item Item, name string, tracks []media.AudioTrack, gap int) (string, int, string) {
	cfg := c.Config()
	rx := markRx(cfg)
	if !TrackPointsOn(cfg) || c.Sealed(item.App) || item.ProfileID == 0 || !rx.MatchString(name) {
		return "", 0, ""
	}
	n, why, ok := c.bonusOf(item, name, tracks, gap)
	if !ok {
		return "", 0, ""
	}
	if err := c.EnsureBonus(item.App); err != nil {
		c.Warn(item.Key, "The points of the sound tracks could not be put in %s: %v", capital(item.App), err)
		return "", 0, ""
	}
	out := rx.ReplaceAllString(name, "."+MarkTag(cfg)+strconv.Itoa(n))
	a := c.Arr(item.App)
	with, err := a.Parse(out)
	if err != nil || with == nil || with.Score == nil {
		return "", 0, ""
	}
	plain, err := a.Parse(withoutMark(cfg, name))
	if err != nil || plain == nil || plain.Score == nil || *with.Score != *plain.Score+n {
		return "", 0, "" // read otherwise than planned: the old way
	}
	return out, *with.Score, why
}

// retag gives the points to a file finished before they existed (or whose points no longer hold): only its name changes.
func (w *Worker) retag(key string) (done bool) {
	c := w.c
	it := c.DB.GetItem(key)
	if it == nil || !newsFor(*it) {
		return false
	}
	free := w.hold(key)
	if free == nil {
		return false
	}
	defer free()
	local := c.Local(it.Path)
	ext := filepath.Ext(local)
	stem := strings.TrimSuffix(filepath.Base(local), ext)
	mi, err := media.Probe(local, media.DefaultOptions)
	if err != nil {
		return false
	}
	from := stem
	if c.noTag(*it) {
		if body, group := splitGroup(stem); group != "" {
			from = body + "." + MarkTag(c.Config()) + "-" + group
		} else {
			from = body + "." + MarkTag(c.Config())
		}
	}
	gap := 0
	if from == stem && pointed(c.Config(), it.Path) { // what it is really worth, which its name alone does not always tell
		p, err := c.Arr(it.App).Parse(stem)
		if fs := c.Arr(it.App).FileScoreOf(it.Arr(), it.Path); err == nil && p != nil && p.Score != nil && fs.Score != nil {
			gap = max(0, *p.Score-*fs.Score)
		}
	}
	name, score, why := c.pointedName(*it, from, mi.Audio, gap)
	if name == "" || name == stem || len(name+ext) > 240 || !keepsEpisode(*it, name, local) {
		return false
	}
	to := filepath.Join(filepath.Dir(local), name+ext)
	if on, _ := c.watched(*it, local, false); on || exists(to) {
		return false // (a player that reads the film would no longer find it)
	}
	c.DB.KVSet(swapKey+key, swapNote{Target: local, Final: to}) // stopped in the middle: the next start ends it
	if os.Rename(local, to) != nil {
		c.DB.KVDel(swapKey + key)
		return false
	}
	c.DB.UpdateItem(key, F{"path": renamedPath(it.Path, to)})
	if c.moveCompanions(key, local, to) {
		c.DB.KVDel(swapKey + key)
	}
	c.Logf(key, "%s", why)
	c.Logf(key, "New file name: %s", filepath.Base(to))
	c.DB.AddHistory(key, "points", short(why, 600))
	a := c.Arr(it.App)
	if id, err := a.Rescan(it.Arr()); err != nil {
		c.Warn(key, "Could not notify %s: %v", it.App, err)
	} else {
		a.WaitCommand(id)
		fs := a.FileScoreOf(it.Arr(), renamedPath(it.Path, to))
		if fs.Score != nil {
			score = *fs.Score
		}
	}
	c.DB.UpdateItem(key, F{"arr_score": score})
	return true
}

// noTag: a file built here whose name no longer carries the tag. "Rename Files" in Radarr/Sonarr writes the names again
// from what they know.
func (c *Ctx) noTag(it Item) bool {
	return it.Status == "done" && !markRx(c.Config()).MatchString(filepath.Base(it.Path)) && c.builtHere(it)
}

// lostTag: and its points went with it: any single version could replace the file.
func (c *Ctx) lostTag(it Item) bool { return c.noTag(it) && !c.anchored(it) }

// needsPoints: a finished file with the old tag, or that Radarr/Sonarr could replace by a version already judged.
func (c *Ctx) needsPoints(it Item) bool {
	m := markRx(c.Config()).FindStringSubmatch(filepath.Base(it.Path))
	if !newsFor(it) || it.ProfileID == 0 {
		return false
	}
	if m == nil && !(c.noTag(it) && c.anchored(it)) {
		return c.lostTag(it)
	}
	if m != nil && m[1] == "" {
		return true
	}
	if it.ArrScore == nil || m != nil && m[1] == strconv.Itoa(bonusMax) {
		return false
	}
	for _, r := range c.DB.ListReleases(it.Key) {
		if r.CFScore >= *it.ArrScore {
			return true
		}
	}
	return c.replacedScore(it) >= *it.ArrScore
}

// pointsLoop keeps the points in place, and gives them little by little to the files made before.
func (w *Worker) pointsLoop() {
	c := w.c
	book := struct { // when each file was last looked at, and since when the points are what they are
		Points string             `json:"points"`
		Since  float64            `json:"since"`
		Seen   map[string]float64 `json:"seen"`
	}{Seen: map[string]float64{}}
	c.DB.KVGet("points_book", &book)
	for wait := 3 * time.Minute; ; wait = 10 * time.Minute {
		select {
		case <-w.stop:
			return
		case <-time.After(wait):
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					c.Warn("", "points of the sound tracks: %v", r)
				}
			}()
			cfg := c.Config()
			for _, app := range []string{"radarr", "sonarr"} {
				c.putSitePoints(app)
			}
			if !TrackPointsOn(cfg) {
				return
			}
			ready := map[string]bool{}
			for _, app := range []string{"radarr", "sonarr"} {
				if !config.Bool(cfg, app+".enabled") || c.stillSealed(app) {
					continue
				}
				reset, err := c.putBonus(app)
				if err != nil {
					continue // not answering: the next round
				}
				if reset { // Profilarr has just rewritten the profiles: the rest of what Audiograft keeps there comes back too
					for k := range c.DB.KVPrefix("zeroed|" + app + "|") {
						c.DB.KVDel(k)
					}
					c.DB.KVDel(sitesKey + app)
					c.putSitePoints(app)
					c.ZeroFormats()
					c.EnsureMarkAll()
				}
				ready[app] = !unmonitorsMissing(c, app)
			}
			if p := fmt.Sprint(PointsOfFormats(cfg), config.Int(cfg, "after.points_other_languages")); p != book.Points {
				if book.Points != "" { // (at the very first look, nothing has changed)
					book.Since = Now()
				}
				book.Points = p
			}
			defer func() { c.DB.KVSet("points_book", book) }()
			items := c.DB.ListItems()
			if len(items) > 0 {
				here := map[string]bool{}
				for _, it := range items {
					here[it.Key] = true
				}
				maps.DeleteFunc(book.Seen, func(k string, _ float64) bool { return !here[k] })
			}
			c.anchorAll(items, ready)
			n := 0
			for _, it := range items {
				if n >= 25 || w.Draining() || w.scanPending() {
					return
				}
				if seen := book.Seen[it.Key]; ready[it.App] && ((Now()-seen > 86400 || it.LastModified > seen || Now()-seen > 3600 && c.lostTag(it)) && c.needsPoints(it) || seen < book.Since && newsFor(it) && pointed(cfg, it.Path)) {
					book.Seen[it.Key] = Now()
					if w.retag(it.Key) {
						n++
					}
				}
			}
		}()
	}
}

// unmonitorsMissing: Radarr/Sonarr is set to stop watching a film whose file disappears, which a new name looks like.
func unmonitorsMissing(c *Ctx, app string) bool {
	var m map[string]any
	if c.Arr(app).Req("GET", "config/mediamanagement", nil, nil, 0, &m) != nil {
		return true
	}
	return m["autoUnmonitorPreviouslyDownloadedMovies"] == true || m["autoUnmonitorPreviouslyDownloadedEpisodes"] == true
}

// hold takes a file so that nobody else touches it; nil when it is already taken.
func (w *Worker) hold(key string) func() {
	t := tag{"prepare", key}
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, lane := range []string{"prepare", "process", "finalize"} {
		if x := (tag{lane, key}); w.queued[x] || w.running[x] {
			return nil
		}
	}
	w.running[t] = true
	return func() { w.mu.Lock(); delete(w.running, t); w.mu.Unlock() }
}
