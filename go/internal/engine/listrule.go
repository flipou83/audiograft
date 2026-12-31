//go:build cgo

package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/flipou83/audiograft/internal/arr"
	"github.com/flipou83/audiograft/internal/config"
)

// The lists of one's own: from one or several lists, only the titles that pass (rating of the public and of the critics,
// years, genres), sorted, no more than so many. The page shows every title and the room they would take before anything
// is added. What is kept becomes one list in Radarr or Sonarr, handed over by Audiograft: it stays alive, and a new title
// that passes enters by itself.
//
// Radarr and Sonarr may stop watching what is no longer in a list ("Clean Library Level"). So a title that was handed over
// once always is, and so are those of the lists read that one had already. The exception is a title that came and that was
// then deleted in Radarr or Sonarr: it does not come back.
//
// Each list has its own tag there (see listtag.go).

// ------------------------------------------------------------ the ratings

// Rated is what is known of a title.
type Rated struct {
	ID     int      `json:"id"`
	Title  string   `json:"t"`
	Year   int      `json:"y,omitempty"`
	Day    string   `json:"d,omitempty"` // when it came out
	Genres []string `json:"g,omitempty"`
	Marks  marks    `json:"m,omitempty"`
	Votes  int      `json:"v,omitempty"` // of the public: how well known it is
	at     float64
}

// marks are the ratings of a title by site, all brought to 10 with one decimal. Those of the public that too few people
// gave are left out. Sonarr gives only that of IMDb.
type marks map[string]float64

var (
	publicSites = []string{"imdb", "tmdb", "trakt"}
	criticSites = []string{"tomato", "meta"}
)

// mean is the average of the sites that were chosen and that know the title (0 = none does).
func (m marks) mean(sites []string) float64 {
	sum, n := 0.0, 0.0
	for _, s := range sites {
		if v := m[s]; v > 0 {
			sum, n = sum+v, n+1
		}
	}
	if n == 0 {
		return 0
	}
	return roundTo(sum/n, 1)
}

type ratedBook struct {
	m    map[int]Rated
	want []int
	busy bool
	err  string
	rest time.Time // after a failure
}

const (
	fewVotes  = 50 // under this many, the rating of the public says nothing
	ratedDays = 21
)

type aRating struct {
	Votes int     `json:"votes"`
	Count int     `json:"count"`
	Value float64 `json:"value"`
}

// arrRated is how Radarr and Sonarr write a title.
type arrRated struct {
	TMDB    int      `json:"tmdbId"`
	TVDB    int      `json:"tvdbId"`
	IMDB    string   `json:"imdbId"`
	Title   string   `json:"title"`
	Year    int      `json:"year"`
	Genres  []string `json:"genres"`
	Cinema  string   `json:"inCinemas"`
	Digital string   `json:"digitalRelease"`
	Aired   string   `json:"firstAired"`
	Ratings struct {
		aRating // Sonarr
		siteRatings
	} `json:"ratings"`
}

type siteRatings struct {
	IMDb   aRating `json:"imdb"`
	TMDb   aRating `json:"tmdb"`
	Trakt  aRating `json:"trakt"`
	Tomato aRating `json:"rottenTomatoes"`
	Meta   aRating `json:"metacritic"`
}

func earliest(l ...string) (out string) {
	for _, d := range l {
		if len(d) >= 10 && d[:4] > "1800" && (out == "" || d[:10] < out) {
			out = d[:10]
		}
	}
	return
}

func (s siteRatings) marks() (m marks, votes int) {
	m = marks{}
	for site, r := range map[string]aRating{"imdb": s.IMDb, "tmdb": s.TMDb, "trakt": s.Trakt} {
		if n := r.Votes + r.Count; n >= fewVotes && r.Value > 0 {
			m[site], votes = roundTo(r.Value, 1), max(votes, n)
		}
	}
	for site, r := range map[string]aRating{"tomato": s.Tomato, "meta": s.Meta} {
		if r.Value > 0 {
			m[site] = roundTo(r.Value/10, 1)
		}
	}
	return
}

func (r arrRated) rated() Rated {
	id := r.TMDB
	if r.TMDB == 0 || r.Aired != "" {
		id = r.TVDB
	}
	if r.Ratings.Value > 0 {
		r.Ratings.IMDb = r.Ratings.aRating
	}
	m, votes := r.Ratings.marks()
	return Rated{ID: id, Title: r.Title, Year: r.Year, Day: earliest(r.Cinema, r.Digital, r.Aired), Genres: r.Genres, Marks: m, Votes: votes}
}

// weight sorts by rating without letting twenty friends of a film pass before a classic.
func (r *ListRule) weight(x Rated) float64 {
	v := float64(x.Votes)
	if r.public(x) == 0 {
		return 0 // nobody has said: at the end
	}
	return (v*r.public(x) + 1500*6) / (v + 1500)
}

func (r *ListRule) public(x Rated) float64 {
	if len(r.PubBy) == 0 || r.Show {
		return x.Marks.mean(publicSites)
	}
	return x.Marks.mean(r.PubBy)
}

func (r *ListRule) critic(x Rated) float64 {
	if len(r.CritBy) == 0 {
		return x.Marks.mean(criticSites)
	}
	return x.Marks.mean(r.CritBy)
}

