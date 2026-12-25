//go:build cgo

package engine

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/flipou83/audiograft/internal/config"
)

// The comparison between the disk and what Radarr and Sonarr believe, once a day or when asked. Four differences:
//
//	lost      they have a file in their list, it is no longer on the disk
//	unseen    the file is on the disk, in the folder of a film or a series they know, and they say it is missing
//	changed   the file has another size than the one they remember
//	unknown   a folder of the library belongs to no film and no series they know
//
// The first three are put right by making them read the folder again; what they still do not see the day after is
// imported by hand, when its name is the right one. An unknown folder is recognised by the number in its name
// ({tmdb-603}, [tvdbid-81189]) or by its title and its year, then added where it is. Nothing is deleted, nothing is
// moved, nothing is downloaded. A disk that is not there is noticed first: nothing is said of it.

const (
	compareKey  = "compare"
	compareAsks = 120 // folders read again per round
	compareAdds = 40  // folders added per round
	compareList = 60
)

// Compare is the result, for the page and the journal.
type Compare struct {
	Last  float64                `json:"last"`
	Apps  map[string]*Difference `json:"apps"`
	Fixed int                    `json:"fixed"` // differences that disappeared
	Added int                    `json:"added"`
	Lines []TidyLine             `json:"lines"`
	Tried map[string]float64     `json:"tried"` // what was already read again, since when
}

// Difference is what one application and the disk do not agree on.
type Difference struct {
	Files   int      `json:"files"` // compared
	Lost    []string `json:"lost"`
	Unseen  []string `json:"unseen"`
	Changed []string `json:"changed"`
	Unknown []string `json:"unknown"` // folders that could not be recognised
	Double  []string `json:"double"`  // folders of a film that has a file elsewhere
	Away    []string `json:"away"`    // root folders that cannot be read
	N       [5]int   `json:"n"`       // the full counts, in that order
}

// CompareState reads it.
func (c *Ctx) CompareState() (s Compare) {
	c.DB.KVGet(compareKey, &s)
	if s.Apps == nil {
		s.Apps = map[string]*Difference{}
	}
	if s.Tried == nil {
		s.Tried = map[string]float64{}
	}
	return s
}

type compareRun struct {
	w     *Worker
	s     *Compare
	d     *Difference
	app   string
	asked int
	added int
	now   map[string]bool // differences seen this time
}

func (r *compareRun) say(format string, a ...any) {
	t := fmt.Sprintf(format, a...)
	r.w.c.Logf("", "%s", t)
	r.s.Lines = append(r.s.Lines, TidyLine{Now(), t})
	r.s.Lines = r.s.Lines[max(0, len(r.s.Lines)-80):]
}

func note(l *[]string, n *int, s string) {
	*n++
	if len(*l) < compareList {
		*l = append(*l, s)
	}
}

// again asks for a folder to be read again, once per difference; true = it was asked a day ago or more already.
func (r *compareRun) again(what string, item Item) (tried bool) {
	key := r.app + "|" + what
	r.now[key] = true
	at := r.s.Tried[key]
	if at > 0 {
		return Now()-at > 12*3600
	}
	if r.asked >= compareAsks {
		return false
	}
	r.asked++
	if _, err := r.w.c.Arr(r.app).Rescan(item.Arr()); err == nil {
		r.s.Tried[key] = Now()
	}
	return false
}

// roots are the root folders, as {what the application calls it: where it is here}. One that is not there, or is empty
// although files are expected, is left out and said.
func (r *compareRun) roots(expected []string) (map[string]string, error) {
	c := r.w.c
	var l []map[string]any
	if err := c.Arr(r.app).Req("GET", "rootfolder", nil, nil, 60*time.Second, &l); err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, x := range l {
		p := strings.TrimRight(jstr(x, "path"), "/")
		loc := filepath.Clean(c.Local(p))
		ents, err := os.ReadDir(loc)
		wait := slices.ContainsFunc(expected, func(e string) bool { return inside(e, p) })
		if err != nil || len(ents) == 0 && wait {
			r.d.Away = append(r.d.Away, p)
			continue
		}
		out[p] = loc
	}
	return out, nil
}

