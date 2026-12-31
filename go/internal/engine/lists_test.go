//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
)

func TestTheBookOfLists(t *testing.T) {
	seen, n := map[string]bool{}, 0
	for _, g := range listBook {
		for _, b := range g.lists {
			if seen[b.id()] || b.n <= 0 || b.name == "" || strings.ContainsAny(b.slug, " /_") {
				t.Error("wrong or twice:", b)
			}
			seen[b.id()] = true
			n++
		}
	}
	if n < 100 {
		t.Error("too few", n)
	}
}

// listCtx: Radarr and Sonarr, a site of lists and the site of the ratings.
func listCtx(t *testing.T) (c *Ctx, f *fakeArr, extra map[string][]any) {
	c, f = harmonyCtx(t)
	host, films, pause := listHost, filmsHost, ratingPause
	t.Cleanup(func() { listHost, filmsHost, ratingPause = host, films, pause })
	ratingPause = 30 * time.Millisecond
	extra = map[string][]any{}
	film := func(i int) map[string]any {
		return map[string]any{"id": i, "title": fmt.Sprint("T", i), "imdb_id": "tt1", "tvdbid": 1000 + i}
	}
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/movie/bulk" {
			var ids []int
			_ = json.NewDecoder(r.Body).Decode(&ids)
			l := []any{}
			for _, i := range ids {
				if i == 40 { // nobody knows it
					continue
				}
				m := map[string]any{"Imdb": map[string]any{"Count": 1000 * i, "Value": float64(i) / 10}, "Tmdb": map[string]any{"Count": 90, "Value": 5.0}, "RottenTomatoes": map[string]any{"Value": 100 - i}, "Metacritic": map[string]any{"Value": 50}}
				if i == 59 { // no critic has seen it
					delete(m, "RottenTomatoes")
					delete(m, "Metacritic")
				}
				g := []string{"Action"}
				if i%2 == 0 {
					g = []string{"Horror", "Drama"}
				}
				l = append(l, map[string]any{"TmdbId": i, "Title": fmt.Sprint("Film ", i), "Year": 1960 + i, "Genres": g, "MovieRatings": m, "InCinema": fmt.Sprintf("%d-05-01T00:00:00Z", 1960+i)})
			}
			_ = json.NewEncoder(w).Encode(l)
			return
		}
		if strings.Contains(r.URL.Path, "horror") {
			w.WriteHeader(500)
			return
		}
		l := []any{}
		for i := 1; i <= 60; i++ {
			l = append(l, film(i))
		}
		_ = json.NewEncoder(w).Encode(append(l, extra["films"]...))
	}))
	t.Cleanup(site.Close)
	listHost, filmsHost = site.URL, site.URL
	_ = c.Cfg.Update(config.Map{"sonarr": config.Map{"enabled": true, "url": f.URL, "api_key": "k"}})
	// ten films of 10 GB are there already, and 1000 GB are free
	for i := 1; i <= 10; i++ {
		f.rows["movie"] = append(f.rows["movie"], map[string]any{"id": i, "tmdbId": i, "title": fmt.Sprint("T", i), "sizeOnDisk": 10 * GB, "qualityProfileId": 1.0})
	}
	f.rows["series"] = []map[string]any{{"id": 1.0, "tvdbId": 1001, "statistics": map[string]any{"sizeOnDisk": 50 * GB}}}
	for i := 1; i <= 60; i++ {
		f.rows["series/lookup"] = append(f.rows["series/lookup"], map[string]any{"tvdbId": 1000 + i, "title": fmt.Sprint("S", i), "year": 1990, "genres": []string{"Drama"}, "ratings": map[string]any{"votes": 500, "value": float64(i) / 10}})
	}
	f.rows["rootfolder"] = []map[string]any{{"id": 1.0, "path": "/films/", "freeSpace": 1000 * GB}}
	f.rows["importlist"] = []map[string]any{{"id": 1.0, "name": "A", "enabled": true, "enableAuto": true, "rootFolderPath": "/films", "qualityProfileId": 35.0, "minimumAvailability": "released", "monitor": "movieOnly", "shouldMonitor": "recent", "seriesType": "standard"},
		{"id": 2.0, "name": "Action whole", "enabled": true, "enableAuto": true, "rootFolderPath": "/films", "implementation": "RadarrListImport", "fields": fields("url", site.URL+"/lists/snoak/action-movies/json")}}
	f.rows["importlist/movie"] = []map[string]any{{"tmdbId": 500, "title": "Listed", "year": 1995, "genres": []string{"Comedy"}, "lists": []int{1}, "ratings": map[string]any{"imdb": map[string]any{"votes": 90000, "value": 7.7}, "trakt": map[string]any{"votes": 900, "value": 8.7}, "metacritic": map[string]any{"value": 60}, "rottenTomatoes": map[string]any{"value": 81}}}}
	return
}

