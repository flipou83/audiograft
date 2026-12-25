//go:build cgo

package web

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/engine"
)

// "Search now" on a file that is already being prepared: a second job on it would throw away the downloads of the first.
func TestSearchNowOnAFileAtWork(t *testing.T) {
	s, _ := protectServer(t)
	s.Engine.DB.UpsertItem("radarr-1", engine.F{"app": "radarr", "title": "Film", "path": "/x.mkv", "status": "wanted"})
	w := engine.NewWorker(s.Engine, engine.Hooks{}) // (not started: the job stays in line)
	w.Submit("prepare", "radarr-1")
	rec := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/api/items/radarr-1/search", strings.NewReader("{}"))
	r.Header.Set("Content-Type", "application/json")
	s.Handler().ServeHTTP(rec, r)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"queued":false`) {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}