func (r *compareRun) reachable(p string, roots map[string]string) bool {
	for root := range roots {
		if inside(p, root) {
			return true
		}
	}
	return false
}

var (
	reTmdbID   = regexp.MustCompile(`(?i)[\[{(]tmdb(?:id)?[-=](\d+)[\]})]`)
	reTvdbID   = regexp.MustCompile(`(?i)[\[{(]tvdb(?:id)?[-=](\d+)[\]})]`)
	reNameYear = regexp.MustCompile(`^(.+?)[ ._]*[\[({]?((?:19|20)\d{2})[\])}]?(?:$|[ ._\[({-])`)
)

// foldersOf lists the folders of a root that belong to nobody.
func foldersOf(root, loc string, known map[string]bool) (out []string) {
	above := map[string]bool{} // every folder that holds a known one
	for k := range known {
		for d := filepath.Dir(k); len(d) > 1 && !above[d]; d = filepath.Dir(d) {
			above[d] = true
		}
	}
	ents, _ := os.ReadDir(loc)
	for _, e := range ents {
		p := root + "/" + e.Name()
		if !e.IsDir() || known[strings.ToLower(p)] || reExtraDir.MatchString(e.Name()) || strings.HasPrefix(e.Name(), ".") || strings.HasPrefix(e.Name(), "_audiograft") {
			continue
		}
		// a folder that only holds folders of films ("Collection/Film (2020)") belongs to them
		if above[strings.ToLower(p)] {
			continue
		}
		out = append(out, p)
	}
	return out
}

// recognise finds which film or series a folder holds. sure = the search answers.
func (r *compareRun) recognise(name string) (found map[string]any, sure bool) {
	path, id := "movie/lookup", reTmdbID
	field, prefix := "tmdbId", "tmdb:"
	if r.app == "sonarr" {
		path, id, field, prefix = "series/lookup", reTvdbID, "tvdbId", "tvdb:"
	}
	look := func(term string) (l []map[string]any, err error) {
		err = r.w.c.Arr(r.app).Req("GET", path, url.Values{"term": {term}}, nil, 60*time.Second, &l)
		return l, err
	}
	if m := id.FindStringSubmatch(name); m != nil {
		l, err := look(prefix + m[1])
		if err != nil {
			return nil, false
		}
		for _, x := range l {
			if strconv.Itoa(jint(x, field)) == m[1] {
				return x, true
			}
		}
		return nil, true
	}
	title, year := name, 0
	if m := reNameYear.FindStringSubmatch(name); m != nil {
		title = m[1]
		year, _ = strconv.Atoi(m[2])
	} else if r.app == "radarr" {
		return nil, true // a film without a year could be another one
	}
	l, err := look(strings.TrimSpace(newsName(title) + " " + map[bool]string{true: strconv.Itoa(year), false: ""}[year > 0]))
	if err != nil {
		return nil, false
	}
	var fits []map[string]any
	for _, x := range l {
		if titlesOf(x)[nameKey(title)] && (year == 0 || jint(x, "year") == year) && jint(x, field) != 0 {
			fits = append(fits, x)
		}
	}
	if len(fits) == 1 { // two films of the same name and year: nobody can choose
		return fits[0], true
	}
	return nil, true
}

// habit is the value the greatest number of them have.
func habit(l []map[string]any, field string) (best any) {
	n := map[string]int{}
	for _, x := range l {
		k := fmt.Sprint(x[field])
		if n[k]++; best == nil || n[k] > n[fmt.Sprint(best)] {
			best = x[field]
		}
	}
	return best
}

