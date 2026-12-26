package web

import (
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
)

func TestASavedKeyNeverFollowsAnotherAddress(t *testing.T) {
	s := closedServer(t)
	_ = s.Cfg.Update(config.Map{"auth": config.Map{"username": "", "password": ""}})
	_ = s.Cfg.Update(config.Map{"radarr": config.Map{"url": "http://192.168.1.2:7878", "api_key": "SECRET"}, "usenet": config.Map{"password": "NEWS"}})
	post := func(path, body string) string {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Host = "192.168.1.5:8201"
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w.Body.String()
	}
	if got := post("/api/settings", `{"radarr":{"url":"http://6.6.6.6:7878","api_key":"********"}}`); !strings.Contains(got, "type its key") {
		t.Fatal(got)
	}
	if got := post("/api/settings", `{"radarr":{"url":"http://6.6.6.6:7878"}}`); !strings.Contains(got, "type its key") {
		t.Fatal(got)
	}
	if got := post("/api/settings", `{"radarr":{"url":"192.168.1.2:7879/radarr"}}`); !strings.Contains(got, `"ok":true`) {
		t.Fatal("another port of the same machine:", got)
	}
	if got := post("/api/settings", `{"radarr":{"url":"http://192.168.1.9:7878","api_key":"NEW"}}`); !strings.Contains(got, `"ok":true`) {
		t.Fatal(got)
	}
	// in two steps: the address is emptied, then another one is typed
	if got := post("/api/settings", `{"radarr":{"url":""}}`); !strings.Contains(got, `"ok":true`) {
		t.Fatal(got)
	}
	if got := post("/api/settings", `{"radarr":{"url":"http://6.6.6.6:7878"}}`); !strings.Contains(got, "type its key") {
		t.Fatal(got)
	}
	if got := post("/api/test/radarr", `{"url":"http://127.0.0.1:1"}`); !strings.Contains(got, "type the key or the password again") {
		t.Fatal(got)
	}
	// the Usenet password was given for the server of SABnzbd
	if got := post("/api/settings", `{"usenet":{"url":"6.6.6.6:119"}}`); !strings.Contains(got, "type its key") {
		t.Fatal(got)
	}
	if got := post("/api/test/usenet", `{"url":"6.6.6.6:119"}`); !strings.Contains(got, "type the key or the password again") {
		t.Fatal(got)
	}
}

func TestWithoutAPasswordOnlyTheHomeNetworkCommands(t *testing.T) {
	s := closedServer(t)
	_ = s.Cfg.Update(config.Map{"auth": config.Map{"username": "", "password": ""}})
	ask := func(host string) int {
		r := httptest.NewRequest("POST", "/api/pause", strings.NewReader(`{}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", "http://"+host)
		r.Host = host
		w := httptest.NewRecorder()
		s.ownName(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })).ServeHTTP(w, r)
		return w.Code
	}
	for host, want := range map[string]int{"evil.example:8201": 403, "192.168.1.5:8201": 204, "truenas:8201": 204, "truenas.local:8201": 204, "[::1]:8201": 204, "ag.tail1.ts.net": 204, "local.evil.com:8201": 403,
		"audiograft.mine.example": 204 /* (through a proxy) */} {
		if got := ask(host); got != want {
			t.Error(host, got)
		}
	}
	t.Setenv("AUDIOGRAFT_HOSTS", "films.example.org")
	if ask("films.example.org") != 204 {
		t.Error("a name the person gave")
	}
}

func TestBigAnswersAreCompressed(t *testing.T) {
	big := strings.Repeat("abc ", 2000)
	h := smaller(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/big":
			writeJSON(w, 201, map[string]string{"x": big})
		case "/api/small":
			writeJSON(w, 200, map[string]string{"x": "y"})
		default:
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte(big))
		}
	}))
	ask := func(p string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", p, nil)
		r.Header.Set("Accept-Encoding", "gzip")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := ask("/api/big")
	if w.Code != 201 || w.Header().Get("Content-Encoding") != "gzip" || w.Body.Len() > 1000 {
		t.Fatal(w.Code, w.Header(), w.Body.Len())
	}
	z, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(z)
	var m map[string]string
	if json.Unmarshal(b, &m) != nil || m["x"] != big {
		t.Fatal("not the same answer")
	}
	if w := ask("/api/small"); w.Header().Get("Content-Encoding") != "" || w.Body.String() != "{\"x\":\"y\"}\n" {
		t.Fatal(w.Body.String())
	}
	if w := ask("/api/poster"); w.Header().Get("Content-Encoding") != "" || w.Body.Len() != len(big) {
		t.Fatal("a picture goes through")
	}
}