func found(t *testing.T, c *Ctx, r ListRule) map[string]any {
	t.Helper()
	r.Sort = or(r.Sort, "public")
	for range 200 {
		m, err := c.FindTitles(r, 100)
		if err != nil {
			t.Fatal(err)
		}
		if m["left_to_read"] == 0 {
			return m
		}
		if m["trouble"] != "" {
			t.Fatal(m["trouble"])
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the ratings never come")
	return nil
}

func rowIDs(m map[string]any) (l []int) {
	for _, x := range m["rows"].([]FoundRow) {
		l = append(l, x.ID)
	}
	return
}

func TestTitlesAreChosenByRating(t *testing.T) {
	c, _, _ := listCtx(t)
	film := "snoak/action-movies"
	m := found(t, c, ListRule{Lists: []string{film, "snoak/horror-movies"}, PubBy: []string{"imdb"}})
	if m["all"] != 60 || m["pass"] != 60 || m["had"] != 10 || m["add"] != 50 || m["gb"] != 500.0 || m["remains"] != 500.0 || m["tight"] == true || fmt.Sprint(m["failed"]) != "[snoak/horror-movies]" {
		t.Fatal(m)
	}
	if l := rowIDs(m); len(l) != 50 || l[0] != 60 {
		t.Fatal(l)
	}
	try := func(want string, r ListRule) {
		t.Helper()
		r.Lists = []string{film}
		if got := fmt.Sprint(rowIDs(found(t, c, r))); got != want {
			t.Error(got, "and not", want)
		}
	}
	try("[60 59 58]", ListRule{Public: 5.8, PubBy: []string{"imdb"}})
	try("[]", ListRule{Public: 5.8, PubBy: []string{"tmdb"}})
	try("[59 60]", ListRule{Public: 5.45, PubBy: []string{"imdb", "tmdb"}}) // (6.0+5.0)/2 and (5.9+5.0)/2
	try("[11 12]", ListRule{Critic: 8.8, CritBy: []string{"tomato"}, Sort: "critics"})
	try("[11 12]", ListRule{Critic: 6.9, CritBy: []string{"tomato", "meta"}, Sort: "critics"}) // the mean of 8.9 and 5.0
	try("[60 59 58 57]", ListRule{Public: 9, Fame: 57000, Sort: "popular"})                    // everybody has seen them
	try("[60 59 58 57 56]", ListRule{Part: 10, Sort: "new"})
	try("[60 58 56]", ListRule{From: 2015, Genres: []string{"Horror"}})
	try("[59 57 55]", ListRule{From: 2015, No: []string{"Drama"}})
	try("[12 11]", ListRule{From: 1970, To: 1972})
	// one set aside gives its place to the next
	m = found(t, c, ListRule{Lists: []string{film}, Part: 10, Sort: "new", Out: []int{59}})
	if fmt.Sprint(rowIDs(m)) != "[60 59 58 57 56 55]" || m["add"] != 5 || m["fit"] != 49 {
		t.Fatal(rowIDs(m), m["add"], m["fit"])
	}
	// a list of Radarr, by what Radarr has read; its ratings come with it
	m = found(t, c, ListRule{Lists: []string{"radarr|1"}, Public: 8.2, Critic: 7})
	if x := m["rows"].([]FoundRow); len(x) != 1 || x[0].Public != 8.2 || x[0].Critic != 7 || x[0].Title != "Listed" {
		t.Fatal(x)
	}
	m = found(t, c, ListRule{Show: true, Lists: []string{"snoak/action-shows"}, Public: 5.9, Critic: 9})
	if fmt.Sprint(rowIDs(m)) != "[1060 1059]" || m["gb"] != 100.0 {
		t.Fatal(m)
	}
	// known again after a restart
	c.lists.rated = nil
	if n, _ := c.rate("radarr", []int{60, 40, 500}); n != 0 {
		t.Fatal(n)
	}
	for _, r := range []ListRule{{Sort: "public"}, {Lists: []string{film}, Sort: "x"}, {Lists: []string{film}, Sort: "new", Public: 11}} {
		if _, err := c.FindTitles(r, 5); err == nil {
			t.Fatal(r)
		}
	}
}

func TestAListOfOnesOwnLives(t *testing.T) {
	c, f, extra := listCtx(t)
	me := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/list/"), "/")
		l, err := c.ListForArr(p[0], p[1])
		if err != nil {
			w.WriteHeader(502)
			return
		}
		_ = json.NewEncoder(w).Encode(l)
	}))
	defer me.Close()
	t.Setenv("AUDIOGRAFT_PORT", "1")
	film := "snoak/action-movies"
	r := ListRule{Name: "The best", Lists: []string{film, "radarr|1"}, Public: 5.8, PubBy: []string{"imdb"}, Sort: "public", Search: true}
	if err := c.SaveRule(r, "http://127.0.0.1:1"); err == nil || len(c.rules()) != 0 {
		t.Fatal("nobody hands it over", c.rules())
	}
	if err := c.SaveRule(r, me.URL); err != nil {
		t.Fatal(err)
	}
	l := f.rows["importlist"]
	if x := l[2]; len(l) != 3 || x["name"] != "The best" || x["rootFolderPath"] != "/films" || x["searchOnAdd"] != true || x["monitor"] != "movieOnly" {
		t.Fatal(l)
	}
	if l[0]["enableAuto"] != false || l[1]["enableAuto"] != false || l[1]["enabled"] != true { // it takes their place
		t.Fatal(l)
	}
	if !slices.Contains(f.calls, "POST command") {
		t.Fatal(f.calls)
	}
	rule := c.rules()[0]
	given := func() string {
		x, err := c.ListForArr(c.hookToken(), rule.ID)
		if err != nil {
			t.Fatal(err)
		}
		ids := []int{}
		for _, y := range x {
			ids = append(ids, y["id"].(int))
		}
		slices.Sort(ids)
		return fmt.Sprint(ids)
	}
	// those that pass, and those of the lists that were there already (Radarr must not think that they are gone)
	if s := given(); s != "[1 2 3 4 5 6 7 8 9 10 58 59 60 500]" {
		t.Fatal(s)
	}
	// a new title that passes enters by itself, once; one that no longer passes stays
	n := len(f.calls)
	c.followRules()
	if len(f.calls) != n {
		t.Fatal("nothing new", f.calls[n:])
	}
	extra["films"] = []any{map[string]any{"id": 70, "title": "New"}, map[string]any{"id": 3000, "title": "Bad"}}
	c.keepRated("radarr", []Rated{{ID: 3000, Title: "Bad", Marks: marks{"imdb": 2}, Votes: 900}})
	c.lists.titles = nil
	c.followRules()
	if s := given(); s != "[1 2 3 4 5 6 7 8 9 10 58 59 60 70 500]" || len(f.calls) != n+1 {
		t.Fatal(s, f.calls[n:])
	}
	// changed: harder, and nothing is looked for
	rule = c.rules()[0]
	rule.Public, rule.Search, rule.Name = 9, false, "The very best"
	if err := c.SaveRule(rule, me.URL); err != nil {
		t.Fatal(err)
	}
	if x := f.rows["importlist"][2]; x["name"] != "The very best" || x["monitor"] != "none" || x["searchOnAdd"] != false || len(f.rows["importlist"]) != 3 || len(c.rules()) != 1 {
		t.Fatal(x)
	}
	if s := given(); !strings.Contains(s, " 58 59 60 70 500]") {
		t.Fatal(s)
	}
	// the page
	b, _ := json.Marshal(c.Lists(true))
	if s := string(b); !strings.Contains(s, `"called":"Action whole"`) || strings.Contains(s, `"id":"radarr|101"`) || !strings.Contains(s, `"name":"The very best"`) || strings.Contains(s, `"given"`) || strings.Contains(s, `"gone"`) || strings.Contains(s, `"lost"`) {
		t.Fatal(s[:600])
	}
	if err := c.SetListAuto("radarr|1", true); err != nil || f.rows["importlist"][0]["enableAuto"] != true {
		t.Fatal(err)
	}
	// one of its lists is down: what it held is still handed over, or Radarr could tidy those films away
	whole, host := given(), listHost
	c.lists.titles = nil
	listHost = "http://127.0.0.1:1"
	if s := given(); s != whole {
		t.Fatal(s, "and not", whole)
	}
	listHost = host
	// its lists are down: an error, and Radarr keeps what it has
	c.lists.titles, c.lists.arr = nil, arrListed{}
	listHost = "http://127.0.0.1:1"
	f.rows["importlist/movie"] = nil
	if _, err := c.ListForArr(c.hookToken(), rule.ID); err == nil {
		t.Fatal("no error")
	}
	if _, err := c.ListForArr("wrong", rule.ID); err == nil {
		t.Fatal("anyone could read")
	}
	if err := c.RemoveRule(rule.ID); err != nil || len(f.rows["importlist"]) != 2 || len(c.rules()) != 0 || c.RemoveRule(rule.ID) == nil {
		t.Fatal(err)
	}
}