func (r *compareRun) add(folder string, x map[string]any, all []map[string]any) bool {
	if r.added >= compareAdds {
		return false
	}
	var here []map[string]any // the habits of this root folder: its profile, watched or not
	for _, o := range all {
		if inside(jstr(o, "path"), filepath.Dir(folder)) {
			here = append(here, o)
		}
	}
	if len(here) == 0 {
		here = all
	}
	if len(here) == 0 {
		return false
	}
	x["path"], x["qualityProfileId"], x["monitored"] = folder, habit(here, "qualityProfileId"), habit(here, "monitored")
	delete(x, "id")
	path := "movie"
	if r.app == "sonarr" {
		path = "series"
		x["seasonFolder"], x["seriesType"] = habit(here, "seasonFolder"), or(jstr(x, "seriesType"), "standard")
		x["addOptions"] = map[string]any{"monitor": "existing", "searchForMissingEpisodes": false, "searchForCutoffUnmetEpisodes": false}
	} else {
		x["minimumAvailability"] = habit(here, "minimumAvailability")
		x["addOptions"] = map[string]any{"searchForMovie": false}
	}
	var made map[string]any
	if r.w.c.Arr(r.app).Req("POST", path, nil, x, 90*time.Second, &made) != nil || jint(made, "id") == 0 {
		return false
	}
	r.added++
	r.s.Added++
	r.say("%s did not know '%s': added where it is, as %s (%d)", capital(r.app), short(filepath.Base(folder), 110), jstr(x, "title"), jint(x, "year"))
	return true
}

func (r *compareRun) unknownFolders(roots map[string]string, known map[string]bool, byID map[int]map[string]any, all []map[string]any) {
	field := map[string]string{"radarr": "tmdbId", "sonarr": "tvdbId"}[r.app]
	mine := map[string]bool{} // the real folders of the films and series both applications know
	for _, it := range r.w.c.DB.ListItems() {
		d := filepath.Dir(r.w.c.Local(it.Path))
		if it.App == "sonarr" && reSeasonDir.MatchString(filepath.Base(d)) {
			d = filepath.Dir(d)
		}
		mine[d] = true
	}
	var done []os.FileInfo
	for _, root := range sortedKeys(roots) {
		fi, err := os.Stat(roots[root])
		if err != nil || slices.ContainsFunc(done, func(x os.FileInfo) bool { return os.SameFile(x, fi) }) {
			continue // the same folder under another name: already looked at
		}
		done = append(done, fi)
		for _, folder := range foldersOf(root, roots[root], known) {
			if r.w.stopped() {
				return
			}
			loc := roots[root] + strings.TrimPrefix(folder, root)
			if mine[loc] || !holdsVideo(loc) || r.app == "radarr" && holdsEpisodes(loc) {
				continue // a series is no film: Sonarr looks at it in its turn
			}
			x, sure := r.recognise(filepath.Base(folder))
			switch {
			case !sure:
				return // the search does not answer: another day
			case x == nil:
				note(&r.d.Unknown, &r.d.N[3], folder)
			case byID[jint(x, field)] == nil:
				if !r.add(folder, x, all) {
					note(&r.d.Unknown, &r.d.N[3], folder)
				}
			default:
				own := byID[jint(x, field)]
				if r.app == "radarr" && own["hasFile"] != true && !exists(r.w.c.Local(jstr(own, "path"))) {
					own["path"] = folder // its folder had another name
					if r.w.c.Arr(r.app).Req("PUT", "movie/"+strconv.Itoa(jint(own, "id")), url.Values{"moveFiles": {"false"}}, own, 60*time.Second, nil) == nil {
						_, _ = r.w.c.Arr(r.app).Rescan(Item{App: r.app, ArrID: jint(own, "id")}.Arr())
						r.s.Fixed++
						r.say("%s was looking for %s in a folder that no longer exists: it now looks in '%s'", capital(r.app), jstr(own, "title"), short(filepath.Base(folder), 110))
						continue
					}
				}
				note(&r.d.Double, &r.d.N[4], folder)
			}
		}
	}
}

