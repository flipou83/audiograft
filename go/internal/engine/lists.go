//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Where the titles of a choice come from: a book of public lists (see listbook.go), the lists that Radarr and Sonarr have
// already, and the people of the films one has. listrule.go sorts them by rating, year and genre and hands over the result.

type listTitle struct {
	Title string `json:"title"`
	TMDB  int    `json:"tmdb"`
	TVDB  int    `json:"tvdb"`
	IMDB  string `json:"imdb"`
}

type listHit struct {
	at time.Time
	l  []listTitle
}

type listCache struct {
	mu     sync.Mutex
	titles map[string]listHit
	have   map[string]*libraryNow
	people []Person
	when   time.Time
	arr    arrListed
	rated  map[string]*ratedBook
}

// titlesOf reads a list of the book, kept half a day.
func (c *Ctx) titlesOf(b *bookList) ([]listTitle, error) {
	return c.titlesAt(b.id(), b.url(), b.show)
}

func (c *Ctx) titlesAt(id, at string, show bool) ([]listTitle, error) {
	c.lists.mu.Lock()
	h, ok := c.lists.titles[id]
	c.lists.mu.Unlock()
	if ok && time.Since(h.at) < 12*time.Hour {
		return h.l, nil
	}
	l, err := fetchList(at, show)
	if err != nil {
		if ok {
			return h.l, nil // an older one is better than none
		}
		return nil, err
	}
	c.lists.mu.Lock()
	if c.lists.titles == nil {
		c.lists.titles = map[string]listHit{}
	}
	c.lists.titles[id] = listHit{time.Now(), l}
	c.lists.mu.Unlock()
	return l, nil
}

