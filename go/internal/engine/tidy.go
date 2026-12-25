//go:build cgo

package engine

import (
	"fmt"
	"net/url"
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
)

// Tidying the library, once a day. Off everywhere until the owner ticks the boxes himself: it deletes for good.
//
//   - one film, one file: when a folder holds the same film twice, the one with the best score stays, once its picture
//     has been read; the other is deleted for good. Trailers, extras and films in several parts are left alone.
//   - a film that TheMovieDB has removed: it is looked for under another number (that is what happens most of the time) and
//     linked to it, without touching the file. When it is nowhere, the film and its file are deleted. Only after two
//     looks a day apart, while TheMovieDB answers for other films, and a few per day at most.
//   - a film Radarr believes missing although its file is there is read again.

const (
	tidyKey     = "tidy"
	goneWait    = 20 * 3600 // between the two looks
	goneMaxADay = 10
)

var tidyMinBytes int64 = 50 << 20 // smaller than that is never "the film"

// Tidy is what was done, for the page and the journal.
type Tidy struct {
	Last     float64            `json:"last"`
	Doubles  int                `json:"doubles"` // files deleted
	GB       float64            `json:"gb"`
	Relinked int                `json:"relinked"`
	Gone     int                `json:"gone"`
	Lines    []TidyLine         `json:"lines"`
	Seen     map[string]float64 `json:"seen"`    // films removed from TheMovieDB: when it was first noticed
	Pending  []map[string]any   `json:"pending"` // films to add again under their new number
}

// TidyLine is one thing that was done.
type TidyLine struct {
	TS   float64 `json:"ts"`
	Text string  `json:"text"`
}

// TidyState reads it.
func (c *Ctx) TidyState() (t Tidy) {
	c.DB.KVGet(tidyKey, &t)
	if t.Seen == nil {
		t.Seen = map[string]float64{}
	}
	return t
}

func (c *Ctx) tidySay(t *Tidy, key, format string, a ...any) {
	s := fmt.Sprintf(format, a...)
	c.Logf(key, "%s", s)
	c.DB.AddHistory(key, "tidied", s)
	t.Lines = append(t.Lines, TidyLine{Now(), s})
	if len(t.Lines) > 100 {
		t.Lines = t.Lines[len(t.Lines)-100:]
	}
	c.DB.KVSet(tidyKey, *t)
}

var (
	reExtraDir  = regexp.MustCompile(`(?i)^(extras?|trailers?|featurettes?|behind the scenes|deleted scenes|interviews?|scenes?|shorts?|samples?|other|bonus|specials?|@eadir|\..*|#recycle)$`)
	reExtraName = regexp.MustCompile(`(?i)([-._ ](trailer|sample|featurette|behindthescenes|deleted|interview|scene|short|other|bonus|making[-._ ]?of)\d*$|^sample\b|\btrailer\b)`)
	reParts     = regexp.MustCompile(`(?i)[-._ \[(](cd|dvd|disc|disk|part|pt|partie)[-._ ]?([0-9]{1,2}|[ivx]{1,4}|one|two|a|b)\b`)
)

// filmsIn lists the films of a folder: the videos big enough, not being written, that are not extras.
func filmsIn(dir string) (out []string) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	for _, e := range ents {
		n := e.Name()
		stem := strings.TrimSuffix(n, filepath.Ext(n))
		if e.IsDir() || strings.HasPrefix(n, ".") || strings.Contains(n, ".audiograft-") || !slices.Contains(MuxExt, strings.ToLower(filepath.Ext(n))) || reExtraName.MatchString(stem) {
			continue
		}
		fi, err := e.Info()
		if err != nil || !fi.Mode().IsRegular() || fi.Size() < tidyMinBytes || time.Since(fi.ModTime()) < time.Hour { // the last: perhaps still being copied
			continue
		}
		out = append(out, filepath.Join(dir, n))
	}
	return out
}

// worth is the score of a file by your own wishes (picture and sound), then by its points.
type worth struct {
	path   string
	mi     *media.Info
	score  float64
	points int
	size   int64
	bad    bool
}