// book is what is known of the titles of a program (c.lists.mu is held).
func (c *Ctx) ratedOf(app string) *ratedBook {
	if b := c.lists.rated[app]; b != nil {
		return b
	}
	b := &ratedBook{m: map[int]Rated{}}
	for _, r := range c.DB.q("SELECT v,ts FROM rated WHERE app=?", app) {
		var x Rated
		if json.Unmarshal([]byte(r.Str(0)), &x) == nil && x.ID > 0 {
			x.at = r.Float(1)
			b.m[x.ID] = x
		}
	}
	if c.lists.rated == nil {
		c.lists.rated = map[string]*ratedBook{}
	}
	c.lists.rated[app] = b
	return b
}

func (c *Ctx) keepRated(app string, l []Rated) {
	c.lists.mu.Lock()
	b, now := c.ratedOf(app), Now()
	var fresh []Rated
	for _, x := range l {
		old, ok := b.m[x.ID]
		if x.ID <= 0 || ok && now-old.at < 86400 && (len(old.Marks) >= len(x.Marks)) {
			continue
		}
		if len(x.Marks) == 0 && len(old.Marks) > 0 {
			x.Marks, x.Votes = old.Marks, old.Votes
		}
		x.at = now
		b.m[x.ID] = x
		fresh = append(fresh, x)
	}
	c.lists.mu.Unlock()
	for part := range slices.Chunk(fresh, 200) {
		args := []any{}
		for _, x := range part {
			v, _ := json.Marshal(x)
			args = append(args, app, x.ID, string(v), now)
		}
		_ = c.DB.x("INSERT OR REPLACE INTO rated(app,id,v,ts) VALUES"+strings.TrimSuffix(strings.Repeat("(?,?,?,?),", len(part)), ","), args...)
	}
}

// rate asks for the ratings that are missing, in the background. It says how many are still missing.
func (c *Ctx) rate(app string, ids []int) (left int, trouble string) {
	c.lists.mu.Lock()
	defer c.lists.mu.Unlock()
	b, now := c.ratedOf(app), Now()
	var none, old []int
	for _, id := range ids {
		if x, ok := b.m[id]; !ok {
			none = append(none, id)
		} else if now-x.at > ratedDays*86400 {
			old = append(old, id)
		}
	}
	if len(none) > 0 && time.Now().Before(b.rest) {
		return len(none), b.err
	}
	b.want = append(none, old...)
	if len(b.want) > 0 && !b.busy {
		b.busy, b.err = true, ""
		go c.readRatings(app, b)
	}
	return len(none), ""
}

func (c *Ctx) readRatings(app string, b *ratedBook) {
	defer func() {
		if r := recover(); r != nil {
			c.Warn("", "ratings: %v", r)
		}
		c.lists.mu.Lock()
		b.busy = false
		c.lists.mu.Unlock()
	}()
	size := map[string]int{"radarr": 100, "sonarr": 12}[app]
	for {
		c.lists.mu.Lock()
		ids := slices.Clone(b.want[:min(size, len(b.want))])
		c.lists.mu.Unlock()
		if len(ids) == 0 {
			return
		}
		var l []Rated
		var err error
		answered := ids
		if app == "radarr" {
			l, err = readFilms(ids)
		} else {
			l, answered, err = c.readSeries(ids)
		}
		if err != nil {
			c.lists.mu.Lock()
			b.err, b.rest, b.want = err.Error(), time.Now().Add(time.Minute), nil
			c.lists.mu.Unlock()
			return
		}
		for _, id := range answered { // one that nobody knows is known to be so
			if !slices.ContainsFunc(l, func(x Rated) bool { return x.ID == id }) {
				l = append(l, Rated{ID: id})
			}
		}
		c.keepRated(app, l)
		c.lists.mu.Lock()
		b.want = slices.DeleteFunc(b.want, func(id int) bool { return slices.Contains(ids, id) })
		c.lists.mu.Unlock()
	}
}

// filmsHost is where Radarr itself reads its films, a hundred at a time (another one in the tests).
var filmsHost = "https://api.radarr.video"

