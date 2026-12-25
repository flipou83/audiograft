//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"
	"sync"
	"time"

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

func (c *Ctx) hasSeed(key string) bool {
	c.news.mu.Lock()
	defer c.news.mu.Unlock()
	return len(c.news.seed[key]) > 0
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
			c.newsForget(l) // stopped on the way: they are read again at the next round
			continue
		}
		better, judged := w.newsOne(key, l)
		if better {
			st.Good++
		}
		if !judged {
			c.newsForget(l)
		}
	}
	c.DB.KVSet(newsStatKey, st)
}

// newsForget: these announcements could not be judged now.
func (c *Ctx) newsForget(l []Rel) {
	c.news.mu.Lock()
	defer c.news.mu.Unlock()
	for _, r := range l {
		delete(c.news.seen, r.Indexer+"|"+r.GUID)
	}
}

// newsOne judges the versions just announced for one file. better = it will be improved; judged = false when nothing
// could be said now (the file is busy, a program is away).
func (w *Worker) newsOne(key string, found []Rel) (better, judged bool) {
	c := w.c
	it := c.DB.GetItem(key)
	if it == nil || !newsFor(*it) {
		return false, true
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
		return false, true
	}
	free := w.hold(key)
	if free == nil {
		return false, false
	}
	defer free()

	put := func() { // exactly as it was
		c.DB.UpdateItem(key, F{"status": it.Status, "note": it.Note, "step": it.Step, "progress": it.Progress, "checked": it.Checked, "available": it.Available,
			"decision": it.Decision, "last_names": it.LastNames})
	}
	fresh = c.matchResults(key, *it, fresh, true) // Radarr/Sonarr say whether it is really this film, and what it is worth
	stopped := c.takeStopped(key)
	if len(fresh) == 0 {
		return false, stopped == nil
	}
	c.news.mu.Lock()
	if c.news.seed == nil {
		c.news.seed = map[string][]Rel{}
	}
	c.news.seed[key] = append(fresh, old...)
	c.news.mu.Unlock()
	var ready *Prepared
	func() {
		defer func() {
			if r := recover(); r != nil && !IsCancelled(r) {
				c.Warn(key, "news of the indexers: %v", r)
			}
		}()
		ready, _ = c.PrepareItem(key).(*Prepared)
	}()
	c.takeSeed(key)
	c.clearCancel(key)
	if ready == nil {
		put()
		return false, true
	}
	c.Logf(key, "A version just announced improves this file: '%s' (%s)", short(fresh[0].Title, 90), fresh[0].Indexer)
	c.DB.AddHistory(key, "announced", short(fresh[0].Title, 200))
	c.RunGuarded(key, func(string) error { return ready })
	w.SetPinned(append([]string{key}, w.Pinned()...))
	return true, true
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
