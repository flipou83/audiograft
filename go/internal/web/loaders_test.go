//go:build cgo

package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/engine"
)

func TestTheDownloadPrograms(t *testing.T) {
	s := engineServer(t)
	got := 0
	qb := func() string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.Contains(r.URL.Path, "login") {
				_ = r.ParseForm()
				if got++; r.FormValue("password") != "pw" {
					fmt.Fprint(w, "Fails.")
					return
				}
				w.Header().Set("Set-Cookie", "SID=x; Path=/")
				fmt.Fprint(w, "Ok.")
				return
			}
			if r.Header.Get("Cookie") == "" {
				w.WriteHeader(403)
				return
			}
			fmt.Fprint(w, "v5.1.0")
		}))
		t.Cleanup(srv.Close)
		return srv.URL
	}
	ask := func(method, path string, b config.Map) map[string]any {
		t.Helper()
		x, _ := json.Marshal(b)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(string(x))))
		if strings.Contains(rec.Body.String(), `"pw"`) {
			t.Fatal("a password was sent to the page")
		}
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out
	}
	a, b := qb(), qb()
	add := func(m config.Map) map[string]any { return ask("POST", "/api/downloaders", m) }
	if r := add(config.Map{"kind": "qbittorrent", "url": a, "username": "u", "password": "no"}); r["ok"] == true || r["silent"] != true {
		t.Fatal(r)
	}
	r := add(config.Map{"kind": "qbittorrent", "url": a, "username": "u", "password": "pw"})
	if r["ok"] != true || r["id"] != "qbit" {
		t.Fatal(r)
	}
	if r := add(config.Map{"kind": "qbittorrent", "url": a + "/", "username": "u", "password": "pw"}); r["ok"] == true {
		t.Fatal("twice the same one", r)
	}
	r = add(config.Map{"kind": "qbittorrent", "name": "PIA", "url": b, "username": "u", "password": "pw"})
	id := str(r["id"])
	if r["ok"] != true || !strings.HasPrefix(id, "t_") {
		t.Fatal(r)
	}
	// changed without typing the password again: kept; moved to another machine: asked for
	if r := add(config.Map{"id": id, "kind": "qbittorrent", "name": "PIA 2", "url": b, "username": "u", "rest": true}); r["ok"] != true {
		t.Fatal(r)
	}
	n := got
	if r := add(config.Map{"id": id, "kind": "qbittorrent", "url": "http://elsewhere:1", "username": "u"}); r["ok"] == true || got != n {
		t.Fatal(r)
	}
	if l := engine.TorrentLoaders(s.Cfg.Get()); len(l) != 2 || l[1].Name != "PIA 2" || !l[1].Rest || config.Str(s.Cfg.Get(), "clients."+id+".password") != "pw" {
		t.Fatalf("%+v", l)
	}
	if r := add(config.Map{"id": id, "kind": "sabnzbd", "url": b}); r["ok"] == true {
		t.Fatal("a torrent program does not become one of Usenet")
	}
	ask("DELETE", "/api/downloaders/qbit", nil)
	ask("DELETE", "/api/downloaders/"+id, nil)
	if l := engine.TorrentLoaders(s.Cfg.Get()); len(l) != 0 || config.Str(s.Cfg.Get(), "qbittorrent.password") != "" {
		t.Fatalf("%+v", l)
	}
	if r := s.testOther("qbittorrent", config.Map{"url": a, "username": "u", "password": "pw"}); r["ok"] != true {
		t.Fatal("read in a backup:", r)
	}
}
