//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
)

// The news of the indexers (their RSS). A finished file is only looked at again after weeks: when a version that would
// improve it is announced, it is noticed within the hour. Each indexer is asked one question, whatever the size of the
// library: "what is new?". A title of the library is recognised by its name, Radarr/Sonarr confirm it, then the planner
// judges the new version with those already known for this file, by their names. Nothing better: the file stays exactly
// as it was. Something better: it goes at the head of the line and follows the ordinary path, with all its checks.

type newsBoard struct {
	mu   sync.Mutex
	seed map[string][]Rel // file -> the versions to judge without a search
	seen map[string]bool  // versions already read, by indexer and number
}

// NewsStat counts it, for the journal and the page.
type NewsStat struct {
	Rounds int     `json:"rounds"`
	Read   int     `json:"read"`  // versions announced
	Mine   int     `json:"mine"`  // about a finished file
	Good   int     `json:"good"`  // that improve it
	Asked  int     `json:"asked"` // indexers asked at the last round
	Last   float64 `json:"last"`
}

const newsStatKey = "news_stat"

// NewsState is what the page shows.
func (c *Ctx) NewsState() (s NewsStat) { c.DB.KVGet(newsStatKey, &s); return s }

func (c *Ctx) takeSeed(key string) []Rel {
	c.news.mu.Lock()
	defer c.news.mu.Unlock()
	l := c.news.seed[key]
	delete(c.news.seed, key)
	return l
}

var (
	reItemYear  = regexp.MustCompile(`^(.*?)\s*\((\d{4})\)$`)
	reItemEp    = regexp.MustCompile(`^(.*?)\s+(S\d+E\d+)$`)
	reNewsYear  = regexp.MustCompile(`(?:19|20)\d{2}`)
	reNewsEp    = regexp.MustCompile(`(?i)^(.+?)[ ._\-\[(]+(S\d{1,3}E\d{1,4})(?:[^0-9]|$)`)
	reTrailYear = regexp.MustCompile(` (?:19|20)\d{2}$`)
)

// newsName keeps the letters and the digits, one space between the words: "Spider-Man: No Way Home" = "spider.man.no.way.home".
func newsName(s string) string {
	var b strings.Builder
	gap := false
	for _, r := range strings.ToLower(strings.NewReplacer("'", "", "’", "", "&", " and ").Replace(s)) {
		if r = plainLetter(r); unicode.IsLetter(r) || unicode.IsDigit(r) {
			if gap && b.Len() > 0 {
				b.WriteByte(' ')
			}
			b.WriteRune(r)
			gap = false
		} else {
			gap = true
		}
	}
	return b.String()
}

func plainLetter(r rune) rune {
	const from, to = "àâäáãåçéèêëíìîïñóòôöõúùûüýÿ", "aaaaaaceeeeiiiinooooouuuuyy"
	i := 0
	for _, f := range from {
		if f == r {
			return rune(to[i])
		}
		i++
	}
	return r
}

func epKey(ep string) string {
	var s, e int
	_, _ = fmt.Sscanf(strings.ToUpper(ep), "S%dE%d", &s, &e)
	return fmt.Sprintf("|s%de%d", s, e)
}

// newsKeysOf are the ways a file of the library may be announced; newsKeysIn those a name may be about.
func newsKeysOf(it Item) []string {
	if it.App == "sonarr" {
		m := reItemEp.FindStringSubmatch(it.Title)
		if m == nil {
			return nil
		}
		n := newsName(m[1])
		out := []string{n + epKey(m[2])}
		if short := reTrailYear.ReplaceAllString(n, ""); short != n {
			out = append(out, short+epKey(m[2]))
		}
		return out
	}
	if m := reItemYear.FindStringSubmatch(it.Title); m != nil {
		return []string{newsName(m[1]) + "|" + m[2]}
	}
	return nil
}

