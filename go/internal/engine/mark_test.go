package engine

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
)

// A fake Radarr that keeps custom formats and one quality profile.
func fakeMarkRadarr(t *testing.T) (*httptest.Server, *map[string]any, *[]map[string]any) {
	prof := map[string]any{"id": 1, "name": "P", "formatItems": []any{}}
	formats := []map[string]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		b, _ := io.ReadAll(r.Body)
		switch {
		case r.URL.Path == "/api/v3/customformat" && r.Method == "GET":
			_ = json.NewEncoder(w).Encode(formats)
		case r.URL.Path == "/api/v3/customformat" && r.Method == "POST":
			var f map[string]any
			_ = json.Unmarshal(b, &f)
			f["id"] = float64(len(formats) + 7)
			formats = append(formats, f)
			_ = json.NewEncoder(w).Encode(f)
		case strings.HasPrefix(r.URL.Path, "/api/v3/qualityprofile/") && r.Method == "GET":
			_ = json.NewEncoder(w).Encode(prof)
		case strings.HasPrefix(r.URL.Path, "/api/v3/qualityprofile/") && r.Method == "PUT":
			prof = map[string]any{}
			_ = json.Unmarshal(b, &prof)
			w.Write([]byte("{}"))
		default:
			w.Write([]byte("{}"))
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &prof, &formats
}

func TestEnsureMarkCreatesFormatAndKeepsScore(t *testing.T) {
	srv, prof, formats := fakeMarkRadarr(t)
	c, _ := newTestCtx(t)
	if err := c.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}}); err != nil {
		t.Fatal(err)
	}
	got, err := c.EnsureMark("radarr", 1, 0)
	if err != nil || got != 1000 || len(*formats) != 1 {
		t.Fatalf("score %d err %v formats %d", got, err, len(*formats))
	}
	items := (*prof)["formatItems"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["score"].(float64) != 1000 {
		t.Fatalf("profile: %v", *prof)
	}
	// a higher need raises it; a later call with a lower need never lowers it; no second format is created
	if got, _ = c.EnsureMark("radarr", 1, 4500); got != 4500 {
		t.Fatalf("raise: %d", got)
	}
	if got, _ = c.EnsureMark("radarr", 1, 0); got != 4500 || len(*formats) != 1 {
		t.Fatalf("keep: %d formats %d", got, len(*formats))
	}
	// someone lowers it by hand: it is put back
	(*prof)["formatItems"].([]any)[0].(map[string]any)["score"] = float64(10)
	if got, _ = c.EnsureMark("radarr", 1, 0); got != 4500 {
		t.Fatalf("restore: %d", got)
	}
}
