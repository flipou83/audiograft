//go:build cgo

package engine

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
)

func TestTheAdviceSaysWhatIsNotConnected(t *testing.T) {
	c, _ := newTestCtx(t)
	closed, _ := net.Listen("tcp", "127.0.0.1:0")
	_, port, _ := net.SplitHostPort(closed.Addr().String())
	closed.Close()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, mine, _ := net.SplitHostPort(srv.Listener.Addr().String())
		var p, m json.Number = json.Number(port), json.Number(mine)
		f := func(p json.Number) []any {
			return []any{map[string]any{"name": "host", "value": "127.0.0.1"}, map[string]any{"name": "port", "value": p}}
		}
		var x any = []any{}
		switch {
		case strings.HasSuffix(r.URL.Path, "/notification"):
			x = []any{map[string]any{"name": "Plex", "implementation": "PlexServer", "fields": f(m)}, map[string]any{"name": "Old one", "implementation": "MediaBrowser", "fields": f(p)}}
		case strings.HasSuffix(r.URL.Path, "/transfer/info"):
			x = map[string]any{"connection_status": "disconnected"}
		case strings.HasSuffix(r.URL.Path, "/health"):
			x = []any{map[string]any{"source": "ImportListStatusCheck", "message": "Lists unavailable due to failures: IMDb Top 250"}}
		case strings.HasSuffix(r.URL.Path, "/Plugins"):
			x = []any{map[string]any{"Name": "Tweaks", "Status": "Superseded"}, map[string]any{"Name": "Tweaks", "Status": "Restart"}}
		}
		_ = json.NewEncoder(w).Encode(x)
	}))
	defer srv.Close()
	if err := c.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}, "jellyfin": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"},
		"qbittorrent": config.Map{"enabled": true, "url": srv.URL}, "sonarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}, "emby": config.Map{"enabled": true, "url": "http://127.0.0.1:" + port}}); err != nil {
		t.Fatal(err)
	}
	c.DB.KVSet(counselKey, c.counsel())
	got := map[string]Finding{}
	for _, f := range c.Advices() {
		got[f.ID] = f
	}
	for _, id := range []string{"advice_connect_bazarr", "advice_connect_plex", "advice_vpn_qbittorrent", "advice_dead_old one", "advice_lists_radarr", "advice_restart_jellyfin", "advice_silent_emby"} {
		if _, ok := got[id]; !ok {
			t.Error("missing", id)
		}
	}
	if got["advice_vpn_qbittorrent"].Title != "qBittorrent has no way out to the Internet" || got["advice_dead_old one"].Title != "Radarr, Sonarr call 'Old one', which does not answer" {
		t.Error(got["advice_vpn_qbittorrent"].Title, got["advice_dead_old one"].Title)
	}
	if _, ok := got["advice_silent_radarr"]; ok {
		t.Error("Radarr answers")
	}
	// connected since, or put away
	n := len(got)
	_ = c.Cfg.Update(config.Map{"plex": config.Map{"enabled": true}})
	c.HideAdvice("advice_lists_radarr")
	if l := c.Advices(); len(l) != n-2 {
		t.Error(n, len(l))
	}
}