func (c *Ctx) worthOf(it Item, path string) (worth, error) {
	w := worth{path: path}
	fi, err := os.Stat(path)
	if err != nil {
		return w, err
	}
	w.size = fi.Size()
	if w.mi, err = media.Probe(path, media.DefaultOptions); err != nil {
		return w, err
	}
	stem := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	_, w.score, _ = planner.Score(c.EffectivePrefs(it), it.OrigLang, vidOf(w.mi.Video), w.mi.Audio, false)
	w.points, _ = c.trackPoints(it, w.mi.Audio)
	if s, ok := c.nameScore(it, withoutMark(c.Config(), stem)); ok {
		w.points += s
	}
	w.bad = c.DB.CareGet(careID(fi.Size(), float64(fi.ModTime().Unix()))).State == "damaged"
	return w, nil
}

func (w worth) better(o worth) bool {
	switch {
	case w.bad != o.bad:
		return !w.bad
	case w.score != o.score:
		return w.score > o.score
	case w.points != o.points:
		return w.points > o.points
	}
	return w.size > o.size
}

// readable: the file that stays must be sound before the other one goes.
func readable(w worth) bool {
	if w.bad {
		return false
	}
	r, err := media.QuickCheck(w.path, w.mi)
	return err == nil && r.State != "damaged"
}

// theSameTwice says whether two files of one folder are the same film (or the same episode).
func (c *Ctx) theSameTwice(it Item, main, other worth) bool {
	stem := func(p string) string { return strings.TrimSuffix(filepath.Base(p), filepath.Ext(p)) }
	if reParts.MatchString(stem(main.path)) || reParts.MatchString(stem(other.path)) {
		return false
	}
	a, b := main.mi.Duration, other.mi.Duration
	if a <= 0 || b <= 0 || min(a, b) < 0.6*max(a, b) {
		return false // an extra, or half a film
	}
	if it.App == "radarr" {
		mine := newsKeysOf(it)
		in := newsKeysIn(stem(other.path))
		for _, k := range in {
			if slices.Contains(mine, k) {
				return true
			}
		}
		if p := c.Parse(it.App, stem(other.path)); p != nil && p.MovieID != 0 {
			return p.MovieID == it.ArrID
		}
	}
	if min(a, b) < 0.985*max(a, b) {
		return false
	}
	same, seen := sameLooks(main.path, other.path, a, b) // the pictures decide
	return seen >= 5 && same*2 > seen
}

// tidyDoubles keeps one file per film (and per episode) in the folders of the library.
func (w *Worker) tidyDoubles(t *Tidy) {
	c := w.c
	tracked := map[string]Item{} // every file Radarr/Sonarr knows
	dirs := map[string][]Item{}
	for _, it := range c.DB.ListItems() {
		p := c.Local(it.Path)
		tracked[p] = it
		dirs[filepath.Dir(p)] = append(dirs[filepath.Dir(p)], it)
	}
	for dir, its := range dirs {
		if w.tidyStop() {
			return
		}
		if its[0].App == "radarr" && len(its) > 1 || reExtraDir.MatchString(filepath.Base(dir)) {
			continue // several films in one folder
		}
		files := filmsIn(dir)
		if len(files) <= len(its) {
			continue
		}
		for _, f := range files {
			if _, known := tracked[f]; known {
				continue
			}
			stem := strings.TrimSuffix(filepath.Base(f), filepath.Ext(f))
			for _, it := range its {
				if it.App == "sonarr" {
					if e := episodesIn(stem); e == "" || e != episodesIn(filepath.Base(it.Path)) {
						continue
					}
				}
				w.oneOfTwo(t, it, f)
				break
			}
		}
	}
}

