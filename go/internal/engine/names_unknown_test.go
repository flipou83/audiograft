//go:build cgo

package engine

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
)

// Radarr and Sonarr answer "score 0" too for a name they do not recognise: that is no rating at all.
func TestANameThatRadarrDoesNotRecogniseIsNotRatedZero(t *testing.T) {
	c, dir := newTestCtx(t)
	movie := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/parse") {
			x := map[string]any{"title": "x", "customFormatScore": 0}
			if movie != 0 {
				x["movie"], x["customFormatScore"] = map[string]any{"id": movie}, 40
			}
			_ = json.NewEncoder(w).Encode(x)
			return
		}
		_, _ = w.Write([]byte(`[{"id":5,"customFormatScore":100}]`))
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}, "preferences": config.Map{"optimize_arr_score": true, "arr_score_weight": 1.0}, "after": config.Map{"rename_to_match": true, "require_score_not_lower": true}})
	p := filepath.Join(dir, "f.mkv")
	_ = os.WriteFile(p, []byte("x"), 0o600)
	st, _ := os.Stat(p)
	c.DB.UpsertItem("radarr-7", F{"app": "radarr", "arr_id": 7, "title": "8½ (1963)", "path": p, "status": "running"})
	try := func(title string) error {
		a := &assembly{c: c, cfg: c.Config(), key: "radarr-7", item: *c.DB.GetItem("radarr-7")}
		a.plan.NewTitle, a.plan.TargetSize, a.plan.TargetMTime = title, st.Size(), float64(st.ModTime().UnixNano())/1e9
		return a.checkPlan()
	}
	if err := try("Huit.et.demi.1963.1080p"); err != nil {
		t.Error("not recognised:", err)
	}
	movie = 7
	if err := try("8.1963.1080p"); err == nil || !strings.Contains(err.Error(), "rated 40") {
		t.Error("recognised, and lower:", err)
	}
}
