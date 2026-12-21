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

// A film is never un-monitored: when a release found online is rated as high as the new file, the tag of Audiograft is
// given enough points to put the file above it.
func TestFilmsAreNeverUnmonitoredButScoredAboveTheBestRelease(t *testing.T) {
	var prof = map[string]any{"id": 1, "name": "P", "formatItems": []any{}}
	formats := []map[string]any{}
	moviePuts := 0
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
		case r.URL.Path == "/api/v3/moviefile": // the file is rated 300 plus the points of the tag
			pts := 0.0
			for _, it := range prof["formatItems"].([]any) {
				pts = it.(map[string]any)["score"].(float64)
			}
			_ = json.NewEncoder(w).Encode([]map[string]any{{"customFormatScore": 300 + pts}})
		case strings.HasPrefix(r.URL.Path, "/api/v3/movie/") && r.Method == "PUT":
			moviePuts++
			w.Write([]byte("{}"))
		default:
			w.Write([]byte("{}"))
		}
	}))
	t.Cleanup(srv.Close)
	c, _ := newTestCtx(t)
	if err := c.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}}); err != nil {
		t.Fatal(err)
	}
	item := Item{Key: "radarr:1", App: "radarr", ArrID: 1, ProfileID: 1}
	if _, err := c.EnsureMark("radarr", 1, 0); err != nil { // the tag is worth 1000: the file is rated 1300
		t.Fatal(err)
	}
	c.DB.SaveRelease(item.Key, Rel{GUID: "g1", Title: "Film.2020.2160p.REMUX", CFScore: 5000})
	c.protectAfterSwap(item.Key, item, c.Config(), nil, "", nil)
	if moviePuts != 0 {
		t.Fatal("the film was modified (un-monitored)")
	}
	pts := prof["formatItems"].([]any)[0].(map[string]any)["score"].(float64)
	if 300+pts <= 5000 {
		t.Fatalf("the file (%v) is not above the best release (5000)", 300+pts)
	}
	// nothing better online: the points stay as they are
	c.DB.SaveRelease("radarr:2", Rel{GUID: "g2", Title: "Film.2020.720p", CFScore: 10})
	before := pts
	c.protectAfterSwap("radarr:2", Item{Key: "radarr:2", App: "radarr", ArrID: 2, ProfileID: 1}, c.Config(), nil, "", nil)
	if after := prof["formatItems"].([]any)[0].(map[string]any)["score"].(float64); after != before || moviePuts != 0 {
		t.Fatalf("points changed without need: %v -> %v", before, after)
	}
}