func TestTheFilmsOfAPerson(t *testing.T) {
	c, f, _ := listCtx(t)
	f.rows["credit"] = []map[string]any{}
	for i := 1; i <= 3; i++ {
		f.rows["credit"] = append(f.rows["credit"], map[string]any{"personName": "Léa Seydoux", "personTmdbId": 7, "movieMetadataId": i, "type": "cast", "order": 1},
			map[string]any{"personName": "D V", "personTmdbId": 9, "movieMetadataId": i, "type": "crew", "job": "Director"}, map[string]any{"personName": "Once", "personTmdbId": 100 + i, "movieMetadataId": i, "type": "cast"})
	}
	if l := c.People("lea s"); len(l) != 1 || l[0].Films != 3 || len(c.People("")) != 2 {
		t.Fatal(l, c.People(""))
	}
	f.next = 41
	f.rows["importlist/movie"][0]["lists"] = []int{1, 42}
	id, err := c.FollowPerson(Person{ID: 9, Name: "D V", Director: true})
	if err != nil || id != "radarr|42" {
		t.Fatal(id, err)
	}
	if x := f.rows["importlist"][2]; x["implementation"] != "TMDbPersonImport" || x["enableAuto"] != false || fieldValue(x, "personId") != "9" || fieldValue(x, "personCastDirector") != true || fieldValue(x, "personCast") != false {
		t.Fatal(x)
	}
	if again, err := c.FollowPerson(Person{ID: 9, Name: "D V", Director: true}); err != nil || again != id || len(f.rows["importlist"]) != 3 {
		t.Fatal(again, err)
	}
	if m := found(t, c, ListRule{Lists: []string{id}}); m["add"] != 1 {
		t.Fatal(m)
	}
}