func fetchList(at string, show bool) ([]listTitle, error) {
	req, err := http.NewRequest("GET", at, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Audiograft")
	resp, err := (&http.Client{Timeout: 40 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("the list does not answer: %d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	}
	var raw []struct {
		ID    any    `json:"id"`
		Title string `json:"title"`
		IMDB  any    `json:"imdb_id"`
		TVDB  any    `json:"tvdbid"` // (or "tvdbId": the case does not count)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&raw); err != nil {
		return nil, fmt.Errorf("the list does not answer: %w", err)
	}
	out := []listTitle{}
	for _, r := range raw {
		im, _ := r.IMDB.(string)
		t := listTitle{Title: r.Title, TMDB: int(toF(r.ID)), TVDB: int(toF(r.TVDB)), IMDB: im}
		if show && t.TVDB == 0 || !show && t.TMDB == 0 {
			continue
		}
		out = append(out, t)
	}
	return out, nil
}

func (t listTitle) id(app string) int {
	if app == "sonarr" {
		return t.TVDB
	}
	return t.TMDB
}

func (b *bookList) app() string {
	if b.show {
		return "sonarr"
	}
	return "radarr"
}

// ------------------------------------------------------------ the lists that are there already

type arrListed struct {
	run sync.Mutex // one reading at a time: it is long
	at  time.Time
	l   map[int][]listTitle
}

// radarrListed is what each list of Radarr holds, as Radarr itself has read it. The ratings come with it.
func (c *Ctx) radarrListed(fresh bool) (map[int][]listTitle, error) {
	look := func() (map[int][]listTitle, time.Time) {
		c.lists.mu.Lock()
		defer c.lists.mu.Unlock()
		return c.lists.arr.l, c.lists.arr.at
	}
	if l, at := look(); l != nil && !fresh && time.Since(at) < 10*time.Minute {
		return l, nil
	}
	c.lists.arr.run.Lock()
	defer c.lists.arr.run.Unlock()
	old, at := look()
	if old != nil && time.Since(at) < 3*time.Second {
		return old, nil
	}
	var rows []struct {
		arrRated
		Lists []int `json:"lists"`
	}
	if err := c.Arr("radarr").Req("GET", "importlist/movie", nil, nil, 3*time.Minute, &rows); err != nil {
		if old != nil {
			return old, nil
		}
		return nil, err
	}
	l, known := map[int][]listTitle{}, []Rated{}
	for _, r := range rows {
		if r.TMDB == 0 {
			continue
		}
		known = append(known, r.rated())
		for _, id := range r.Lists {
			l[id] = append(l[id], listTitle{Title: r.Title, TMDB: r.TMDB, IMDB: r.IMDB})
		}
	}
	c.keepRated("radarr", known)
	c.lists.mu.Lock()
	c.lists.arr.l, c.lists.arr.at = l, time.Now()
	c.lists.mu.Unlock()
	return l, nil
}

// readAt is the address of a list of Sonarr that can be read from here ("" = Sonarr alone can read it).
func readAt(x map[string]any) string {
	u, _ := fieldValue(x, "baseUrl").(string)
	if x["implementation"] != "CustomImport" || !strings.HasPrefix(u, "http") {
		return ""
	}
	return u
}

// source finds the titles of a list by its name on the page: "owner/slug" of the book, or "radarr|12".
func (c *Ctx) source(app, id string) ([]listTitle, error) {
	if b := bookOf(id); b != nil && b.app() == app {
		return c.titlesOf(b)
	}
	num, ok := strings.CutPrefix(id, app+"|")
	n, err := strconv.Atoi(num)
	if !ok || err != nil {
		return nil, errAccord
	}
	if app == "radarr" {
		l, err := c.radarrListed(false)
		return l[n], err
	}
	have, err := c.libraryNow(app, false)
	if err != nil {
		return nil, err
	}
	for _, x := range have.lists {
		if u := readAt(x); jint(x, "id") == n && u != "" {
			return c.titlesAt("sonarr|"+num, u, true)
		}
	}
	return nil, errAccord
}

// ------------------------------------------------------------ what one has already

type libraryNow struct {
	at    time.Time
	ids   map[int]bool
	avgGB float64 // of a film, or of a whole series (0 = not known)
	root  string
	free  float64 // GB on the drive of the folder used (0 = not known)
	like  map[string]any
	lists []map[string]any
}

func (c *Ctx) libraryNow(app string, fresh bool) (*libraryNow, error) {
	c.lists.mu.Lock()
	h := c.lists.have[app]
	c.lists.mu.Unlock()
	if h != nil && !fresh && time.Since(h.at) < 3*time.Minute {
		return h, nil
	}
	a := c.Arr(app)
	n := &libraryNow{at: time.Now(), ids: map[int]bool{}}
	var rows []struct {
		arrRated
		Size    float64 `json:"sizeOnDisk"`
		Profile int     `json:"qualityProfileId"`
		Stats   struct {
			Size float64 `json:"sizeOnDisk"`
		} `json:"statistics"`
	}
	page := map[string]string{"radarr": "movie", "sonarr": "series"}[app]
	if err := a.Req("GET", page, url.Values{"excludeLocalCovers": {"true"}}, nil, 2*time.Minute, &rows); err != nil {
		return nil, err
	}
	total, held := 0.0, 0
	known := []Rated{}
	profiles, most := map[int]int{}, 0
	for _, r := range rows {
		if app == "sonarr" {
			r.TMDB, r.Size = r.TVDB, r.Stats.Size
		}
		known = append(known, r.rated())
		n.ids[r.TMDB] = true
		if r.Size > 0 {
			total, held = total+r.Size, held+1
		}
		if profiles[r.Profile]++; profiles[r.Profile] > profiles[most] {
			most = r.Profile
		}
	}
	c.keepRated(app, known)
	if held > 0 {
		n.avgGB = total / float64(held) / GB
	}
	if err := a.Req("GET", "importlist", nil, nil, accordWait, &n.lists); err != nil {
		return nil, err
	}
	var roots []struct {
		Path string  `json:"path"`
		Free float64 `json:"freeSpace"`
	}
	if err := a.Req("GET", "rootfolder", nil, nil, accordWait, &roots); err != nil {
		return nil, err
	}
	if n.like = usualList(n.lists); n.like != nil {
		n.root, _ = n.like["rootFolderPath"].(string)
	} else if len(roots) > 0 { // no list yet: the usual choices of a new one
		if most == 0 {
			var p []struct {
				ID int `json:"id"`
			}
			if a.Req("GET", "qualityprofile", nil, nil, accordWait, &p) == nil && len(p) > 0 {
				most = p[0].ID
			}
		}
		n.root = roots[0].Path
		n.like = map[string]any{"rootFolderPath": n.root, "qualityProfileId": most, "monitor": "movieOnly", "minimumAvailability": "released",
			"shouldMonitor": "all", "monitorNewItems": "all", "seriesType": "standard", "seasonFolder": true}
	}
	for _, r := range roots {
		if strings.TrimRight(r.Path, "/") == strings.TrimRight(n.root, "/") {
			n.free = r.Free / GB
		}
	}
	c.lists.mu.Lock()
	if c.lists.have == nil {
		c.lists.have = map[string]*libraryNow{}
	}
	c.lists.have[app] = n
	c.lists.mu.Unlock()
	return n, nil
}

func (n *libraryNow) person(p Person) map[string]any {
	for _, x := range n.lists {
		if x["implementation"] == "TMDbPersonImport" && fmt.Sprint(fieldValue(x, "personId")) == strconv.Itoa(p.ID) && (fieldValue(x, "personCastDirector") == true) == p.Director {
			return x
		}
	}
	return nil
}

// ------------------------------------------------------------ the people

// Person plays in, or directs, several films one has.
type Person struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Films    int    `json:"films"`
	Director bool   `json:"director,omitempty"`
}

func (c *Ctx) peopleOf() []Person {
	c.lists.mu.Lock()
	l, when := c.lists.people, c.lists.when
	c.lists.mu.Unlock()
	if !when.IsZero() && time.Since(when) < 24*time.Hour {
		return l
	}
	var rows []struct {
		Name  string `json:"personName"`
		ID    int    `json:"personTmdbId"`
		Movie int    `json:"movieMetadataId"`
		Job   string `json:"job"`
		Type  string `json:"type"`
		Order int    `json:"order"`
	}
	if c.Arr("radarr").Req("GET", "credit", nil, nil, 3*time.Minute, &rows) != nil {
		return l
	}
	type who struct {
		id  int
		dir bool
	}
	seen, count := map[string]bool{}, map[who]*Person{}
	for _, r := range rows {
		w := who{r.ID, r.Type == "crew" && r.Job == "Director"}
		if r.ID == 0 || r.Type != "cast" && !w.dir || r.Type == "cast" && r.Order > 7 {
			continue
		}
		if k := fmt.Sprint(w, r.Movie); seen[k] {
			continue
		} else {
			seen[k] = true
		}
		if count[w] == nil {
			count[w] = &Person{ID: r.ID, Name: r.Name, Director: w.dir}
		}
		count[w].Films++
	}
	l = nil
	for _, p := range count {
		if p.Films >= 2 {
			l = append(l, *p)
		}
	}
	sort.Slice(l, func(i, j int) bool {
		return l[i].Films > l[j].Films || l[i].Films == l[j].Films && l[i].Name < l[j].Name
	})
	c.lists.mu.Lock()
	c.lists.people, c.lists.when = l, time.Now()
	c.lists.mu.Unlock()
	return l
}

// People are those whose name holds these letters, the most seen first.
func (c *Ctx) People(q string) []Person {
	out := []Person{}
	q = strings.ToLower(strings.TrimSpace(q))
	for _, p := range c.peopleOf() {
		if len(out) < 24 && (q == "" || strings.Contains(foldAccents(strings.ToLower(p.Name)), foldAccents(q))) {
			out = append(out, p)
		}
	}
	return out
}

func foldAccents(s string) string {
	var b strings.Builder
	for _, r := range s {
		b.WriteRune(plainLetter(r))
	}
	return b.String()
}