func readFilms(ids []int) ([]Rated, error) {
	body, _ := json.Marshal(ids)
	req, err := http.NewRequest("POST", filmsHost+"/v1/movie/bulk", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Audiograft")
	resp, err := (&http.Client{Timeout: 90 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("%d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	}
	var rows []struct {
		ID      int         `json:"TmdbId"`
		Title   string      `json:"Title"`
		Year    int         `json:"Year"`
		Genres  []string    `json:"Genres"`
		Cinema  string      `json:"InCinema"`
		First   string      `json:"Premier"`
		Digital string      `json:"DigitalRelease"`
		Ratings siteRatings `json:"MovieRatings"` // (the case of the names does not count)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256<<20)).Decode(&rows); err != nil {
		return nil, err
	}
	out := []Rated{}
	for _, r := range rows {
		m, votes := r.Ratings.marks()
		out = append(out, Rated{ID: r.ID, Title: r.Title, Year: r.Year, Day: earliest(r.Cinema, r.First, r.Digital), Genres: r.Genres, Marks: m, Votes: votes})
	}
	return out, nil
}

// readSeries asks Sonarr, one series at a time (it has no other way), four side by side. answered: those it spoke of, even
// to say that it does not know them; the others are asked again another time.
func (c *Ctx) readSeries(ids []int) (out []Rated, answered []int, err error) {
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for _, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			var rows []arrRated
			e := c.Arr("sonarr").Req("GET", "series/lookup", url.Values{"term": {"tvdb:" + strconv.Itoa(id)}}, nil, 40*time.Second, &rows)
			mu.Lock()
			defer mu.Unlock()
			if e != nil {
				err = e
				return
			}
			answered = append(answered, id)
			for _, r := range rows {
				if r.TVDB == id {
					x := r.rated()
					x.ID = id
					out = append(out, x)
				}
			}
		}()
	}
	wg.Wait()
	if len(answered) > 0 {
		return out, answered, nil
	}
	return nil, nil, err
}

// ------------------------------------------------------------ the choice

// ListRule is a list of one's own.
type ListRule struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Show   bool     `json:"show"`
	Lists  []string `json:"lists"`
	Public float64  `json:"pub"`     // at least, out of 10 (0 = all)
	PubBy  []string `json:"pub_by"`  // the sites it is the average of (none = all)
	Critic float64  `json:"crit"`    // at least, out of 10 (0 = all)
	CritBy []string `json:"crit_by"` // same
	Fame   int      `json:"fame"`    // so many votes, and the ratings no longer count: everybody has seen it (0 = no)
	From   int      `json:"from"`    // years (0 = no limit)
	To     int      `json:"to"`
	Genres []string `json:"genres"` // one of these (none = all)
	No     []string `json:"no"`     // none of these
	Sort   string   `json:"sort"`   // public critics new popular
	Part   int      `json:"part"`   // the first so many out of a hundred of those that pass (0 or 100 = all)
	Out    []int    `json:"out"`    // set aside by hand
	Search bool     `json:"search"` // look for them at once
	Given  []int    `json:"given,omitempty"`
	Come   []int    `json:"come,omitempty"` // those of Given that arrived
	Gone   []int    `json:"gone,omitempty"` // those that were deleted since: they keep their place, but are not asked for again
	Arr    int      `json:"arr,omitempty"`  // its number in Radarr/Sonarr
	NoTag  bool     `json:"no_tag"`         // its titles get no tag
	Tag    int      `json:"tag,omitempty"`  // the number of its tag there
	Label  string   `json:"label,omitempty"`
}

const rulesKey = "list_rules"

var ruleMu sync.Mutex // the writing of the rules (short: Radarr reads a rule while it is being added)

func (c *Ctx) rules() (l []ListRule) { c.DB.KVGet(rulesKey, &l); return l }

func (c *Ctx) ruleOf(id string) *ListRule {
	for _, r := range c.rules() {
		if r.ID == id && id != "" {
			return &r
		}
	}
	return nil
}

// changeRule writes a rule again (nil = it goes away).
func (c *Ctx) changeRule(id string, f func(r *ListRule) *ListRule) {
	ruleMu.Lock()
	defer ruleMu.Unlock()
	l := c.rules()
	i := slices.IndexFunc(l, func(r ListRule) bool { return r.ID == id })
	if i < 0 {
		if x := f(&ListRule{ID: id}); x != nil {
			l = append(l, *x)
		}
	} else if x := f(&l[i]); x == nil {
		l = slices.Delete(l, i, i+1)
	} else {
		l[i] = *x
	}
	c.DB.KVSet(rulesKey, l)
}

func (r *ListRule) app() string {
	if r.Show {
		return "sonarr"
	}
	return "radarr"
}

func (r *ListRule) sound() bool {
	return len(r.Lists) > 0 && len(r.Lists) <= 80 && r.Public >= 0 && r.Public <= 10 && r.Critic >= 0 && r.Critic <= 10 && r.Part >= 0 && r.Part <= 100 && r.Fame >= 0 && slices.Contains([]string{"public", "critics", "new", "popular"}, r.Sort)
}

func (r *ListRule) passes(x Rated) bool {
	if r.From > 0 && x.Year < r.From || r.To > 0 && (x.Year > r.To || x.Year == 0) {
		return false
	}
	has := func(l []string) bool {
		return slices.ContainsFunc(l, func(g string) bool { return slices.Contains(x.Genres, g) })
	}
	if len(r.Genres) > 0 && !has(r.Genres) || has(r.No) {
		return false
	}
	if r.Fame > 0 && x.Votes >= r.Fame {
		return true
	}
	pub := r.public(x)
	if r.Public > 0 && pub < r.Public {
		return false
	}
	if r.Critic > 0 && !r.Show {
		if v := r.critic(x); v > 0 {
			return v >= r.Critic
		}
		return pub >= max(r.Public, 6) // no critic has seen it: the public decides
	}
	return true
}

func (r *ListRule) order(l []Rated) {
	sort.SliceStable(l, func(i, j int) bool {
		a, b := l[i], l[j]
		switch {
		case r.Sort == "critics" && r.critic(a) != r.critic(b):
			return r.critic(a) > r.critic(b)
		case r.Sort == "new" && a.when() != b.when():
			return a.when() > b.when()
		case r.Sort == "popular" && a.Votes != b.Votes:
			return a.Votes > b.Votes
		}
		return r.weight(a) > r.weight(b)
	})
}

func (x Rated) when() string {
	if x.Day != "" && x.Day[:4] == strconv.Itoa(x.Year) {
		return x.Day
	}
	return fmt.Sprintf("%04d", x.Year)
}

type ruleResult struct {
	all, pass, had int
	fit            int     // those that could be taken, before the share asked for
	take           []Rated // in order, with those set aside
	from           []Rated // all the titles of the lists
	totals         map[string]int
	failed         []string
	left           int // ratings that are not known yet
	trouble        string
	have           *libraryNow
}

func (c *Ctx) workOut(r *ListRule) (*ruleResult, error) {
	app := r.app()
	have, err := c.libraryNow(app, false)
	if err != nil {
		return nil, err
	}
	res := &ruleResult{totals: map[string]int{}, failed: []string{}, have: have}
	got := make([][]listTitle, len(r.Lists))
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i, id := range r.Lists {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			l, err := c.source(app, id)
			mu.Lock()
			defer mu.Unlock()
			if err != nil || len(l) == 0 {
				res.failed = append(res.failed, id)
				return
			}
			got[i], res.totals[id] = l, len(l)
		}()
	}
	wg.Wait()
	slices.Sort(res.failed)
	ids, names := []int{}, map[int]string{}
	for _, l := range got {
		for _, t := range l {
			if k := t.id(app); names[k] == "" {
				ids = append(ids, k)
				names[k] = or(t.Title, "?")
			}
		}
	}
	res.all = len(ids)
	res.left, res.trouble = c.rate(app, ids)
	given, gone := map[int]bool{}, map[int]bool{}
	for _, id := range r.Gone {
		gone[id] = true
	}
	for _, id := range r.Given {
		given[id] = true
	}
	var l []Rated
	c.lists.mu.Lock()
	b := c.ratedOf(app)
	for _, id := range ids {
		x, ok := b.m[id]
		if !ok {
			continue
		}
		x.ID, x.Title = id, or(x.Title, names[id])
		res.from = append(res.from, x)
		if !r.passes(x) {
			continue
		}
		res.pass++
		if have.ids[id] {
			res.had++
		}
		if !have.ids[id] || given[id] {
			l = append(l, x)
		}
	}
	c.lists.mu.Unlock()
	r.order(l)
	for _, x := range l {
		if !slices.Contains(r.Out, x.ID) {
			res.fit++
		}
	}
	most, n := res.fit, 0
	if r.Part > 0 && r.Part < 100 {
		most = (res.fit*r.Part + 99) / 100
	}
	for _, x := range l {
		if n >= most && !slices.Contains(r.Out, x.ID) {
			break
		}
		if !slices.Contains(r.Out, x.ID) {
			n++
		}
		if !gone[x.ID] {
			res.take = append(res.take, x)
		}
	}
	return res, nil
}