func (w *Worker) oneOfTwo(t *Tidy, it Item, other string) {
	c := w.c
	free := w.hold(it.Key)
	if free == nil || busyStatus(it.Status) {
		if free != nil {
			free()
		}
		return
	}
	defer free()
	now := c.DB.GetItem(it.Key)
	if now == nil || now.Path != it.Path {
		return
	}
	a, e1 := c.worthOf(it, c.Local(it.Path))
	b, e2 := c.worthOf(it, other)
	if e1 != nil || e2 != nil || a.path == b.path || !c.theSameTwice(it, a, b) {
		return
	}
	keep, drop := a, b
	if b.better(a) {
		keep, drop = b, a
	}
	if !readable(keep) { // the best one is broken: the other stays, if it can be read
		if keep, drop = drop, keep; !readable(keep) {
			return
		}
	}
	x, e1 := os.Stat(keep.path)
	y, e2 := os.Stat(drop.path)
	if e1 != nil || e2 != nil || os.SameFile(x, y) || x.Size() != keep.size || y.Size() != drop.size {
		return // the same file under two names, or one of them has just changed
	}
	if err := os.Remove(drop.path); err != nil {
		c.Warn(it.Key, "The second file of this film could not be deleted: %v", err)
		return
	}
	t.Doubles++
	t.GB += float64(drop.size) / 1e9
	c.tidySay(t, it.Key, "%s was there twice: '%s' (score %.1f) stays, '%s' (score %.1f) is deleted, %.1f GB freed", it.Title,
		short(filepath.Base(keep.path), 110), keep.score, short(filepath.Base(drop.path), 110), drop.score, float64(drop.size)/1e9)
	if keep.path == b.path {
		c.DB.UpdateItem(it.Key, F{"path": renamedPath(it.Path, keep.path)})
	}
	ar := c.Arr(it.App)
	if id, err := ar.Rescan(it.Arr()); err == nil {
		ar.WaitCommand(id)
	}
}

func (w *Worker) tidyStop() bool {
	select {
	case <-w.stop:
		return true
	default:
	}
	return w.Draining() || w.scanPending() || w.c.PreflightView().State != "ok"
}

func jstr(m map[string]any, k string) string { s, _ := m[k].(string); return s }
func jint(m map[string]any, k string) int    { return int(toF(m[k])) }

// tidyGone deals with the films TheMovieDB has removed.
func (w *Worker) tidyGone(t *Tidy) {
	c := w.c
	a := c.Arr("radarr")
	for i := 0; i < len(t.Pending); { // a film whose new entry Radarr refused last time
		if w.addAgain(t, t.Pending[i]) {
			t.Pending = slices.Delete(t.Pending, i, i+1)
			c.DB.KVSet(tidyKey, *t)
			continue
		}
		i++
	}
	var all []map[string]any
	if err := a.Req("GET", "movie", nil, nil, 180*time.Second, &all); err != nil {
		return
	}
	gone := map[string]bool{}
	var list []map[string]any
	for _, m := range all {
		id := strconv.Itoa(jint(m, "id"))
		if jstr(m, "status") == "deleted" {
			gone[id] = true
			if t.Seen[id] == 0 {
				t.Seen[id] = Now()
			}
			list = append(list, m)
			continue
		}
		if m["hasFile"] != true && len(filmsIn(c.Local(jstr(m, "path")))) == 1 { // the file is there, Radarr does not know
			_, _ = a.Rescan(Item{App: "radarr", ArrID: jint(m, "id")}.Arr())
		}
	}
	for id := range t.Seen {
		if !gone[id] {
			delete(t.Seen, id) // back on TheMovieDB
		}
	}
	c.DB.KVSet(tidyKey, *t)
	deleted := 0
	for _, m := range list {
		if w.tidyStop() || deleted >= goneMaxADay {
			return
		}
		title := fmt.Sprintf("%s (%d)", jstr(m, "title"), jint(m, "year"))
		same, sure := c.newNumber(m)
		key := fmt.Sprintf("radarr-%d", jint(m, "id"))
		if !sure {
			continue // TheMovieDB does not answer well: another day
		}
		free := w.hold(key)
		if free == nil {
			continue
		}
		func() {
			defer free()
			if it := c.DB.GetItem(key); it != nil && busyStatus(it.Status) {
				return
			}
			if same != nil {
				w.relink(t, m, same, all)
				return
			}
			if Now()-t.Seen[strconv.Itoa(jint(m, "id"))] < goneWait {
				return
			}
			if err := a.Req("DELETE", "movie/"+strconv.Itoa(jint(m, "id")), url.Values{"deleteFiles": {"true"}, "addImportExclusion": {"false"}}, nil, 0, nil); err != nil {
				c.Warn(key, "The film removed from TheMovieDB could not be deleted: %v", err)
				return
			}
			deleted++
			t.Gone++
			t.GB += toF(m["sizeOnDisk"]) / 1e9
			c.tidySay(t, "", "%s no longer exists on TheMovieDB, under any number: the film and its file are deleted (%.1f GB)", title, toF(m["sizeOnDisk"])/1e9)
		}()
	}
}

