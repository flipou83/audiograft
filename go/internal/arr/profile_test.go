package arr

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Since its version 5, Sonarr keeps the limits of size in each profile; the general ones only serve for new profiles.
func TestTheLimitsOfSizeOfTheProfileComeFirst(t *testing.T) {
	size := `,"minSize":10,"maxSize":60`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "qualitydefinition") {
			_, _ = w.Write([]byte(`[{"quality":{"id":3},"minSize":2,"maxSize":100},{"quality":{"id":15},"minSize":2,"maxSize":100},{"quality":{"id":18},"minSize":2}]`))
			return
		}
		_, _ = w.Write([]byte(`{"name":"TV","items":[{"id":1000,"name":"WEB 1080p","allowed":true,"items":[
			{"quality":{"id":3,"resolution":1080},"allowed":true` + size + `},{"quality":{"id":15,"resolution":1080},"allowed":true` + size + `}]},{"quality":{"id":18,"resolution":2160},"allowed":false}]}`))
	}))
	defer srv.Close()
	kbps := func(mb float64) int { return int(mb * 8 * 1048576 / 60 / 1000) }
	p, err := New("sonarr", srv.URL, "k").ProfileSummary(1)
	if err != nil || p.MinKbps != kbps(10) || p.MaxKbps != kbps(60) {
		t.Fatalf("%+v %v", p, err)
	}
	size = "" // Radarr, and Sonarr 4
	if p, _ = New("sonarr", srv.URL, "k").ProfileSummary(1); p.MinKbps != kbps(2) || p.MaxKbps != kbps(100) {
		t.Fatalf("%+v", p)
	}
	size = `,"minSize":10` // in the profile, without a maximum
	if p, _ = New("sonarr", srv.URL, "k").ProfileSummary(1); p.MinKbps != kbps(10) || p.MaxKbps != 0 {
		t.Fatalf("%+v", p)
	}
}