// FoundRow is a title on the page.
type FoundRow struct {
	Rated
	Public float64 `json:"p,omitempty"`
	Critic float64 `json:"c,omitempty"`
	Out    bool    `json:"x,omitempty"`
}

// FindTitles shows what a choice gives, with nothing added.
func (c *Ctx) FindTitles(r ListRule, rows int) (map[string]any, error) {
	if !r.sound() || !c.arrOn(r.app()) {
		return nil, errAccord
	}
	r.Given, r.Gone = nil, nil
	if old := c.ruleOf(r.ID); old != nil {
		r.Given, r.Gone = old.Given, old.Gone
	}
	res, err := c.workOut(&r)
	if err != nil {
		return nil, err
	}
	l, add, long := []FoundRow{}, 0, 0
	for _, x := range res.take {
		if res.have.ids[x.ID] {
			continue
		}
		out := slices.Contains(r.Out, x.ID)
		if !out {
			add++
		}
		if long++; long <= rows {
			if len(x.Genres) > 3 {
				x.Genres = x.Genres[:3]
			}
			f := FoundRow{Rated: x, Public: r.public(x), Critic: r.critic(x), Out: out}
			f.Marks = nil
			l = append(l, f)
		}
	}
	count := map[string]int{}
	for _, x := range res.from {
		for _, g := range x.Genres {
			count[g]++
		}
	}
	genres := []string{}
	for g := range count {
		genres = append(genres, g)
	}
	sort.Slice(genres, func(i, j int) bool {
		a, b := genres[i], genres[j]
		return count[a] > count[b] || count[a] == count[b] && a < b
	})
	out := map[string]any{"all": res.all, "pass": res.pass, "had": res.had, "fit": res.fit, "add": add, "rows": l, "long": long, "genres": genres, "totals": res.totals, "failed": res.failed, "left_to_read": res.left, "trouble": res.trouble,
		"avg": roundTo(res.have.avgGB, 1), "label": tagLabel(r.Name)}
	if gb := float64(add) * res.have.avgGB; gb > 0 {
		out["gb"] = roundTo(gb, 1)
		if free := res.have.free; free > 0 {
			out["free"], out["remains"] = roundTo(free, 1), roundTo(free-gb, 1)
			out["tight"] = free-gb < max(config.Float(c.Config(), "download.keep_free_gb"), 0.05*free)
		}
	}
	return out, nil
}