// newNumber looks for a film under another number. sure = TheMovieDB answers, so that "nil" really means nowhere.
func (c *Ctx) newNumber(m map[string]any) (found map[string]any, sure bool) {
	a := c.Arr("radarr")
	look := func(term string) (l []map[string]any, err error) {
		err = a.Req("GET", "movie/lookup", url.Values{"term": {term}}, nil, 60*time.Second, &l)
		return l, err
	}
	old, year, imdb := jint(m, "tmdbId"), jint(m, "year"), jstr(m, "imdbId")
	names := map[string]bool{newsName(jstr(m, "title")): true, newsName(jstr(m, "originalTitle")): true}
	delete(names, "")
	fits := func(x map[string]any) bool {
		if jint(x, "tmdbId") == 0 || jint(x, "tmdbId") == old || jstr(x, "status") == "deleted" {
			return false
		}
		if imdb != "" && jstr(x, "imdbId") == imdb {
			return true
		}
		if imdb != "" && jstr(x, "imdbId") != "" || !(names[newsName(jstr(x, "title"))] || names[newsName(jstr(x, "originalTitle"))]) {
			return false
		}
		d, r1, r2 := jint(x, "year")-year, jint(m, "runtime"), jint(x, "runtime")
		return d >= -1 && d <= 1 && (r1 == 0 || r2 == 0 || r1-r2 <= 15 && r2-r1 <= 15)
	}
	if imdb != "" {
		if l, err := look("imdb:" + imdb); err == nil {
			for _, x := range l {
				if fits(x) {
					return x, true
				}
			}
		}
	}
	for _, term := range []string{fmt.Sprintf("%s %d", jstr(m, "title"), year), jstr(m, "title")} {
		l, err := look(term)
		if err != nil {
			return nil, false
		}
		for _, x := range l {
			if fits(x) {
				return x, true
			}
		}
	}
	l, err := look("tmdb:603") // a film that is always there
	return nil, err == nil && len(l) > 0 && jint(l[0], "tmdbId") == 603
}

// relink gives a film its new number; its file does not move.
func (w *Worker) relink(t *Tidy, m, same map[string]any, all []map[string]any) {
	c := w.c
	a := c.Arr("radarr")
	id := jint(m, "id")
	title := fmt.Sprintf("%s (%d)", jstr(m, "title"), jint(m, "year"))
	forget := func(files bool) error {
		return a.Req("DELETE", "movie/"+strconv.Itoa(id), url.Values{"deleteFiles": {strconv.FormatBool(files)}, "addImportExclusion": {"false"}}, nil, 0, nil)
	}
	var twin map[string]any
	for _, x := range all {
		if jint(x, "tmdbId") == jint(same, "tmdbId") {
			twin = x
		}
	}
	if twin == nil {
		body := same
		for _, k := range []string{"path", "qualityProfileId", "monitored", "minimumAvailability", "tags"} {
			body[k] = m[k]
		}
		delete(body, "id")
		body["addOptions"] = map[string]any{"searchForMovie": false}
		body["audiograft_old"] = float64(id)
		if forget(false) != nil {
			return
		}
		t.Pending = append(t.Pending, body) // written down first: nothing is forgotten if the program stops here
		c.DB.KVSet(tidyKey, *t)
		if w.addAgain(t, body) {
			t.Pending = t.Pending[:len(t.Pending)-1]
			t.Relinked++
			c.tidySay(t, "", "%s has changed number on TheMovieDB (%d -> %d): linked to it, its file is untouched", title, jint(m, "tmdbId"), jint(same, "tmdbId"))
		}
		return
	}
	// the right entry is already in Radarr
	moveHere := func() bool {
		twin["path"] = m["path"]
		if forget(false) != nil || a.Req("PUT", "movie/"+strconv.Itoa(jint(twin, "id")), url.Values{"moveFiles": {"false"}}, twin, 0, nil) != nil {
			return false
		}
		_, _ = a.Rescan(Item{App: "radarr", ArrID: jint(twin, "id")}.Arr())
		return true
	}
	switch {
	case m["hasFile"] != true:
		if forget(false) == nil {
			t.Relinked++
			c.tidySay(t, "", "%s was in Radarr twice: the entry removed from TheMovieDB, without a file, is gone", title)
		}
	case twin["hasFile"] != true:
		if moveHere() {
			t.Relinked++
			c.tidySay(t, "", "%s was in Radarr twice: its file now belongs to the right entry", title)
		}
	default: // two files of the same film
		mf, _ := m["movieFile"].(map[string]any)
		tf, _ := twin["movieFile"].(map[string]any)
		it := Item{Key: fmt.Sprintf("radarr-%d", jint(twin, "id")), App: "radarr", ArrID: jint(twin, "id"), ProfileID: jint(twin, "qualityProfileId"), Title: title}
		if x := c.DB.GetItem(it.Key); x != nil {
			if busyStatus(x.Status) {
				return
			}
			it.OrigLang = x.OrigLang
		}
		old, e1 := c.worthOf(it, c.Local(jstr(mf, "path")))
		right, e2 := c.worthOf(it, c.Local(jstr(tf, "path")))
		if e1 != nil || e2 != nil {
			return
		}
		if old.better(right) && readable(old) {
			if a.Req("DELETE", "moviefile/"+strconv.Itoa(jint(tf, "id")), nil, nil, 0, nil) != nil || !moveHere() {
				return
			}
			right, old = old, right
		} else if !readable(right) || forget(true) != nil {
			return
		}
		t.Doubles++
		t.GB += float64(old.size) / 1e9
		c.tidySay(t, "", "%s was in Radarr twice: '%s' (score %.1f) stays, '%s' (score %.1f) is deleted, %.1f GB freed", title,
			short(filepath.Base(right.path), 110), right.score, short(filepath.Base(old.path), 110), old.score, float64(old.size)/1e9)
	}
}

