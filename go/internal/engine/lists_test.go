//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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

func TestListsAreCountedAddedAndTakenOut(t *testing.T) {
	c, f := harmonyCtx(t)
	host := listHost
	defer func() { listHost = host }()
	asked := 0
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		l := []any{}
		for i := 1; i <= 60; i++ {
			x := map[string]any{"id": i, "title": fmt.Sprint("T", i), "imdb_id": "tt1", "tvdbid": 1000 + i}
			if i == 2 {
				x["tvdbid"] = nil
			}
			l = append(l, x)
		}
		if strings.Contains(r.URL.Path, "horror") {
			w.WriteHeader(500)
			return
		}
		_ = json.NewEncoder(w).Encode(l)
	}))
	defer site.Close()
	listHost = site.URL
	_ = c.Cfg.Update(config.Map{"sonarr": config.Map{"enabled": true, "url": f.URL, "api_key": "k"}})
	// ten films of 10 GB are there already, and 1000 GB are free
	for i := 1; i <= 10; i++ {
		f.rows["movie"] = append(f.rows["movie"], map[string]any{"id": i, "tmdbId": i, "sizeOnDisk": 10 * GB, "qualityProfileId": 1.0})
	}
	f.rows["series"] = []map[string]any{{"id": 1.0, "tvdbId": 1001, "statistics": map[string]any{"sizeOnDisk": 50 * GB}}}
	f.rows["rootfolder"] = []map[string]any{{"id": 1.0, "path": "/films/", "freeSpace": 1000 * GB}}
	f.rows["importlist"] = []map[string]any{{"id": 1.0, "name": "A", "enabled": true, "rootFolderPath": "/films", "qualityProfileId": 35.0, "minimumAvailability": "released", "monitor": "movieOnly", "shouldMonitor": "recent", "seriesType": "standard"}}
	f.rows["credit"] = []map[string]any{}
	for i := 1; i <= 3; i++ {
		f.rows["credit"] = append(f.rows["credit"], map[string]any{"personName": "Léa Seydoux", "personTmdbId": 7, "movieMetadataId": i, "type": "cast", "order": 1},
			map[string]any{"personName": "D V", "personTmdbId": 9, "movieMetadataId": i, "type": "crew", "job": "Director"}, map[string]any{"personName": "Once", "personTmdbId": 100 + i, "movieMetadataId": i, "type": "cast"})
	}
	film, serie, bad := "snoak/action-movies", "snoak/action-shows", "snoak/horror-movies"
	r := c.CountLists(ListAsk{IDs: []string{film, "snoak/comedy-movies", serie, bad, "who/knows"}})
	got := r["counts"].([]ListCount)
	if x := got[0]; x.Limit != 25 || x.Films != 15 || x.Series != 24 || x.GB != 15*10+24*50 || !x.Tight || x.Left != 1000-x.GB {
		t.Fatal(got)
	}
	if x := got[3]; x.Films != 50 || x.Series != 58 {
		t.Fatal(got)
	}
	if fmt.Sprint(r["failed"]) != "["+bad+"]" {
		t.Fatal(r["failed"])
	}
	n := asked
	if c.CountLists(ListAsk{IDs: []string{film}}); asked != n {
		t.Fatal("read again")
	}
	// the people of the library
	if l := c.People("lea s"); len(l) != 1 || l[0].Films != 3 || len(c.People("")) != 2 {
		t.Fatal(l, c.People(""))
	}
	// Radarr reads what Audiograft hands over
	me := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/list/"), "/")
		var lim int
		_, _ = fmt.Sscan(p[1], &lim)
		l, err := c.ListForArr(p[0], p[2]+"/"+p[3], lim)
		if err != nil {
			w.WriteHeader(502)
			return
		}
		_ = json.NewEncoder(w).Encode(l)
	}))
	defer me.Close()
	t.Setenv("AUDIOGRAFT_PORT", "1")
	if _, err := c.AddLists(ListAsk{IDs: []string{film}, Limit: 50}, "http://127.0.0.1:1"); err == nil {
		t.Fatal("nobody hands it over")
	}
	done, err := c.AddLists(ListAsk{IDs: []string{film, serie}, People: []Person{{ID: 9, Name: "D V", Director: true}}, Limit: 50, Search: true}, me.URL)
	if err != nil || done != 3 {
		t.Fatal(done, err)
	}
	l := f.rows["importlist"]
	if x := l[1]; x["name"] != "Action (Popular), first 50" || x["rootFolderPath"] != "/films" || x["searchOnAdd"] != true || !strings.HasSuffix(fieldValue(x, "url").(string), "/50/"+film) {
		t.Fatal(x)
	}
	if x := l[2]; x["implementation"] != "CustomImport" || x["searchForMissingEpisodes"] != true || x["shouldMonitor"] != "recent" {
		t.Fatal(x)
	}
	if x := l[3]; x["implementation"] != "TMDbPersonImport" || fieldValue(x, "personId") != "9" || fieldValue(x, "personCastDirector") != true || fieldValue(x, "personCast") != false {
		t.Fatal(x)
	}
	// whole and without a search: straight from the site, and nothing is watched
	if _, err = c.AddLists(ListAsk{IDs: []string{film, "snoak/comedy-movies"}}, me.URL); err != nil || len(f.rows["importlist"]) != 5 {
		t.Fatal(err, len(f.rows["importlist"]))
	}
	if x := f.rows["importlist"][4]; x["monitor"] != "none" || x["searchOnAdd"] != false || !strings.HasPrefix(fieldValue(x, "url").(string), site.URL) {
		t.Fatal(x)
	}
	b, _ := json.Marshal(c.Lists(true))
	if s := string(b); strings.Count(s, `"mine":true`) != 3 || !strings.Contains(s, `"followed":[{"id":9`) {
		t.Fatal(strings.Count(s, `"mine":true`), s[len(s)-200:])
	}
	for _, id := range []string{film, "person|9"} {
		if err := c.RemoveList(id); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.rows["importlist"]) != 3 || c.RemoveList(film) == nil || c.RemoveList("snoak/top-1980s-movies") == nil {
		t.Fatal(f.rows["importlist"])
	}
	if _, err := c.ListForArr("wrong", film, 5); err == nil {
		t.Fatal("anyone could read")
	}
}