// ListForArr is the answer to Radarr or Sonarr when they read a list of one's own.
func (c *Ctx) ListForArr(token, id string) ([]map[string]any, error) {
	r := c.ruleOf(id)
	if token != c.hookToken() || r == nil {
		return nil, errAccord
	}
	c.listSeen.Add(1)
	res, err := c.feed(r)
	if err != nil {
		return nil, err
	}
	out, seen := []map[string]any{}, map[int]bool{}
	give := func(id int, title string) {
		if seen[id] || id <= 0 {
			return
		}
		seen[id] = true
		if r.Show {
			out = append(out, map[string]any{"title": title, "tvdbId": id})
		} else {
			out = append(out, map[string]any{"id": id, "title": title})
		}
	}
	names := map[int]string{}
	for _, x := range res.from {
		names[x.ID] = x.Title
	}
	for _, id := range c.ruleOf(r.ID).given() {
		give(id, names[id])
	}
	var had []int
	for _, x := range res.from {
		if res.have.ids[x.ID] {
			had = append(had, x.ID)
			give(x.ID, x.Title)
		}
	}
	if len(res.failed) == 0 {
		c.DB.KVSet(hadKey+r.ID, had)
		return out, nil
	}
	// one of its lists does not answer: the titles it held the last time stay in the list, or Radarr could tidy them away
	had = nil
	c.DB.KVGet(hadKey+r.ID, &had)
	for _, id := range had {
		if res.have.ids[id] {
			give(id, names[id])
		}
	}
	return out, nil
}

// hadKey: the titles of the lists read by a rule that were in the library already, when all of them answered.
const hadKey = "list_had|"

func (r *ListRule) given() []int {
	if r == nil {
		return nil
	}
	return r.Given
}

// feed works a rule out again and keeps what it gives. A list that does not answer is an error: Radarr then keeps what it
// has.
func (c *Ctx) feed(r *ListRule) (*ruleResult, error) {
	c.forgetLibrary(r.app()) // (a title deleted a moment ago must not be handed over)
	if have, err := c.libraryNow(r.app(), false); err == nil {
		r = c.noticeDeleted(r, have.ids)
	}
	var res *ruleResult
	var err error
	for i := 0; i < 20; i++ { // the ratings of the new titles
		if res, err = c.workOut(r); err != nil {
			return nil, err
		}
		if res.left == 0 || res.trouble != "" {
			break
		}
		time.Sleep(ratingPause)
	}
	if len(res.failed) == len(r.Lists) {
		return nil, errors.New("none of its lists answers")
	}
	var more []int
	for _, x := range res.take {
		if !slices.Contains(r.Out, x.ID) && !slices.Contains(r.Given, x.ID) {
			more = append(more, x.ID)
		}
	}
	if len(more) > 0 {
		c.changeRule(r.ID, func(o *ListRule) *ListRule {
			if len(o.Lists) == 0 {
				return nil // taken out meanwhile
			}
			for _, id := range more {
				if !slices.Contains(o.Given, id) {
					o.Given = append(o.Given, id)
				}
			}
			return o
		})
	}
	return res, nil
}

// noticeDeleted: a title that came by this list and is no longer there was deleted by someone.
func (c *Ctx) noticeDeleted(r *ListRule, there map[int]bool) *ListRule {
	if len(there) == 0 { // an empty library is more likely a program that has just been put back
		return r
	}
	var come, gone, back []int
	for _, id := range r.Given {
		if came := slices.Contains(r.Come, id); there[id] && !came {
			come = append(come, id)
		} else if !there[id] && came {
			gone = append(gone, id)
		}
	}
	for _, id := range r.Gone {
		if there[id] { // added again by hand
			back = append(back, id)
		}
	}
	if len(come)+len(gone)+len(back) == 0 {
		return r
	}
	c.changeRule(r.ID, func(o *ListRule) *ListRule {
		if len(o.Lists) == 0 {
			return nil // taken out meanwhile
		}
		without := func(l, out []int) []int {
			return slices.DeleteFunc(slices.Clone(l), func(id int) bool { return slices.Contains(out, id) })
		}
		o.Come = append(without(without(o.Come, gone), come), come...)
		o.Given = without(o.Given, gone)
		o.Gone = append(without(without(o.Gone, back), gone), gone...)
		return o
	})
	if now := c.ruleOf(r.ID); now != nil {
		return now
	}
	return r
}

var ratingPause = 2 * time.Second

// followRules looks for new titles that pass, and has them added.
func (c *Ctx) followRules() {
	for _, r := range c.rules() {
		if r.Arr == 0 || !c.arrOn(r.app()) {
			continue
		}
		if _, err := c.feed(&r); err != nil {
			continue
		}
		c.tagOlder(r.ID)
		if now := c.ruleOf(r.ID); now != nil && len(now.Given) > len(r.Given) {
			c.Logf("", "The list '%s' has %d new titles", r.Name, len(now.Given)-len(r.Given))
			c.syncList(r.app(), r.Arr)
		}
	}
}

func (c *Ctx) syncList(app string, id int) {
	_ = c.Arr(app).Req("POST", "command", nil, map[string]any{"name": "ImportListSync", "definitionId": id}, accordWait, nil)
}

