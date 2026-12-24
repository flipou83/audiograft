//go:build cgo

package engine

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/flipou83/audiograft/internal/arr"
	"github.com/flipou83/audiograft/internal/config"
)

func TestIndexerReport(t *testing.T) {
	c, _ := newTestCtx(t)
	for i := 0; i < 10; i++ {
		k := fmt.Sprintf("radarr:%d", i)
		c.DB.UpsertItem(k, F{"app": "radarr", "title": k})
		title := fmt.Sprintf("Film.%d.2020.1080p-GRP", i)
		_ = c.DB.x("INSERT INTO sources_used(item_key,title,ts,release,indexer,protocol,size_gb,gives,outcome) VALUES(?,?,?,?,?,?,?,?,?)", k, k, Now(), title, "Geek", "usenet", 5.0, "[]", "applied")
		c.DB.SaveRelease(k, Rel{GUID: "a", Title: title, Indexer: "Geek", Protocol: "usenet", Size: 5 << 30})
		if i < 9 {
			c.DB.SaveRelease(k, Rel{GUID: "b", Title: title + "-xpost", Indexer: "Spottarr", Protocol: "usenet", Size: 5 << 30})
		}
		c.DB.SaveRelease(k, Rel{GUID: "c", Title: "Film.other-X", Indexer: "Noise", Protocol: "usenet", Size: 5 << 30})
	}
	r := c.Indexers()
	if r.Used != 10 || len(r.Best) != 1 || r.Best[0] != "Geek" || r.BestPct != 100 {
		t.Fatalf("%+v", r)
	}
	for _, x := range r.Rows {
		if x.Name == "Spottarr" && (x.Had != 9 || x.Pct != 90 || x.Gave != 0) || x.Name == "Geek" && (x.Only != 1 || x.Gave != 10) || x.Name == "Noise" {
			t.Errorf("%+v", x)
		}
	}
	if !strings.Contains(r.Text(), "Spottarr: had 9 (90 %)") {
		t.Error(r.Text())
	}
}

// Only Usenet is downloaded: the torrent sites are not asked, except the one at home. The extra searches stop at home
// when the answer is there.
func TestLocalIndexersFirst(t *testing.T) {
	c, _ := newTestCtx(t)
	var mu sync.Mutex
	asked := map[string]int{}
	french := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/indexer":
			fmt.Fprint(w, `[{"id":1,"name":"Spottarr","enable":true,"protocol":"usenet","fields":[{"name":"baseUrl","value":"http://192.168.1.19:8383"}]},
				{"id":2,"name":"Geek","enable":true,"protocol":"usenet","fields":[{"name":"baseUrl","value":"https://api.geek.info"}]},
				{"id":3,"name":"bitmagnet","enable":true,"protocol":"torrent","fields":[{"name":"baseUrl","value":"http://bitmagnet:3333/torznab"}]},
				{"id":4,"name":"PirateBay","enable":true,"protocol":"torrent","fields":[{"name":"baseUrl","value":"https://tpb.org"}]}]`)
		case "/api/v1/search":
			id := r.URL.Query().Get("indexerIds")
			mu.Lock()
			asked[id]++
			mu.Unlock()
			if id == "1" && french {
				fmt.Fprint(w, `[{"guid":"g1","title":"Film 2020 TRUEFRENCH 1080p-GRP","size":5000000000,"protocol":"usenet","indexer":"Spottarr"}]`)
				return
			}
			fmt.Fprint(w, `[]`)
		case "/api/v3/delayprofile":
			fmt.Fprint(w, `[]`)
		default:
			fmt.Fprint(w, `{}`)
		}
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"prowlarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}, "radarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"},
		"sabnzbd": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}, "search": config.Map{"protocol_priority": "usenet_only"}})
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "Film (2020)"})
	if _, n, err := c.askProwlarr("radarr:1", "Film 2020", false); err != nil || n != 4 {
		t.Fatal(n, err)
	}
	if asked["1"] != 1 || asked["2"] != 1 || asked["3"] != 1 || asked["4"] != 0 {
		t.Fatalf("%v", asked)
	}
	item := *c.DB.GetItem("radarr:1")
	yes := func(l []Rel) bool { return true }
	c.tierSearch("radarr:1", item, tier{"x", []string{"Film 2020 VFF", "Film 2020 MULTI"}}, yes)
	if asked["1"] != 2 || asked["2"] != 1 {
		t.Fatalf("the sites were asked although the answer was at home: %v", asked)
	}
	french = false
	c.tierSearch("radarr:1", item, tier{"x", []string{"Film 2020 VFF"}}, yes)
	if asked["1"] != 3 || asked["2"] != 2 {
		t.Fatalf("%v", asked)
	}
	c.saveSpeeds()
	if len(c.Indexers().Rows) < 3 {
		t.Fatal("the answers are not measured")
	}
	_ = arr.Item{}
}
