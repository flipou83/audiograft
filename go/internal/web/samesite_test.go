package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOtherSitesCannotSendCommands(t *testing.T) {
	h := sameSite(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	for _, c := range []struct {
		origin, ctype string
		want          int
	}{
		{"http://evil.example", "text/plain", 403},
		{"http://evil.example", "", 403},
		{"null", "application/x-www-form-urlencoded", 403},
		{"http://nas:8201", "", 200},
		{"", "", 200},                                   // a script or curl
		{"https://ag.example", "application/json", 200}, // our page behind a proxy that changes the Host
	} {
		r := httptest.NewRequest("POST", "http://nas:8201/api/stop", nil)
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		if c.ctype != "" {
			r.Header.Set("Content-Type", c.ctype)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("origin %q type %q: %d, want %d", c.origin, c.ctype, w.Code, c.want)
		}
	}
}
