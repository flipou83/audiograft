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

// Without Prowlarr: the indexer typed in Audiograft is asked, and what it has is judged like the rest.
func TestAnIndexerWithoutProwlarr(t *testing.T) {
	c, f, _ := setup(t, nil)
	var mu sync.Mutex
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		n++
		mu.Unlock()
		fmt.Fprint(w, `<rss><channel><item><title>Film.2000.1080p.BluRay.TrueHD.Atmos.7.1.x264-GRP</title><guid>1</guid><enclosure url="http://127.0.0.1:1/nzb" length="20000000000"/></item></channel></rss>`)
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"indexers": []any{config.Map{"name": "Mine", "url": srv.URL, "api_key": "k", "protocol": "usenet"}}})
	if !UsesProwlarr(c.Config()) || !c.ping("Prowlarr") {
		t.Fatal("it is asked by Audiograft itself")
	}
	c.RunGuarded("radarr:1", c.ProcessItem)
	l := c.DB.ListReleases("radarr:1")
	if len(l) != 1 || l[0].Indexer != "Mine" || relOf(l[0]).Prowlarr || f.calls["release"] != 0 || n == 0 {
		t.Fatalf("%+v %v %d", l, f.calls, n)
	}
	if c.DB.GetItem("radarr:1").Status != "ready" { // an upgrade by its name; SABnzbd is away
		t.Fatal(c.DB.GetItem("radarr:1").Status, c.DB.GetItem("radarr:1").Note)
	}
}

// "Only add sound and languages": a better picture changes nothing, a better sound does.
func TestKeepMyPicture(t *testing.T) {
	rel := func(name string) map[string]any {
		return map[string]any{"guid": name, "title": name, "protocol": "usenet", "indexer": "Idx", "size": float64(6 << 30), "downloadUrl": "http://x/nzb",
			"customFormatScore": float64(200), "rejections": []any{}}
	}
	for _, x := range []struct {
		name string
		keep bool
		want string
	}{{"Film.2000.1080p.WEB-DL.DD5.1.HEVC-GRP", false, "ready"}, {"Film.2000.1080p.WEB-DL.DD5.1.HEVC-GRP", true, "up_to_date"},
		{"Film.2000.1080p.BluRay.TrueHD.Atmos.7.1.HEVC-GRP", true, "ready"}} {
		c, _, _ := setup(t, []map[string]any{rel(x.name)})
		_ = c.Cfg.Update(config.Map{"preferences": config.Map{"video": config.Map{"keep_mine": x.keep, "codec_order": []any{"hevc", "h264"}, "resolution_order": []any{"1080p"}}}})
		c.RunGuarded("radarr:1", c.ProcessItem)
		it := c.DB.GetItem("radarr:1")
		if it.Status != x.want {
			t.Errorf("%s keep=%v: %s (%s)\n%s", x.name, x.keep, it.Status, it.Note, it.Decision)
		}
		if x.keep && strings.Contains(it.Decision, "video from "+x.name) {
			t.Error("the picture was taken from another version", it.Decision)
		}
	}
}

// An indexer switched off on its page is not asked any more.
func TestIndexerLeftOut(t *testing.T) {
	c, _ := newTestCtx(t)
	var mu sync.Mutex
	asked := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/indexer":
			fmt.Fprint(w, `[{"id":1,"name":"A","enable":true,"protocol":"usenet"},{"id":2,"name":"B","enable":true,"protocol":"usenet"}]`)
		case "/api/v1/search":
			mu.Lock()
			asked[r.URL.Query().Get("indexerIds")]++
			mu.Unlock()
			fmt.Fprint(w, `[]`)
		default:
			fmt.Fprint(w, `[]`)
		}
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"prowlarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}, "search": config.Map{"indexers_off": []any{"B"}}})
	if _, n, err := c.askProwlarr("radarr:1", "Film", false); err != nil || n != 1 || asked["1"] != 1 || asked["2"] != 0 {
		t.Fatal(n, err, asked)
	}
}