// ------------------------------------------------------------ the page

// ListRow is a list of the book as the page shows it.
type ListRow struct {
	ID   string `json:"id"`
	Name string `json:"label_key"`
	Sort string `json:"sort,omitempty"`
	N    int    `json:"n"`
	Show bool   `json:"show,omitempty"`
}

// ActiveList is a list that Radarr or Sonarr has.
type ActiveList struct {
	ID   string `json:"id"`
	Name string `json:"called"`
	Show bool   `json:"show,omitempty"`
	N    int    `json:"n"`              // (-1 = not known)
	Auto bool   `json:"auto,omitempty"` // it adds all its titles by itself
	Read bool   `json:"read,omitempty"` // its titles can be seen from here
}

// RuleRow is a list of one's own as the page shows it.
type RuleRow struct {
	ListRule
	Had  int  `json:"had"` // titles that have come
	N    int  `json:"n"`
	Lost bool `json:"lost,omitempty"` // it is no longer in Radarr/Sonarr
}

func isAuto(app string, x map[string]any) bool {
	if app == "sonarr" {
		return x["enableAutomaticAdd"] == true
	}
	return x["enabled"] == true && x["enableAuto"] == true
}

// Lists is what the page begins with.
func (c *Ctx) Lists(fresh bool) map[string]any {
	have := map[string]*libraryNow{}
	for _, app := range []string{"radarr", "sonarr"} {
		if c.arrOn(app) {
			if n, err := c.libraryNow(app, fresh); err == nil {
				have[app] = n
			}
		}
	}
	groups := []map[string]any{}
	for _, g := range listBook {
		rows := []ListRow{}
		for i := range g.lists {
			if b := &g.lists[i]; have[b.app()] != nil {
				rows = append(rows, ListRow{ID: b.id(), Name: b.name, Sort: b.sort, N: b.n, Show: b.show})
			}
		}
		if len(rows) > 0 {
			groups = append(groups, map[string]any{"id": g.id, "heading": g.title, "rows": rows})
		}
	}
	rules, mine := []RuleRow{}, map[string]bool{}
	for _, r := range c.rules() {
		n := have[r.app()]
		if n == nil {
			continue
		}
		x := RuleRow{ListRule: r, N: len(r.Given), Lost: !slices.ContainsFunc(n.lists, func(x map[string]any) bool { return jint(x, "id") == r.Arr })}
		for _, id := range r.Given {
			if n.ids[id] {
				x.Had++
			}
		}
		x.Given, x.Come, x.ListRule.Gone = nil, nil, nil
		mine[r.app()+"|"+strconv.Itoa(r.Arr)] = true
		rules = append(rules, x)
	}
	var held map[int][]listTitle
	if have["radarr"] != nil {
		c.lists.mu.Lock()
		held = c.lists.arr.l
		c.lists.mu.Unlock()
		go func() { _, _ = c.radarrListed(false) }() // ready when it is asked for
	}
	active := []ActiveList{}
	for _, app := range []string{"radarr", "sonarr"} {
		if have[app] == nil {
			continue
		}
		for _, x := range have[app].lists {
			id := app + "|" + strconv.Itoa(jint(x, "id"))
			if mine[id] {
				continue
			}
			name, _ := x["name"].(string)
			a := ActiveList{ID: id, Name: name, Show: app == "sonarr", N: -1, Auto: isAuto(app, x), Read: app == "sonarr" && readAt(x) != "" || app == "radarr" && x["enabled"] == true}
			if app == "radarr" && held != nil {
				a.N = len(held[jint(x, "id")])
			}
			active = append(active, a)
		}
	}
	sort.SliceStable(active, func(i, j int) bool { return strings.ToLower(active[i].Name) < strings.ToLower(active[j].Name) })
	return map[string]any{"movies": have["radarr"] != nil, "series": have["sonarr"] != nil, "groups": groups, "active": active, "rules": rules}
}

// ------------------------------------------------------------ adding, taking out

func freeListName(name string, all []map[string]any, but int) string {
	taken := func(n string) bool {
		return slices.ContainsFunc(all, func(x map[string]any) bool {
			s, _ := x["name"].(string)
			return strings.EqualFold(s, n) && jint(x, "id") != but
		})
	}
	out := name
	for i := 2; taken(out); i++ {
		out = fmt.Sprintf("%s %d", name, i)
	}
	return out
}

func listBody(n *libraryNow, app, name string, search bool) map[string]any {
	y := map[string]any{"name": freeListName(name, n.lists, -1), "tags": []any{}}
	keys := []string{"rootFolderPath", "qualityProfileId", "monitor", "minimumAvailability"}
	if app == "sonarr" {
		keys = []string{"rootFolderPath", "qualityProfileId", "shouldMonitor", "monitorNewItems", "seriesType", "seasonFolder", "language"}
	}
	for _, k := range keys {
		if v, ok := n.like[k]; ok {
			y[k] = v
		}
	}
	setSearch(y, app, search)
	return y
}