func newsKeysIn(title string) (out []string) {
	if m := reNewsEp.FindStringSubmatch(title); m != nil {
		n := newsName(m[1])
		out = append(out, n+epKey(m[2]))
		if short := reTrailYear.ReplaceAllString(n, ""); short != n {
			out = append(out, short+epKey(m[2]))
		}
		return out
	}
	digit := func(i int) bool { return i >= 0 && i < len(title) && title[i] >= '0' && title[i] <= '9' }
	for _, m := range reNewsYear.FindAllStringIndex(title, -1) { // a title may hold a year of its own ("Blade Runner 2049")
		if digit(m[0]-1) || digit(m[1]) || strings.HasPrefix(title[m[1]:], "p") {
			continue
		}
		if n := newsName(title[:m[0]]); n != "" {
			out = append(out, n+"|"+title[m[0]:m[1]])
		}
	}
	return out
}

// newsFor says whether a file can be improved by a version just announced: it was already treated, and nothing holds it.
func newsFor(it Item) bool {
	switch it.Status {
	case "done", "up_to_date", "no_source", "failed":
		return true
	}
	return false
}

// askNews reads what each indexer has just announced.
func (c *Ctx) askNews() (out []Rel, asked int, err error) {
	x := c.indexers()
	l, err := x.List()
	if err != nil {
		return nil, 0, awayOr("Prowlarr", err)
	}
	noRSS := map[int]bool{}
	if x.P != nil {
		if noRSS, err = x.P.NoRSS(); err != nil {
			return nil, 0, awayOr("Prowlarr", err)
		}
	}
	can := map[string]bool{}
	for _, app := range []string{"radarr", "sonarr"} {
		if config.Bool(c.Config(), app+".enabled") {
			for _, p := range c.protocols(Item{App: app}) {
				can[p] = true
			}
		}
	}
	var ask []clients.Indexer
	for _, i := range l {
		if noRSS[i.ID] || !(i.Movies || i.TV) || (i.Proto != "" && !can[i.Proto]) {
			continue
		}
		ask = append(ask, i)
	}
	if len(ask) == 0 {
		return nil, 0, nil
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for _, i := range c.usableIndexers("", "", ask) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			res, err := x.Latest(i.ID, 100, 40*time.Second)
			if err != nil {
				return // the ordinary searches keep the count of its failures
			}
			mu.Lock()
			defer mu.Unlock()
			asked++
			for _, r := range res {
				out = append(out, relFromProwlarr(r))
			}
		}()
	}
	wg.Wait()
	return out, asked, nil
}

// newsMatches keeps the versions never read before that are about a finished file.
func (c *Ctx) newsMatches(rels []Rel) map[string][]Rel {
	index := map[string][]string{}
	for _, it := range c.DB.ListItems() {
		if newsFor(it) {
			for _, k := range newsKeysOf(it) {
				index[k] = append(index[k], it.Key)
			}
		}
	}
	c.news.mu.Lock()
	defer c.news.mu.Unlock()
	if c.news.seen == nil || len(c.news.seen) > 200000 {
		c.news.seen = map[string]bool{}
	}
	out := map[string][]Rel{}
	for _, r := range rels {
		id := r.Indexer + "|" + r.GUID
		if c.news.seen[id] {
			continue
		}
		c.news.seen[id] = true
		done := map[string]bool{}
		for _, k := range newsKeysIn(r.Title) {
			for _, key := range index[k] {
				if !done[key] {
					done[key] = true
					out[key] = append(out[key], r)
				}
			}
		}
	}
	return out
}

func (w *Worker) newsLoop() {
	wait := 10 * time.Minute // after a start: the work that was interrupted comes first
	for {
		select {
		case <-w.stop:
			return
		case <-time.After(wait):
		}
		mins := config.Int(w.c.Config(), "search.news_minutes")
		if mins == 0 {
			mins = 30
		}
		wait = time.Duration(max(15, mins)) * time.Minute
		func() {
			defer func() {
				if r := recover(); r != nil {
					w.c.Warn("", "news of the indexers: %v", r)
				}
			}()
			if w.newsAllowed() {
				w.newsRound()
			}
		}()
	}
}

func (w *Worker) newsAllowed() bool {
	c := w.c
	cfg := c.Config()
	d := c.Disk()
	return config.At(cfg, "search.news") != false && UsesProwlarr(cfg) && config.Bool(cfg, "auto_search") && config.Bool(cfg, "search_confirmed") &&
		!w.Paused() && !w.Draining() && !w.scanPending() && c.PreflightView().State == "ok" && c.WaitingFor() == "" && (d == nil || !d.Low)
}

