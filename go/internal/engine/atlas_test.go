//go:build cgo

package engine

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
)

func TestTheMapOfTheLibrary(t *testing.T) {
	c, f, _ := setup(t, nil)
	var mu sync.Mutex
	asked := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/api/v1/indexer":
			fmt.Fprint(w, `[{"id":1,"name":"Spottarr","enable":true,"protocol":"usenet","fields":[{"name":"baseUrl","value":"http://192.168.1.19:8383"}]},
				{"id":2,"name":"Geek","enable":true,"protocol":"usenet","fields":[{"name":"baseUrl","value":"https://api.geek.info"}]},
				{"id":3,"name":"bitmagnet","enable":true,"protocol":"torrent","fields":[{"name":"baseUrl","value":"http://bitmagnet:3333/torznab"}]}]`)
		case "/api/v1/search":
			id, q := r.URL.Query().Get("indexerIds"), r.URL.Query().Get("query")
			asked[id]++
			switch {
			case id == "1" && strings.HasPrefix(q, "Film 2000"):
				fmt.Fprint(w, `[{"guid":"a","title":"Film.2000.1080p.BluRay.TrueHD.Atmos.7.1.x264-NEW","size":9000000000,"protocol":"usenet","indexer":"Spottarr","indexerId":1,"downloadUrl":"http://x/1"},{"guid":"b","title":"Something without a year","size":1,"protocol":"usenet","indexer":"Spottarr"}]`)
			case id == "3" && strings.HasPrefix(q, "Torrent Only"):
				fmt.Fprint(w, `[{"guid":"c","title":"Torrent.Only.2001.1080p.BluRay.DTS-HD.MA.5.1.x264-T","size":9000000000,"protocol":"torrent","indexer":"bitmagnet","indexerId":3,"magnetUrl":"magnet:x"}]`)
			default:
				fmt.Fprint(w, `[]`)
			}
		default:
			fmt.Fprint(w, `[]`)
		}
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"prowlarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
	now := `{"duration":5400,"video":{"codec":"h264","res":"sd","hdr":"sdr","kbps":900},"audio":[{"cls":"ac3","lang":"eng","channels":6,"bitrate":448000}]}`
	c.DB.UpdateItem("radarr:1", F{"current": now, "status": "wanted", "note": "waiting"})
	c.DB.UpsertItem("radarr:2", F{"app": "radarr", "arr_id": 1, "title": "Torrent Only (2001)", "path": "/x/t.mkv", "current": now, "status": "done", "orig_lang": "eng"})
	c.DB.UpsertItem("radarr:3", F{"app": "radarr", "arr_id": 1, "title": "Nowhere (2002)", "path": "/x/n.mkv", "current": now, "status": "wanted", "orig_lang": "eng"})
	w := NewWorker(c, Hooks{})
	w.atlasRound(0)
	if asked["2"] != 0 || asked["1"] != 3 || asked["3"] != 3 {
		t.Fatal("only the indexers at home are asked:", asked)
	}
	s := c.AtlasState()
	if s.Mapped != 3 || s.Better != 1 || s.Other != 1 || s.Blank != 1 || len(s.Best) != 2 || s.Best[0].Title != "Film (2000)" || !strings.Contains(s.Best[0].From, "Spottarr") || s.Best[0].Gain <= 0 || !s.Best[1].Other {
		t.Fatalf("%+v", s)
	}
	if it := c.DB.GetItem("radarr:1"); it.Status != "wanted" || it.Note != "waiting" || it.LastNames != 0 || f.calls["release"] != 0 {
		t.Fatal("nothing is decided", it)
	}
	w.atlasRound(0)
	if asked["1"] != 3 {
		t.Fatal("once a month only")
	}
	_ = c.Cfg.Update(config.Map{"search_order": "worth"})
	if l := w.order([]Item{*c.DB.GetItem("radarr:3"), *c.DB.GetItem("radarr:1")}, false); l[0].Key != "radarr:1" {
		t.Fatal("what can surely be improved goes first")
	}
	if !strings.Contains(c.AtlasText(), "1 can be improved, 1 only with the other kind") {
		t.Fatal(c.AtlasText())
	}
}