func setSearch(y map[string]any, app string, search bool) {
	if app == "sonarr" {
		y["enableAutomaticAdd"], y["searchForMissingEpisodes"] = true, search
		if !search {
			y["shouldMonitor"], y["monitorNewItems"] = "none", "none"
		} else if y["shouldMonitor"] == "none" || y["shouldMonitor"] == nil {
			y["shouldMonitor"], y["monitorNewItems"] = "all", "all"
		}
		return
	}
	y["enabled"], y["enableAuto"], y["searchOnAdd"] = true, true, search
	if !search {
		y["monitor"] = "none"
	} else if y["monitor"] == "none" || y["monitor"] == nil {
		y["monitor"] = "movieOnly"
	}
}

func (c *Ctx) forgetLibrary(app string) {
	c.lists.mu.Lock()
	delete(c.lists.have, app)
	c.lists.mu.Unlock()
}

// SaveRule puts a list of one's own in Radarr or Sonarr, or changes it. from: the address the page is open at.
func (c *Ctx) SaveRule(r ListRule, from string) error {
	accordMu.Lock()
	defer accordMu.Unlock()
	app := r.app()
	r.Name = strings.TrimSpace(r.Name)
	if !r.sound() || r.Name == "" || !c.arrOn(app) {
		return errAccord
	}
	if q := []rune(r.Name); len(q) > 70 {
		r.Name = string(q[:70])
	}
	n, err := c.libraryNow(app, true)
	if err != nil {
		return err
	}
	if n.like == nil {
		return fmt.Errorf("%s has no folder for its titles yet", programNames[app])
	}
	old := c.ruleOf(r.ID)
	r.Given, r.Come, r.Gone, r.Arr, r.Tag, r.Label = nil, nil, nil, 0, 0, ""
	if old == nil {
		r.ID = strconv.FormatInt(time.Now().UnixNano(), 36)
	} else {
		r.Given, r.Come, r.Gone, r.Arr, r.Tag, r.Label = old.Given, old.Come, old.Gone, old.Arr, old.Tag, old.Label
	}
	there := slices.IndexFunc(n.lists, func(x map[string]any) bool { return r.Arr > 0 && jint(x, "id") == r.Arr })
	r.Name = freeListName(r.Name, n.lists, max(r.Arr, 0))
	if !r.NoTag {
		if r.Tag, r.Label, err = c.ownTag(app, r.Name, r.Tag); err != nil {
			return err
		}
	}
	keep := func(x ListRule) {
		c.changeRule(r.ID, func(o *ListRule) *ListRule { // (Radarr may have read it since)
			for _, id := range o.Given {
				if !slices.Contains(x.Given, id) {
					x.Given = append(x.Given, id)
				}
			}
			return &x
		})
	}
	keep(r)
	undo := func() {
		c.changeRule(r.ID, func(*ListRule) *ListRule { return old })
		if r.Tag > 0 && (old == nil || old.Tag != r.Tag) {
			c.dropTag(app, r.Tag)
		}
	}
	if there >= 0 {
		x := n.lists[there]
		x["name"] = r.Name
		if (x["monitor"] == "none" || x["shouldMonitor"] == "none") == r.Search { // it changes
			for _, k := range []string{"monitor", "shouldMonitor", "monitorNewItems"} {
				if v, ok := n.like[k]; ok && r.Search {
					x[k] = v
				}
			}
		}
		setSearch(x, app, r.Search)
		x["tags"] = withTag(x["tags"], r.Tag, !r.NoTag)
		if err := c.Arr(app).Req("PUT", "importlist/"+strconv.Itoa(r.Arr), url.Values{"forceSave": {"true"}}, x, 2*time.Minute, nil); err != nil {
			undo()
			return fmt.Errorf("the list '%s' was refused by %s: %w", r.Name, programNames[app], err)
		}
	} else {
		y := listBody(n, app, r.Name, r.Search)
		y["tags"] = withTag(nil, r.Tag, !r.NoTag)
		made, err := c.postList(app, r.ID, y, from)
		if err != nil {
			undo()
			return fmt.Errorf("the list '%s' was refused by %s: %w", r.Name, programNames[app], err)
		}
		r.Arr = jint(made, "id")
		keep(r)
		c.Logf("", "The list '%s' was added to %s", r.Name, programNames[app])
	}
	if !r.NoTag && len(r.Given) > 0 {
		if err := c.tagTitles(app, r.Tag, r.Given); err != nil {
			return err
		}
	}
	// it takes the place of those it reads: they stay there, but no longer add everything
	for _, x := range n.lists {
		id := app + "|" + strconv.Itoa(jint(x, "id"))
		if jint(x, "id") != r.Arr && isAuto(app, x) && (slices.Contains(r.Lists, id) || slices.ContainsFunc(r.Lists, func(l string) bool { b := bookOf(l); return b != nil && b.app() == app && sameList(x, b) })) {
			if err := c.setAuto(app, x, false); err != nil {
				return err
			}
		}
	}
	c.forgetLibrary(app)
	c.syncList(app, r.Arr)
	return nil
}

func sameList(x map[string]any, b *bookList) bool {
	for _, f := range []string{"url", "baseUrl"} {
		if u, _ := fieldValue(x, f).(string); strings.HasSuffix(strings.TrimSuffix(strings.TrimRight(u, "/"), "/json"), "/"+b.id()) {
			return true
		}
	}
	return false
}

