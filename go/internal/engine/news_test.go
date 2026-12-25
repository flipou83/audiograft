//go:build cgo

package engine

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
)

func TestNewsNames(t *testing.T) {
	film := func(s string) []string { return newsKeysOf(Item{App: "radarr", Title: s}) }
	ep := func(s string) []string { return newsKeysOf(Item{App: "sonarr", Title: s}) }
	hit := func(a, b []string) bool {
		return slices.ContainsFunc(a, func(x string) bool { return slices.Contains(b, x) })
	}
	for _, x := range []struct {
		lib  []string
		name string
		want bool
	}{
		{film("Amélie (2001)"), "Amelie.2001.1080p.BluRay.x264-GRP", true},
		{film("Spider-Man: No Way Home (2021)"), "Spider-Man.No.Way.Home.2021.2160p.WEB-DL", true},
		{film("Ocean's Eleven (2001)"), "Oceans Eleven 2001 MULTi 1080p", true},
		{film("Blade Runner 2049 (2017)"), "Blade.Runner.2049.2017.2160p.UHD", true},
		{film("Blade Runner (1982)"), "Blade.Runner.2049.2017.2160p.UHD", false},
		{film("Heat (1995)"), "Heat.2013.1080p", false},
		{film("Heat (1995)"), "The.Heat.1995.1080p", false},
		{film("Cube (1997)"), "Cube.1080p.x264", false},
		{ep("The Office (US) S02E05"), "The.Office.US.S02E05.1080p.WEB", true},
		{ep("Doctor Who (2005) S01E10"), "Doctor.Who.S01E10.720p", true},
		{ep("Doctor Who (2005) S01E10"), "Doctor.Who.2005.S01E10.720p", true},
		{ep("Show S01E01"), "Show.S01E10.1080p", false},
		{ep("Show S01E01"), "Show.S01.COMPLETE.1080p", false},
	} {
		if hit(x.lib, newsKeysIn(x.name)) != x.want {
			t.Errorf("%v / %s: wanted %v (%v)", x.lib, x.name, x.want, newsKeysIn(x.name))
		}
	}
}

func TestNewsOfTheIndexers(t *testing.T) {
	c, f, _ := setup(t, nil)
	var mu sync.Mutex
	asked := map[string]int{}
	name := "Film.2000.DVDRip.AAC2.0.x264-OLD"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/api/v1/indexer":
			fmt.Fprint(w, `[{"id":1,"name":"A","enable":true,"protocol":"usenet","appProfileId":1,"supportsRss":true},{"id":2,"name":"Small limit","enable":true,"protocol":"usenet","appProfileId":2,"supportsRss":true},{"id":3,"name":"Torrents","enable":true,"protocol":"torrent","appProfileId":1}]`)
		case "/api/v1/appprofile":
			fmt.Fprint(w, `[{"id":1,"enableRss":true},{"id":2,"enableRss":false}]`)
		case "/api/v1/search":
			q := r.URL.Query()
			asked[q.Get("indexerIds")]++
			if q.Get("query") != "" || !reflect.DeepEqual(q["categories"], []string{"2000", "5000"}) {
				t.Error("one question for everything:", r.URL.RawQuery)
			}
			fmt.Fprintf(w, `[{"guid":%q,"title":%q,"size":3000000000,"protocol":"usenet","indexer":"A","indexerId":1,"downloadUrl":"http://x/nzb"},{"guid":"o","title":"Other.Film.2011.1080p","size":1,"protocol":"usenet","indexer":"A","indexerId":1,"downloadUrl":"http://x/2"}]`, name, name)
		default:
			fmt.Fprint(w, `[]`)
		}
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"prowlarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}, "auto_search": true, "search_confirmed": true})
	c.DB.UpdateItem("radarr:1", F{"status": "done", "note": "improved", "checked": 1234.0})
	w := NewWorker(c, Hooks{})
	c.setPreflight(Preflight{State: "ok"})
	before := *c.DB.GetItem("radarr:1")

	w.newsRound() // it brings nothing: the file stays exactly as it was
	it := *c.DB.GetItem("radarr:1")
	if it.Status != "done" || it.Note != before.Note || it.Checked != before.Checked || it.LastNames != before.LastNames || len(w.Pinned()) != 0 {
		t.Fatalf("nothing better, nothing changes: %+v", it)
	}
	if asked["1"] != 1 || asked["2"] != 0 || asked["3"] != 0 {
		t.Fatal("the indexers with RSS off, and what is never downloaded, are left alone:", asked)
	}
	if s := c.NewsState(); s.Read != 2 || s.Mine != 1 || s.Good != 0 || s.Asked != 1 {
		t.Fatalf("%+v", s)
	}
	parses := f.calls["parse"]
	w.newsRound() // the same versions again: not even looked at
	if f.calls["parse"] != parses || c.NewsState().Mine != 1 {
		t.Fatal("a version is only read once")
	}

	mu.Lock()
	name = "Film.2000.1080p.BluRay.TrueHD.Atmos.7.1.x264-NEW"
	mu.Unlock()
	w.newsRound()
	it = *c.DB.GetItem("radarr:1")
	if it.Status != "ready" || len(w.Pinned()) != 1 || c.NewsState().Good != 1 || f.calls["release"] != 0 {
		t.Fatalf("a better sound: the file goes first. %+v %v", it, w.Pinned())
	}
	found := false
	for _, r := range c.DB.ListReleases("radarr:1") {
		found = found || strings.Contains(r.Title, "-NEW")
	}
	if !found || len(w.running) != 0 {
		t.Fatal("the version is written down for the download step, and the file is let go")
	}

	_ = c.Cfg.Update(config.Map{"search": config.Map{"news": false}})
	if w.newsAllowed() {
		t.Fatal("it can be switched off")
	}
}