// addAgain adds a film under its new number, in the folder where its file already is.
func (w *Worker) addAgain(t *Tidy, body map[string]any) bool {
	c := w.c
	send := map[string]any{}
	for k, v := range body {
		if k != "audiograft_old" {
			send[k] = v
		}
	}
	var made map[string]any
	if err := c.Arr("radarr").Req("POST", "movie", nil, send, 60*time.Second, &made); err != nil || jint(made, "id") == 0 {
		c.Warn("", "Radarr did not take '%s' under its new number yet (its file is untouched; tried again later): %v", jstr(body, "title"), err)
		return false
	}
	old, now := fmt.Sprintf("radarr-%d", jint(body, "audiograft_old")), fmt.Sprintf("radarr-%d", jint(made, "id"))
	if c.DB.GetItem(old) != nil && c.DB.GetItem(now) == nil {
		c.DB.Rekey(old, now) // everything known about the film follows
		c.DB.UpdateItem(now, F{"arr_id": jint(made, "id"), "search_id": jint(made, "id")})
	}
	return true
}

func (w *Worker) tidyLoop() {
	c := w.c
	for wait := 20 * time.Minute; ; wait = time.Hour {
		select {
		case <-w.stop:
			return
		case <-time.After(wait):
		}
		cfg := c.Config()
		t := c.TidyState()
		if (!config.Bool(cfg, "clean.doubles") && !config.Bool(cfg, "clean.gone")) || Now()-t.Last < 22*3600 || w.tidyStop() || c.WaitingFor() != "" {
			continue
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					c.Warn("", "tidying the library: %v", r)
				}
			}()
			w.tidyRound(&t)
		}()
	}
}

func (w *Worker) tidyRound(t *Tidy) {
	c := w.c
	cfg := c.Config()
	if config.Bool(cfg, "clean.gone") && config.Bool(cfg, "radarr.enabled") {
		w.tidyGone(t)
	}
	if config.Bool(cfg, "clean.doubles") {
		w.tidyDoubles(t)
	}
	t.Last = Now()
	c.DB.KVSet(tidyKey, *t)
}

// TidyText is its part of the journal.
func (c *Ctx) TidyText() string {
	t := c.TidyState()
	if t.Last == 0 {
		return "TIDYING: nothing done yet\n"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "TIDYING: last round %.1f h ago; since the beginning: %d second files deleted, %.1f GB freed, %d films linked to their new number, %d gone for good; %d removed from TheMovieDB being watched, %d waiting to be added again\n",
		(Now()-t.Last)/3600, t.Doubles, t.GB, t.Relinked, t.Gone, len(t.Seen), len(t.Pending))
	for _, l := range t.Lines[max(0, len(t.Lines)-40):] {
		b.WriteString("  " + l.Text + "\n")
	}
	return b.String()
}