func (w *Worker) newsRound() {
	c := w.c
	rels, asked, err := c.askNews()
	if err != nil || asked == 0 {
		return // Prowlarr is away, or no indexer may be read that way: the ordinary searches go on
	}
	mine := c.newsMatches(rels)
	st := c.NewsState()
	st.Rounds, st.Read, st.Mine, st.Asked, st.Last = st.Rounds+1, st.Read+len(rels), st.Mine+len(mine), asked, Now()
	for key, l := range mine {
		if !w.newsAllowed() {
			break
		}
		if w.newsOne(key, l) {
			st.Good++
		}
	}
	c.DB.KVSet(newsStatKey, st)
}

// newsOne judges the versions just announced for one file; true = it will be improved.
func (w *Worker) newsOne(key string, found []Rel) bool {
	c := w.c
	it := c.DB.GetItem(key)
	if it == nil || !newsFor(*it) {
		return false
	}
	known := map[string]bool{}
	var old []Rel
	for _, r := range c.DB.ListReleases(key) {
		known[newsName(r.Title)] = true
		var x Rel
		if json.Unmarshal([]byte(r.Raw), &x) == nil && x.GUID != "" {
			old = append(old, x)
		}
	}
	var fresh []Rel
	for _, r := range found {
		if n := newsName(r.Title); !known[n] && !Blocked(c.Config(), r.Protocol) {
			known[n] = true
			fresh = append(fresh, r)
		}
	}
	if len(fresh) == 0 {
		return false
	}
	t := tag{"prepare", key} // nobody else takes this file in the meantime
	w.mu.Lock()
	if w.queued[t] || w.running[t] || w.queued[tag{"process", key}] || w.running[tag{"process", key}] || w.queued[tag{"finalize", key}] || w.running[tag{"finalize", key}] {
		w.mu.Unlock()
		return false
	}
	w.running[t] = true
	w.mu.Unlock()
	defer func() { w.mu.Lock(); delete(w.running, t); w.mu.Unlock() }()

	put := func() { // exactly as it was
		c.DB.UpdateItem(key, F{"status": it.Status, "note": it.Note, "step": it.Step, "progress": it.Progress, "checked": it.Checked, "available": it.Available,
			"decision": it.Decision, "last_names": it.LastNames})
	}
	fresh = c.matchResults(key, *it, fresh, true) // Radarr/Sonarr say whether it is really this film, and what it is worth
	c.takeStopped(key)
	if len(fresh) == 0 {
		return false
	}
	c.news.mu.Lock()
	if c.news.seed == nil {
		c.news.seed = map[string][]Rel{}
	}
	c.news.seed[key] = append(fresh, old...)
	c.news.mu.Unlock()
	var better *Prepared
	func() {
		defer func() {
			if r := recover(); r != nil && !IsCancelled(r) {
				c.Warn(key, "news of the indexers: %v", r)
			}
		}()
		better, _ = c.PrepareItem(key).(*Prepared)
	}()
	c.takeSeed(key)
	c.clearCancel(key)
	if better == nil {
		put()
		return false
	}
	c.Logf(key, "A version just announced improves this file: '%s' (%s)", short(fresh[0].Title, 90), fresh[0].Indexer)
	c.DB.AddHistory(key, "announced", short(fresh[0].Title, 200))
	c.RunGuarded(key, func(string) error { return better })
	w.SetPinned(append([]string{key}, w.Pinned()...))
	return true
}

// NewsText is the line of the journal.
func (c *Ctx) NewsText() string {
	s := c.NewsState()
	if s.Rounds == 0 {
		return "NEWS OF THE INDEXERS (RSS): not read yet\n"
	}
	return fmt.Sprintf("NEWS OF THE INDEXERS (RSS): %d rounds, the last %.0f min ago with %d indexers; %d versions read, %d times about a finished file, %d improvements\n",
		s.Rounds, (Now()-s.Last)/60, s.Asked, s.Read, s.Mine, s.Good)
}
