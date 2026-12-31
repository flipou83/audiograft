//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/langs"
	"github.com/flipou83/audiograft/internal/planner"
)

// What Radarr and Sonarr cannot find. They refuse a version whose name does not reach their score, their size or their
// languages, and a film can stay missing for years while three halves of it exist: the picture here, the sound there. After
// they have searched in vain, Audiograft looks by itself, among all the versions, and puts the best ones together as it
// does for any other film.
//
// For the rest of the program the film is one whose file cannot be read: a small file holds its place in its folder,
// under a name that Radarr and Sonarr do not look at. It leaves when the film arrives, or when nothing was found.

const (
	whyMissing   = "missing"
	placeSuffix  = ".audiograft-missing"
	absentAtOnce = 3 // files looked for at the same time
)

var absentRest = []float64{0, 7 * 86400, 14 * 86400, 30 * 86400}

func (c *Ctx) isMissing(it Item) bool { return c.replaceAsked(it) == whyMissing }

// unreadable: nothing can be read in the file that is there, only its announced length is known.
func (c *Ctx) unreadable(it Item) bool {
	w := c.replaceAsked(it)
	return w == whyUnreadable || w == whyMissing
}

// absentPrefs: for a film that is not there at all, any picture in high definition will do, down to the size chosen.
func absentPrefs(cfg config.Map, p *planner.Prefs) {
	low := config.Str(cfg, "seek.own_min")
	order := []string{"2160p", "1080p", "720p", "480p"}
	at := slices.Index(order, low)
	if at < 0 {
		at, low = 2, "720p"
	}
	p.Video.DamagedMin = low
	if len(p.Video.ResolutionOrder) > 0 {
		for _, r := range order[:at+1] {
			if !slices.Contains(p.Video.ResolutionOrder, r) {
				p.Video.ResolutionOrder = append(slices.Clone(p.Video.ResolutionOrder), r)
			}
		}
	}
	p.Video.ResolutionBan = slices.DeleteFunc(slices.Clone(p.Video.ResolutionBan), func(r string) bool { return slices.Contains(order[:at+1], r) })
}

// absentLanguages: the languages the new file must hold, and whether one of them is enough.
func absentLanguages(cfg config.Map, p planner.Prefs, orig string) (l []string, one bool) {
	if orig == "und" {
		orig = ""
	}
	mode := config.Str(cfg, "seek.own_languages")
	if mode == "wanted" || mode == "one" {
		for _, x := range p.Audio.Languages {
			if x == "original" {
				x = orig
			}
			if x != "" && !slices.Contains(l, x) {
				l = append(l, x)
			}
		}
		return l, mode == "one"
	}
	if orig != "" {
		l = []string{orig}
	}
	return l, false
}

