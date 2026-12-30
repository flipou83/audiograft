//go:build cgo

package engine

import (
	"net/http/httptest"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
)

func TestThePointsOfTheStreamingSites(t *testing.T) {
	c, _ := newTestCtx(t)
	f := &ratingRadarr{prof: map[string]any{"id": 1.0, "name": "Movies 2160p HQ", "cutoff": 1001.0, "formatItems": []any{}}}
	f.add("BCORE", "bcore", -500)
	f.add("ATVP", "atvp", 30) // changed by hand since: it stays
	f.add("NF", "nf", 10)
	srv := httptest.NewServer(f)
	defer srv.Close()
	c.putSitePoints("radarr") // not set up: nothing, and nothing remembered
	_ = c.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
	c.putSitePoints("radarr")
	if f.score("bcore") != 100 || f.score("atvp") != 30 || f.score("nf") != 10 || f.prof["cutoff"] != 1001.0 {
		t.Fatal(f.prof)
	}
	f.prof["formatItems"].([]any)[0].(map[string]any)["score"] = -500.0 // put back by hand
	c.putSitePoints("radarr")
	if f.score("bcore") != -500 {
		t.Fatal("done once only")
	}
}