var reSeasonDir = regexp.MustCompile(`(?i)^(season|saison|specials?|s)[ ._-]*\d*$`)

// holdsEpisodes: at least one video in there says which episode it is.
func holdsEpisodes(dir string) bool {
	found := false
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && slices.Contains(MuxExt, strings.ToLower(filepath.Ext(p))) && episodesIn(d.Name()) != "" {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

func sortedKeys(m map[string]string) (out []string) {
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// holdsVideo: a film or an episode somewhere inside.
func holdsVideo(dir string) bool {
	found := false
	_ = filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if found {
			return filepath.SkipAll
		}
		if fi.IsDir() {
			if p != dir && reExtraDir.MatchString(fi.Name()) && !strings.EqualFold(fi.Name(), "specials") {
				return filepath.SkipDir
			}
			return nil
		}
		found = fi.Size() >= tidyMinBytes && slices.Contains(MuxExt, strings.ToLower(filepath.Ext(p)))
		return nil
	})
	return found
}

func (r *compareRun) radarr() error {
	c := r.w.c
	var all []map[string]any
	if err := c.Arr("radarr").Req("GET", "movie", nil, nil, 180*time.Second, &all); err != nil {
		return err
	}
	var expected []string
	known, byID := map[string]bool{}, map[int]map[string]any{}
	for _, m := range all {
		known[strings.ToLower(strings.TrimRight(jstr(m, "path"), "/"))] = true
		byID[jint(m, "tmdbId")] = m
		if m["hasFile"] == true {
			expected = append(expected, jstr(m, "path"))
		}
	}
	roots, err := r.roots(expected)
	if err != nil {
		return err
	}
	for _, m := range all {
		if r.w.stopped() {
			return nil
		}
		dir := jstr(m, "path")
		if !r.reachable(dir, roots) {
			continue
		}
		item := Item{App: "radarr", ArrID: jint(m, "id")}
		title := fmt.Sprintf("%s (%d)", jstr(m, "title"), jint(m, "year"))
		mf, _ := m["movieFile"].(map[string]any)
		if m["hasFile"] == true && mf != nil {
			r.d.Files++
			p := or(jstr(mf, "path"), dir+"/"+jstr(mf, "relativePath"))
			fi, err := os.Stat(c.Local(p))
			if r.busy(fmt.Sprintf("radarr-%d", item.ArrID)) {
				continue
			}
			switch {
			case os.IsNotExist(err):
				note(&r.d.Lost, &r.d.N[0], title)
				r.again("lost|"+p, item)
			case err == nil && fi.Size() != int64(toF(mf["size"])):
				note(&r.d.Changed, &r.d.N[2], title)
				r.again("size|"+p+strconv.FormatInt(fi.Size(), 10), item)
			}
			continue
		}
		if l := filmsIn(c.Local(dir)); len(l) > 0 {
			note(&r.d.Unseen, &r.d.N[1], title)
			if r.again("unseen|"+dir, item) && len(l) == 1 {
				r.byHand(dir, l[0], m, nil)
			}
		}
	}
	r.unknownFolders(roots, known, byID, all)
	return nil
}

func (r *compareRun) busy(key string) bool {
	it := r.w.c.DB.GetItem(key)
	return it != nil && busyStatus(it.Status)
}

func (r *compareRun) sonarr() error {
	c := r.w.c
	a := c.Arr("sonarr")
	var all []map[string]any
	if err := a.Req("GET", "series", nil, nil, 180*time.Second, &all); err != nil {
		return err
	}
	var expected []string
	known, byID := map[string]bool{}, map[int]map[string]any{}
	for _, m := range all {
		known[strings.ToLower(strings.TrimRight(jstr(m, "path"), "/"))] = true
		byID[jint(m, "tvdbId")] = m
		if st, ok := m["statistics"].(map[string]any); ok && toF(st["episodeFileCount"]) > 0 {
			expected = append(expected, jstr(m, "path"))
		}
	}
	roots, err := r.roots(expected)
	if err != nil {
		return err
	}
	for _, m := range all {
		if r.w.stopped() {
			return nil
		}
		dir := jstr(m, "path")
		if !r.reachable(dir, roots) || !exists(c.Local(dir)) {
			continue
		}
		id := jint(m, "id")
		item := Item{App: "sonarr", SeriesID: id}
		var files, eps []map[string]any
		q := url.Values{"seriesId": {strconv.Itoa(id)}}
		if err := a.Req("GET", "episodefile", q, nil, 60*time.Second, &files); err != nil {
			return err
		}
		if err := a.Req("GET", "episode", q, nil, 60*time.Second, &eps); err != nil {
			return err
		}
		have := map[string]bool{}
		for _, f := range files {
			r.d.Files++
			p := jstr(f, "path")
			loc := c.Local(p)
			have[loc] = true
			fi, err := os.Stat(loc)
			if r.busy(fmt.Sprintf("sonarr-%d", jint(f, "id"))) {
				continue
			}
			name := jstr(m, "title") + ": " + short(filepath.Base(p), 90)
			switch {
			case os.IsNotExist(err):
				note(&r.d.Lost, &r.d.N[0], name)
				r.again("lost|"+p, item)
			case err == nil && fi.Size() != int64(toF(f["size"])):
				note(&r.d.Changed, &r.d.N[2], name)
				r.again("size|"+p+strconv.FormatInt(fi.Size(), 10), item)
			}
		}
		missing := map[string]map[string]any{} // the episodes without a file
		for _, e := range eps {
			if e["hasFile"] != true {
				missing[fmt.Sprintf("%d:%d,", jint(e, "seasonNumber"), jint(e, "episodeNumber"))] = e
			}
		}
		dirs := []string{c.Local(dir)}
		ents, _ := os.ReadDir(c.Local(dir))
		for _, e := range ents {
			if e.IsDir() && (!reExtraDir.MatchString(e.Name()) || strings.EqualFold(e.Name(), "specials")) {
				dirs = append(dirs, filepath.Join(c.Local(dir), e.Name()))
			}
		}
		for _, d := range dirs {
			for _, f := range filmsIn(d) {
				stem := strings.TrimSuffix(filepath.Base(f), filepath.Ext(f))
				e := missing[episodesIn(stem)]
				if have[f] || e == nil {
					continue
				}
				note(&r.d.Unseen, &r.d.N[1], jstr(m, "title")+": "+short(filepath.Base(f), 90))
				if r.again("unseen|"+f, item) {
					r.byHand(dir+strings.TrimPrefix(d, c.Local(dir)), f, m, e)
				}
			}
		}
	}
	r.unknownFolders(roots, known, byID, all)
	return nil
}

// byHand imports, where it is, a file that the application still does not see after reading its folder again.
func (r *compareRun) byHand(arrDir, local string, owner, episode map[string]any) {
	if r.asked >= compareAsks {
		return
	}
	r.asked++
	a := r.w.c.Arr(r.app)
	q := url.Values{"folder": {arrDir}, "filterExistingFiles": {"true"}}
	if r.app == "radarr" {
		q.Set("movieId", strconv.Itoa(jint(owner, "id")))
	} else {
		q.Set("seriesId", strconv.Itoa(jint(owner, "id")))
	}
	var l []map[string]any
	if a.Req("GET", "manualimport", q, nil, 180*time.Second, &l) != nil {
		return
	}
	stem := strings.TrimSuffix(filepath.Base(local), filepath.Ext(local))
	for _, f := range l {
		if filepath.Base(jstr(f, "path")) != filepath.Base(local) || nameSays(r.app, owner, stem) == -1 {
			continue
		}
		one := map[string]any{"path": f["path"], "folderName": f["folderName"], "quality": f["quality"], "languages": f["languages"], "releaseGroup": f["releaseGroup"], "indexerFlags": f["indexerFlags"]}
		if r.app == "radarr" {
			one["movieId"] = jint(owner, "id")
		} else {
			one["seriesId"], one["episodeIds"], one["releaseType"] = jint(owner, "id"), []int{jint(episode, "id")}, f["releaseType"]
		}
		// the list says "Unknown" of a file of the library: imported so, it would be the worst of all, and soon replaced
		if r.w.c.secondLook(r.app, one, f) == nil {
			return
		}
		if a.Req("POST", "command", nil, map[string]any{"name": "ManualImport", "importMode": "auto", "files": []any{one}}, 0, nil) == nil {
			r.say("%s did not see '%s' although it is in its folder: imported by hand", capital(r.app), short(filepath.Base(local), 110))
		}
		return
	}
}

func (w *Worker) compareRound() {
	c := w.c
	cfg := c.Config()
	s := c.CompareState()
	complete := true
	seen := map[string]bool{}
	for _, app := range []string{"radarr", "sonarr"} {
		if !config.Bool(cfg, app+".enabled") {
			delete(s.Apps, app)
			continue
		}
		r := &compareRun{w: w, s: &s, d: &Difference{}, app: app, now: seen}
		f := r.radarr
		if app == "sonarr" {
			f = r.sonarr
		}
		if err := f(); err != nil || w.stopped() || len(r.d.Away) > 0 {
			complete = false
		}
		if r.d.Files > 0 || len(r.d.Away) > 0 {
			s.Apps[app] = r.d
		}
	}
	if complete {
		for k := range s.Tried {
			if !seen[k] {
				delete(s.Tried, k)
				s.Fixed++
			}
		}
	}
	s.Last = Now()
	c.DB.KVSet(compareKey, s)
}

func (w *Worker) compareLoop() {
	c := w.c
	for wait := 12 * time.Minute; ; {
		select {
		case <-w.stop:
			return
		case <-w.compareNow:
		case <-time.After(wait):
			if config.At(c.Config(), "compare.on") == false || w.Draining() || w.scanPending() || Now()-c.CompareState().Last < 22*3600 {
				wait = time.Hour
				continue
			}
		}
		wait = time.Hour
		func() {
			defer func() {
				if r := recover(); r != nil {
					c.Warn("", "comparison of the disk with Radarr/Sonarr: %v", r)
				}
			}()
			w.compareRound()
		}()
	}
}

// CompareNow asks for a comparison at once.
func (w *Worker) CompareNow() {
	select {
	case w.compareNow <- struct{}{}:
	default:
	}
}

// CompareText is its part of the journal.
func (c *Ctx) CompareText() string {
	s := c.CompareState()
	if s.Last == 0 {
		return "DISK AND RADARR/SONARR: not compared yet\n"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "DISK AND RADARR/SONARR: compared %.1f h ago; since the beginning: %d differences put right, %d folders added\n", (Now()-s.Last)/3600, s.Fixed, s.Added)
	for _, app := range []string{"radarr", "sonarr"} {
		d := s.Apps[app]
		if d == nil {
			continue
		}
		fmt.Fprintf(&b, "  %s: %d files compared; %d no longer on the disk, %d on the disk but not seen, %d of another size, %d folders not recognised, %d folders of a film that has a file elsewhere\n", app, d.Files, d.N[0], d.N[1], d.N[2], d.N[3], d.N[4])
		if len(d.Away) > 0 {
			fmt.Fprintf(&b, "    cannot be read: %s\n", strings.Join(d.Away, ", "))
		}
		for i, l := range [][]string{d.Lost, d.Unseen, d.Changed, d.Unknown, d.Double} {
			for _, x := range l[:min(12, len(l))] {
				fmt.Fprintf(&b, "    %s: %s\n", []string{"lost", "unseen", "changed", "unknown", "double"}[i], x)
			}
		}
	}
	for _, l := range s.Lines[max(0, len(s.Lines)-15):] {
		b.WriteString("  " + l.Text + "\n")
	}
	return b.String()
}
