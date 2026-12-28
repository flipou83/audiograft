//go:build cgo

package engine

import (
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

// The choice of lists: from a book of public lists (see listbook.go) and from the people of the films one has, those that
// are liked are added to Radarr and Sonarr. Before that, it is counted: how many titles are missing, the room they would
// take, and what would be left on the drive.
//
// A list cut short ("the first 50"), and every list of series, is handed over by Audiograft itself: Radarr and Sonarr only
// know how to take a whole one, and Sonarr stumbles on a title without a number.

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
}

// titlesOf reads a list of the book, kept half a day.
func (c *Ctx) titlesOf(b *bookList) ([]listTitle, error) {
	c.lists.mu.Lock()
	h, ok := c.lists.titles[b.id()]
	c.lists.mu.Unlock()
	if ok && time.Since(h.at) < 12*time.Hour {
		return h.l, nil
	}
	l, err := fetchList(b)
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
	c.lists.titles[b.id()] = listHit{time.Now(), l}
	c.lists.mu.Unlock()
	return l, nil
}

func fetchList(b *bookList) ([]listTitle, error) {
	req, err := http.NewRequest("GET", b.url(), nil)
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
		return nil, fmt.Errorf("MDBList: %d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	}
	var raw []struct {
		ID    any    `json:"id"`
		Title string `json:"title"`
		IMDB  any    `json:"imdb_id"`
		TVDB  any    `json:"tvdbid"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&raw); err != nil {
		return nil, fmt.Errorf("MDBList: answer unreadable: %w", err)
	}
	out := []listTitle{}
	for _, r := range raw {
		im, _ := r.IMDB.(string)
		t := listTitle{Title: r.Title, TMDB: int(toF(r.ID)), TVDB: int(toF(r.TVDB)), IMDB: im}
		if b.show && t.TVDB == 0 || !b.show && t.TMDB == 0 {
			continue
		}
		out = append(out, t)
	}
	return out, nil
}

func (b *bookList) key(t listTitle) int {
	if b.show {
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

func firstOf(l []listTitle, n int) []listTitle {
	if n > 0 && len(l) > n {
		return l[:n]
	}
	return l
}

// ListForArr is the answer to Radarr or Sonarr when they read a list that Audiograft hands over.
func (c *Ctx) ListForArr(token, id string, limit int) ([]map[string]any, error) {
	b := bookOf(id)
	if token != c.hookToken() || b == nil {
		return nil, errAccord
	}
	c.listSeen.Add(1)
	l, err := c.titlesOf(b)
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for _, t := range firstOf(l, limit) {
		if b.show {
			out = append(out, map[string]any{"title": t.Title, "tvdbId": t.TVDB})
		} else {
			out = append(out, map[string]any{"id": t.TMDB, "title": t.Title, "imdb_id": t.IMDB})
		}
	}
	return out, nil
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
		TMDB    int     `json:"tmdbId"`
		TVDB    int     `json:"tvdbId"`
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
	profiles, most := map[int]int{}, 0
	for _, r := range rows {
		if app == "sonarr" {
			r.TMDB, r.Size = r.TVDB, r.Stats.Size
		}
		n.ids[r.TMDB] = true
		if r.Size > 0 {
			total, held = total+r.Size, held+1
		}
		if profiles[r.Profile]++; profiles[r.Profile] > profiles[most] {
			most = r.Profile
		}
	}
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

// where finds a list of the book among those of the program (nil = it is not there).
func (n *libraryNow) where(b *bookList) map[string]any {
	for _, x := range n.lists {
		for _, f := range []string{"url", "baseUrl"} {
			if u, _ := fieldValue(x, f).(string); u != "" {
				u = strings.TrimSuffix(strings.TrimRight(u, "/"), "/json")
				if strings.HasSuffix(u, "/"+b.id()) {
					return x
				}
			}
		}
	}
	return nil
}

func (n *libraryNow) person(id int) map[string]any {
	for _, x := range n.lists {
		if x["implementation"] == "TMDbPersonImport" && fmt.Sprint(fieldValue(x, "personId")) == strconv.Itoa(id) {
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

// ------------------------------------------------------------ the page

// ListRow is a list as the page shows it.
type ListRow struct {
	ID   string `json:"id"`
	Name string `json:"label_key"`
	Sort string `json:"sort,omitempty"`
	N    int    `json:"n"`
	Show bool   `json:"show,omitempty"`
	In   bool   `json:"in,omitempty"`   // already in Radarr/Sonarr
	Mine bool   `json:"mine,omitempty"` // added from here: it can be taken out from here
}

const listsKey = "lists_added"

func (c *Ctx) addedLists() map[string]int { // list or person -> its number in Radarr/Sonarr
	m := map[string]int{}
	c.DB.KVGet(listsKey, &m)
	return m
}

// Lists is what the page begins with.
func (c *Ctx) Lists(fresh bool) map[string]any {
	have, added := map[string]*libraryNow{}, c.addedLists()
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
			b := &g.lists[i]
			n := have[b.app()]
			if n == nil {
				continue
			}
			x := n.where(b)
			rows = append(rows, ListRow{ID: b.id(), Name: b.name, Sort: b.sort, N: b.n, Show: b.show, In: x != nil, Mine: x != nil && added[b.id()] == jint(x, "id")})
		}
		if len(rows) > 0 {
			groups = append(groups, map[string]any{"id": g.id, "heading": g.title, "rows": rows})
		}
	}
	mine := []Person{}
	if n := have["radarr"]; n != nil {
		for k, id := range added {
			if pid, ok := strings.CutPrefix(k, "person|"); ok {
				parts := strings.SplitN(pid, "|", 3)
				v, _ := strconv.Atoi(parts[0])
				if x := n.person(v); x != nil && jint(x, "id") == id && len(parts) == 3 {
					mine = append(mine, Person{ID: v, Name: parts[2], Director: parts[1] == "d"})
				}
			}
		}
	}
	return map[string]any{"movies": have["radarr"] != nil, "series": have["sonarr"] != nil, "groups": groups, "followed": mine}
}

// ListAsk is a choice made on the page.
type ListAsk struct {
	IDs    []string `json:"ids"`
	People []Person `json:"people"`
	Limit  int      `json:"limit"`  // the first N of each list (0 = all of it)
	Search bool     `json:"search"` // look for the titles at once
}

// ListCount is what a choice would do.
type ListCount struct {
	Limit  int     `json:"limit"`
	Films  int     `json:"films"` // missing
	Series int     `json:"series"`
	GB     float64 `json:"gb"`   // about, from the average of what one has (0 = not known)
	Left   float64 `json:"left"` // GB on the drive afterwards
	Tight  bool    `json:"tight,omitempty"`
}

var listLimits = []int{25, 50, 100, 0}

// CountLists works out each limit for a choice.
func (c *Ctx) CountLists(q ListAsk) map[string]any {
	lists := map[string][]listTitle{}
	failed := []string{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for _, id := range q.IDs {
		b := bookOf(id)
		if b == nil {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			l, err := c.titlesOf(b)
			mu.Lock()
			defer mu.Unlock()
			if err != nil || len(l) == 0 {
				failed = append(failed, id)
				return
			}
			lists[id] = l
		}()
	}
	wg.Wait()
	have := map[string]*libraryNow{}
	free := map[string]float64{}
	for _, app := range []string{"radarr", "sonarr"} {
		if c.arrOn(app) {
			if n, err := c.libraryNow(app, false); err == nil {
				have[app] = n
				if n.free > 0 {
					free[app] = n.free
				}
			}
		}
	}
	keep := config.Float(c.Config(), "download.keep_free_gb")
	out := []ListCount{}
	totals := map[string]int{}
	for id, l := range lists {
		totals[id] = len(l)
	}
	for _, limit := range listLimits {
		miss := map[string]map[int]bool{"radarr": {}, "sonarr": {}}
		for id, l := range lists {
			b := bookOf(id)
			n := have[b.app()]
			if n == nil {
				continue
			}
			for _, t := range firstOf(l, limit) {
				if k := b.key(t); !n.ids[k] {
					miss[b.app()][k] = true
				}
			}
		}
		x := ListCount{Limit: limit, Films: len(miss["radarr"]), Series: len(miss["sonarr"])}
		known := true
		for app, m := range miss {
			if len(m) > 0 {
				known = known && have[app].avgGB > 0
				x.GB += float64(len(m)) * have[app].avgGB
			}
		}
		if !known {
			x.GB = 0
		}
		left := 0.0
		for _, f := range free { // the films and the series are often on the same drive: the smallest one is the safe one
			if left == 0 || f < left {
				left = f
			}
		}
		if left > 0 && x.GB > 0 {
			x.Left = left - x.GB
			x.Tight = x.Left < max(keep, 0.05*left)
		}
		out = append(out, x)
	}
	avg := map[string]float64{}
	for app, n := range have {
		avg[app] = roundTo(n.avgGB, 1)
	}
	slices.Sort(failed)
	return map[string]any{"counts": out, "totals": totals, "failed": failed, "avg": avg, "free": free}
}

// ------------------------------------------------------------ adding, taking out

func freeListName(name string, all []map[string]any) string {
	taken := func(n string) bool {
		return slices.ContainsFunc(all, func(x map[string]any) bool { s, _ := x["name"].(string); return strings.EqualFold(s, n) })
	}
	out := name
	for i := 2; taken(out); i++ {
		out = fmt.Sprintf("%s %d", name, i)
	}
	return out
}

func listBody(n *libraryNow, app, name string, search bool) map[string]any {
	y := map[string]any{"name": freeListName(name, n.lists), "tags": []any{}}
	keys := []string{"rootFolderPath", "qualityProfileId", "monitor", "minimumAvailability"}
	if app == "sonarr" {
		keys = []string{"rootFolderPath", "qualityProfileId", "shouldMonitor", "monitorNewItems", "seriesType", "seasonFolder", "language"}
	}
	for _, k := range keys {
		if v, ok := n.like[k]; ok {
			y[k] = v
		}
	}
	if app == "sonarr" {
		y["enableAutomaticAdd"], y["searchForMissingEpisodes"] = true, search
		if !search {
			y["shouldMonitor"], y["monitorNewItems"] = "none", "none"
		}
	} else {
		y["enabled"], y["enableAuto"], y["searchOnAdd"] = true, true, search
		if !search {
			y["monitor"] = "none"
		}
	}
	return y
}

// AddLists puts the choice in Radarr and Sonarr. from: the address the page is open at.
func (c *Ctx) AddLists(q ListAsk, from string) (done int, err error) {
	accordMu.Lock()
	defer accordMu.Unlock()
	if !slices.Contains(listLimits, q.Limit) {
		return 0, errAccord
	}
	added := c.addedLists()
	note := func(k string, made map[string]any, app string, n *libraryNow) {
		added[k] = jint(made, "id")
		c.DB.KVSet(listsKey, added) // (stopped in the middle: what was added is known)
		n.lists = append(n.lists, made)
		c.Logf("", "The list '%s' was added to %s", made["name"], programNames[app])
		done++
	}
	for _, id := range q.IDs {
		b := bookOf(id)
		if b == nil || !c.arrOn(b.app()) {
			continue
		}
		app := b.app()
		n, err := c.libraryNow(app, done == 0)
		if err != nil {
			return done, err
		}
		if n.like == nil {
			return done, fmt.Errorf("%s has no folder for its titles yet", programNames[app])
		}
		if n.where(b) != nil {
			continue
		}
		name := b.name
		if b.sort != "" {
			name += " (" + b.sort + ")"
		}
		y := listBody(n, app, name, q.Search)
		if q.Limit > 0 {
			y["name"] = freeListName(fmt.Sprintf("%s, first %d", name, q.Limit), n.lists)
		}
		made, err := c.postList(app, b, q.Limit, y, from)
		if err != nil {
			return done, fmt.Errorf("the list '%s' was refused by %s: %w", b.name, programNames[app], err)
		}
		note(id, made, app, n)
	}
	for _, p := range q.People {
		if p.ID <= 0 || !c.arrOn("radarr") {
			continue
		}
		n, err := c.libraryNow("radarr", done == 0)
		if err != nil {
			return done, err
		}
		if n.like == nil {
			return done, fmt.Errorf("%s has no folder for its titles yet", programNames["radarr"])
		}
		if n.person(p.ID) != nil {
			continue
		}
		role := map[bool]string{true: "d", false: "a"}[p.Director]
		y := listBody(n, "radarr", p.Name, q.Search)
		y["implementation"], y["configContract"] = "TMDbPersonImport", "TMDbPersonSettings"
		y["fields"] = []any{map[string]any{"name": "personId", "value": strconv.Itoa(p.ID)}, map[string]any{"name": "personCast", "value": !p.Director}, map[string]any{"name": "personCastDirector", "value": p.Director},
			map[string]any{"name": "personCastProducer", "value": false}, map[string]any{"name": "personCastSound", "value": false}, map[string]any{"name": "personCastWriting", "value": false}}
		var made map[string]any
		if err := c.Arr("radarr").Req("POST", "importlist", nil, y, 2*time.Minute, &made); err != nil {
			return done, fmt.Errorf("the list '%s' was refused by %s: %w", p.Name, programNames["radarr"], err)
		}
		note(fmt.Sprintf("person|%d|%s|%s", p.ID, role, p.Name), made, "radarr", n)
	}
	return done, nil
}

// postList adds a list of the book: straight from its site when Radarr takes it whole, through Audiograft otherwise.
func (c *Ctx) postList(app string, b *bookList, limit int, y map[string]any, from string) (made map[string]any, err error) {
	a := c.Arr(app)
	field := "url"
	y["implementation"], y["configContract"] = "RadarrListImport", "RadarrListSettings"
	if app == "sonarr" {
		field, y["implementation"], y["configContract"] = "baseUrl", "CustomImport", "CustomSettings"
	}
	post := func(at string) error {
		y["fields"] = []any{map[string]any{"name": field, "value": at}}
		made = nil
		return a.Req("POST", "importlist", nil, y, 2*time.Minute, &made) // (it reads the list before accepting it)
	}
	if limit == 0 && !b.show {
		return made, post(b.url())
	}
	if _, err := c.titlesOf(b); err != nil {
		return nil, err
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
		if err = post(fmt.Sprintf("%s/api/list/%s/%d/%s", base, c.hookToken(), limit, b.id())); err != nil {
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

// RemoveList takes out a list that was added from here. The titles stay.
func (c *Ctx) RemoveList(id string) error {
	accordMu.Lock()
	defer accordMu.Unlock()
	added := c.addedLists()
	app := "radarr"
	if b := bookOf(id); b != nil {
		app = b.app()
	} else { // a person: "person|12"
		for k := range added {
			if strings.HasPrefix(k, id+"|") {
				id = k
			}
		}
	}
	n, ok := added[id]
	if !ok || !c.arrOn(app) {
		return errAccord
	}
	err := c.Arr(app).Req("DELETE", "importlist/"+strconv.Itoa(n), nil, nil, accordWait, nil)
	var e *arr.Error
	if err != nil && !(errors.As(err, &e) && e.Code == 404) {
		return err
	}
	delete(added, id)
	c.DB.KVSet(listsKey, added)
	return nil
}