func (c *Ctx) setAuto(app string, x map[string]any, on bool) error {
	if app == "sonarr" {
		x["enableAutomaticAdd"] = on
	} else if x["enableAuto"] = on; on {
		x["enabled"] = true
	}
	return c.Arr(app).Req("PUT", "importlist/"+strconv.Itoa(jint(x, "id")), url.Values{"forceSave": {"true"}}, x, 2*time.Minute, nil)
}

// SetListAuto lets a list of Radarr or Sonarr add all its titles by itself, or not.
func (c *Ctx) SetListAuto(id string, on bool) error {
	accordMu.Lock()
	defer accordMu.Unlock()
	app, num, _ := strings.Cut(id, "|")
	if programNames[app] == "" || !c.arrOn(app) {
		return errAccord
	}
	n, err := c.libraryNow(app, true)
	if err != nil {
		return err
	}
	for _, x := range n.lists {
		if strconv.Itoa(jint(x, "id")) == num {
			defer c.forgetLibrary(app)
			return c.setAuto(app, x, on)
		}
	}
	return errAccord
}

// postList adds a list that Radarr or Sonarr will read here.
func (c *Ctx) postList(app, id string, y map[string]any, from string) (made map[string]any, err error) {
	a := c.Arr(app)
	field := "url"
	y["implementation"], y["configContract"] = "RadarrListImport", "RadarrListSettings"
	if app == "sonarr" {
		field, y["implementation"], y["configContract"] = "baseUrl", "CustomImport", "CustomSettings"
	}
	at := c.ownAddresses(app, from)
	if h, err := c.hookOf(app); err == nil && h != nil { // the address it already calls
		if u, _ := fieldValue(h, "url").(string); u != "" {
			if base, _, ok := strings.Cut(u, "/api/hook/"); ok {
				at = append([]string{base}, slices.DeleteFunc(at, func(x string) bool { return x == base })...)
			}
		}
	}
	for _, base := range at {
		seen := c.listSeen.Load()
		y["fields"] = []any{map[string]any{"name": field, "value": base + "/api/list/" + c.hookToken() + "/" + id}}
		made = nil
		if err = a.Req("POST", "importlist", nil, y, 2*time.Minute, &made); err != nil { // (it reads the list before accepting it)
			continue
		}
		if c.listSeen.Load() == seen { // another program answered there
			_ = a.Req("DELETE", "importlist/"+strconv.Itoa(jint(made, "id")), nil, nil, accordWait, nil)
			continue
		}
		return made, nil
	}
	return nil, fmt.Errorf("%s cannot reach Audiograft: open this page by the number of your server (http://192.168...) and try again", programNames[app])
}

// RemoveRule takes out a list of one's own. The titles stay.
func (c *Ctx) RemoveRule(id string) error {
	accordMu.Lock()
	defer accordMu.Unlock()
	r := c.ruleOf(id)
	if r == nil || !c.arrOn(r.app()) {
		return errAccord
	}
	err := c.Arr(r.app()).Req("DELETE", "importlist/"+strconv.Itoa(r.Arr), nil, nil, accordWait, nil)
	var e *arr.Error
	if err != nil && !(errors.As(err, &e) && e.Code == 404) {
		return err
	}
	c.forgetLibrary(r.app())
	c.changeRule(id, func(*ListRule) *ListRule { return nil })
	c.DB.KVDel(hadKey + id)
	return nil
}

// FollowPerson has Radarr read the films of a person, without adding any: they can then be chosen from. It gives the name
// of this list.
func (c *Ctx) FollowPerson(p Person) (string, error) {
	accordMu.Lock()
	defer accordMu.Unlock()
	if p.ID <= 0 || p.Name == "" || !c.arrOn("radarr") {
		return "", errAccord
	}
	n, err := c.libraryNow("radarr", true)
	if err != nil {
		return "", err
	}
	if x := n.person(p); x != nil {
		return "radarr|" + strconv.Itoa(jint(x, "id")), nil
	}
	if n.like == nil {
		return "", fmt.Errorf("%s has no folder for its titles yet", programNames["radarr"])
	}
	y := listBody(n, "radarr", p.Name, true)
	y["enableAuto"] = false
	y["implementation"], y["configContract"] = "TMDbPersonImport", "TMDbPersonSettings"
	y["fields"] = []any{map[string]any{"name": "personId", "value": strconv.Itoa(p.ID)}, map[string]any{"name": "personCast", "value": !p.Director}, map[string]any{"name": "personCastDirector", "value": p.Director},
		map[string]any{"name": "personCastProducer", "value": false}, map[string]any{"name": "personCastSound", "value": false}, map[string]any{"name": "personCastWriting", "value": false}}
	var made map[string]any
	if err := c.Arr("radarr").Req("POST", "importlist", nil, y, 2*time.Minute, &made); err != nil {
		return "", fmt.Errorf("the list '%s' was refused by %s: %w", p.Name, programNames["radarr"], err)
	}
	c.forgetLibrary("radarr")
	id := jint(made, "id")
	c.syncList("radarr", id)
	for i := 0; i < 15; i++ {
		time.Sleep(ratingPause)
		if l, err := c.radarrListed(true); err == nil && len(l[id]) > 0 {
			break
		}
	}
	return "radarr|" + strconv.Itoa(id), nil
}