func TestEachListHasItsTag(t *testing.T) {
	for name, want := range map[string]string{"Horror + Drame ★ 6,0": "list-horror-drame-6-0", "Été à l'Œuvre!": "list-ete-a-l-uvre", "  --": "list", "映画": "list", strings.Repeat("ab ", 30): "list-" + strings.Trim(strings.Repeat("ab-", 13), "-") + "-a"} {
		if got := tagLabel(name); got != want && name != "Été à l'Œuvre!" || !strings.HasPrefix(got, "list") || strings.Trim(got, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" || strings.HasSuffix(got, "-") {
			t.Error(name, got)
		}
	}
	c, f, _ := listCtx(t)
	me := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/list/"), "/")
		l, err := c.ListForArr(p[0], p[1])
		if err != nil {
			w.WriteHeader(502)
			return
		}
		_ = json.NewEncoder(w).Encode(l)
	}))
	defer me.Close()
	t.Setenv("AUDIOGRAFT_PORT", "1")
	f.rows["tag"] = []map[string]any{{"id": 1.0, "label": "list-best"}} // somebody else's
	r := ListRule{Name: "Best", Lists: []string{"snoak/action-movies"}, Public: 5.8, PubBy: []string{"imdb"}, Sort: "public", Search: true}
	if c.SaveRule(r, "http://127.0.0.1:1") == nil || len(f.rows["tag"]) != 1 {
		t.Fatal("a tag for nothing", f.rows["tag"])
	}
	if err := c.SaveRule(r, me.URL); err != nil {
		t.Fatal(err)
	}
	tags := func() string { return fmt.Sprint(f.rows["importlist"][2]["tags"]) }
	rule := c.rules()[0]
	if rule.Label != "list-best-2" || len(f.rows["tag"]) != 2 || tags() != fmt.Sprintf("[%d]", rule.Tag) {
		t.Fatal(rule.Label, f.rows["tag"], tags())
	}
	// one of its films has come; the list gets another name, and somebody has put a tag of his own on it
	f.rows["movie"] = append(f.rows["movie"], map[string]any{"id": 77.0, "tmdbId": 60, "sizeOnDisk": 10 * GB}, map[string]any{"id": 78.0, "tmdbId": 59, "sizeOnDisk": 10 * GB})
	f.rows["importlist"][2]["tags"] = []any{5, rule.Tag}
	rule.Name = "Very best"
	if err := c.SaveRule(rule, me.URL); err != nil {
		t.Fatal(err)
	}
	if now := c.rules()[0]; now.Tag != rule.Tag || now.Label != "list-very-best" || f.rows["tag"][1]["label"] != "list-very-best" || tags() != fmt.Sprintf("[5 %d]", rule.Tag) {
		t.Fatal(now, f.rows["tag"], tags())
	}
	if l := f.rows["movie"]; fmt.Sprint(l[10]["tags"]) != fmt.Sprintf("[%d]", rule.Tag) || l[0]["tags"] != nil {
		t.Fatal("the films that came, and no other", l)
	}
	given := func() string {
		x, err := c.ListForArr(c.hookToken(), rule.ID)
		if err != nil {
			t.Fatal(err)
		}
		ids := []int{}
		for _, y := range x {
			if id := y["id"].(int); id > 10 {
				ids = append(ids, id)
			}
		}
		slices.Sort(ids)
		return fmt.Sprint(ids)
	}
	if s := given(); s != "[58 59 60]" {
		t.Fatal(s)
	}
	// both are deleted there: they do not come back, and no other takes their place
	f.rows["movie"] = f.rows["movie"][:10]
	if s := given(); s != "[58]" {
		t.Fatal(s)
	}
	if m := found(t, c, c.rules()[0]); m["add"] != 1 {
		t.Fatal(m)
	}
	// added again by hand: it is like any other
	f.rows["movie"] = append(f.rows["movie"], map[string]any{"id": 79.0, "tmdbId": 60, "sizeOnDisk": 10 * GB})
	if s := given(); s != "[58 60]" || fmt.Sprint(c.rules()[0].Gone) != "[59]" {
		t.Fatal(s, c.rules()[0].Gone)
	}
	// no tag wanted any more: his own stays
	rule = c.rules()[0]
	rule.NoTag = true
	if err := c.SaveRule(rule, me.URL); err != nil || tags() != "[5]" {
		t.Fatal(err, tags())
	}
	// a list made before there were tags gets one by itself
	c.changeRule(rule.ID, func(o *ListRule) *ListRule { o.NoTag, o.Tag, o.Label = false, 0, ""; return o })
	c.followRules()
	if now := c.rules()[0]; now.Tag == 0 || now.Label != "list-very-best-2" || tags() != fmt.Sprintf("[5 %d]", now.Tag) {
		t.Fatal(now, tags())
	}
}

// A series that Sonarr could not look up for a moment is asked for again: it was noted as unknown for three weeks.
func TestASeriesThatCouldNotBeReadIsAskedAgain(t *testing.T) {
	c, _ := newTestCtx(t)
	broken := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Query().Get("term"), "tvdb:")
		if id == "2" && broken {
			w.WriteHeader(400)
			return
		}
		if id == "3" {
			fmt.Fprint(w, "[]")
			return
		}
		fmt.Fprintf(w, `[{"tvdbId":%s,"title":"Show","firstAired":"2001-01-01","ratings":{"votes":900,"value":8}}]`, id)
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"sonarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
	left := func() int {
		n, _ := c.rate("sonarr", []int{1, 2, 3})
		for range 500 {
			c.lists.mu.Lock()
			busy := c.lists.rated["sonarr"].busy
			c.lists.mu.Unlock()
			if !busy {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		n, _ = c.rate("sonarr", []int{1, 2, 3})
		return n
	}
	if n := left(); n != 1 {
		t.Fatal("the one that failed is still wanted, the unknown one is not:", n)
	}
	broken = false
	left()
	if n := left(); n != 0 {
		t.Fatal(n)
	}
}