// startAbsent puts one missing film or episode in the line, like any film to improve. false = it cannot be done now.
func (w *Worker) startAbsent(app string, id int) (title string, ok bool) {
	c := w.c
	cfg := c.Config()
	a := c.Arr(app)
	it := Item{App: app, SearchID: id, Status: "wanted"}
	var folder string
	var mins int
	var lang map[string]any
	if app == "radarr" {
		var m map[string]any
		if a.Req("GET", "movie/"+strconv.Itoa(id), nil, nil, 60*time.Second, &m) != nil || m["hasFile"] == true || jstr(m, "path") == "" {
			return "", false
		}
		it.Key, it.ArrID, it.ProfileID = fmt.Sprintf("radarr-%d", id), id, jint(m, "qualityProfileId")
		it.Title = fmt.Sprintf("%s (%d)", jstr(m, "title"), jint(m, "year"))
		folder, mins = jstr(m, "path"), jint(m, "runtime")
		lang, _ = m["originalLanguage"].(map[string]any)
	} else {
		var e, s map[string]any
		if a.Req("GET", "episode/"+strconv.Itoa(id), nil, nil, 60*time.Second, &e) != nil || e["hasFile"] == true || jint(e, "seriesId") == 0 ||
			a.Req("GET", "series/"+strconv.Itoa(jint(e, "seriesId")), nil, nil, 60*time.Second, &s) != nil || jstr(s, "path") == "" {
			return "", false
		}
		season, episode := jint(e, "seasonNumber"), jint(e, "episodeNumber")
		it.Key, it.ProfileID, it.SeriesID, it.Season, it.Episode = fmt.Sprintf("sonarr-m%d", id), jint(s, "qualityProfileId"), jint(s, "id"), &season, &episode
		it.Title = fmt.Sprintf("%s S%02dE%02d", jstr(s, "title"), season, episode)
		folder = c.seasonFolder(jstr(s, "path"), season, s["seasonFolder"] != false)
		if mins = jint(e, "runtime"); mins == 0 {
			mins = jint(s, "runtime")
		}
		lang, _ = s["originalLanguage"].(map[string]any)
	}
	if c.DB.GetItem(it.Key) != nil || mins <= 0 || w.Busy(it.Key) {
		return "", false
	}
	it.OrigLang = langs.Norm(jstr(lang, "name"))
	local := LocalPath(cfg, folder, "arr")
	root := filepath.Dir(local)
	if app == "sonarr" {
		root = filepath.Dir(LocalPath(cfg, strings.TrimSuffix(folder, "/"), "arr"))
		if !exists(root) { // a series that has no folder yet
			root = filepath.Dir(root)
		}
	}
	if !exists(root) { // the library is away: nothing is created beside it
		return "", false
	}
	made := !exists(local)
	if os.MkdirAll(local, 0o775) != nil {
		return "", false
	}
	if made { // the owner of the other folders, or Radarr and Sonarr could not write in it
		if fi, err := os.Stat(root); err == nil {
			if sys, ok := fi.Sys().(*syscall.Stat_t); ok {
				_ = os.Chown(local, int(sys.Uid), int(sys.Gid))
			}
			_ = os.Chmod(local, fi.Mode().Perm())
		}
	}
	name := strings.TrimSpace(noDiskName.Replace(strings.Replace(it.Title, " S", " - S", 1)))
	if app == "radarr" {
		name = strings.TrimSpace(noDiskName.Replace(it.Title))
	}
	name += placeSuffix
	place := filepath.Join(local, name)
	if os.WriteFile(place, []byte("Audiograft is looking for "+it.Title+". This file goes away by itself.\n"), 0o664) != nil {
		if made {
			_ = os.Remove(local)
		}
		return "", false
	}
	if fi, err := os.Stat(local); err == nil {
		if sys, ok := fi.Sys().(*syscall.Stat_t); ok {
			_ = os.Chown(place, int(sys.Uid), int(sys.Gid))
		}
	}
	fi, err := os.Stat(place)
	if err != nil {
		return "", false
	}
	mtime := float64(fi.ModTime().UnixNano()) / 1e9
	it.Path = strings.TrimRight(folder, `/\`) + "/" + name
	c.DB.KVSet("replace:"+it.Key, asked{ID: careID(fi.Size(), mtime), Why: whyMissing, Mins: mins, Place: place, Made: made, At: Now()})
	c.DB.UpsertItem(it.Key, F{"app": app, "arr_id": it.ArrID, "search_id": id, "title": it.Title, "path": it.Path, "size": fi.Size(), "mtime": mtime, "status": "wanted",
		"orig_lang": it.OrigLang, "profile_id": it.ProfileID, "series_id": it.SeriesID, "season": it.Season, "episode": it.Episode, "current": "", "checked": 0, "last_names": 0})
	c.Logf(it.Key, "%s cannot find it: Audiograft looks for it itself, among all the versions", capital(app))
	if !w.Submit("prepare", it.Key) {
		c.endAbsent(it.Key)
		return "", false
	}
	return it.Title, true
}

var reSeasonName = regexp.MustCompile(`(?i)^(?:season|saison|staffel|temporada|stagione|s)[ ._-]*0*(\d+)$`)

// seasonFolder is the folder of a season: the one that is there, else the usual name.
func (c *Ctx) seasonFolder(series string, season int, inFolder bool) string {
	series = strings.TrimRight(series, "/")
	if !inFolder {
		return series
	}
	l, _ := os.ReadDir(LocalPath(c.Config(), series, "arr"))
	for _, e := range l {
		if m := reSeasonName.FindStringSubmatch(e.Name()); m != nil && e.IsDir() {
			if n, _ := strconv.Atoi(m[1]); n == season {
				return series + "/" + e.Name()
			}
		}
	}
	if season == 0 {
		return series + "/Specials"
	}
	return fmt.Sprintf("%s/Season %02d", series, season)
}

// endAbsent takes the place away once the search is over: the film arrived, or nothing was found. While the work goes on it
// does nothing.
func (c *Ctx) endAbsent(key string) {
	var a asked
	if !c.DB.KVGet("replace:"+key, &a) || a.Why != whyMissing {
		return
	}
	it := c.DB.GetItem(key)
	if c.Worker != nil && c.Worker.Busy(key) || it != nil && c.isMissing(*it) && busyStatus(it.Status) {
		return
	}
	found := it != nil && !c.isMissing(*it)
	if strings.HasSuffix(a.Place, placeSuffix) {
		removeQuiet(a.Place)
		if a.Made && !found {
			_ = os.Remove(filepath.Dir(a.Place)) // only when it is empty
		}
	}
	c.DB.KVDel("replace:" + key)
	if it != nil && !found {
		c.DB.DeleteItem(key)
	}
}

// absents are the ones under way. Those that a stop left behind are ended.
func (w *Worker) absents() (n int) {
	c := w.c
	for k, v := range c.DB.KVPrefix("replace:") {
		var a asked
		if json.Unmarshal([]byte(v), &a) != nil || a.Why != whyMissing {
			continue
		}
		key := strings.TrimPrefix(k, "replace:")
		c.endAbsent(key)
		if c.DB.KVGet("replace:"+key, &a) {
			n++
		}
	}
	return n
}

// arrivedMeanwhile: Radarr/Sonarr found the film while Audiograft was working on it.
func (c *Ctx) arrivedMeanwhile(it Item) bool {
	what := "movie/"
	if it.App == "sonarr" {
		what = "episode/"
	}
	var m map[string]any
	return c.Arr(it.App).Req("GET", what+strconv.Itoa(it.SearchID), nil, nil, 60*time.Second, &m) == nil && m["hasFile"] == true
}

// seekAbsent starts the search of one film or episode that the application did not find after several tries.
func (w *Worker) seekAbsent(s *Seek, app string, list []wantedOne, got func(int) bool) {
	c := w.c
	cfg := c.Config()
	if config.At(cfg, "seek.own") == false || !UsesProwlarr(cfg) || w.absents() >= absentAtOnce {
		return
	}
	after := int(config.Or(cfg, "seek.own_after", 2))
	for _, x := range list {
		if t := s.Tries[x.key]; after > 0 && (t == nil || t.N < after || Now()-t.At < 6*3600) {
			continue // (the last search of the application may still bring something)
		}
		for _, id := range x.ids {
			k := fmt.Sprintf("%s|%d", app, id)
			if t := s.Own[k]; got(id) || t != nil && Now()-t.At < absentRest[min(t.N, len(absentRest)-1)] {
				continue
			}
			t := s.Own[k]
			if t == nil {
				t = &tried{}
				s.Own[k] = t
			}
			title, ok := w.startAbsent(app, id)
			if !ok { // nothing was searched (the library is away, Radarr restarts): again in six hours, whatever its rest
				t.At = Now() - absentRest[min(t.N, len(absentRest)-1)] + 6*3600
				continue
			}
			t.N, t.At = t.N+1, Now()
			s.Lines = append(s.Lines, TidyLine{Now(), fmt.Sprintf("%s cannot find %s: Audiograft looks for it itself", capital(app), title)})
			return
		}
	}
}
