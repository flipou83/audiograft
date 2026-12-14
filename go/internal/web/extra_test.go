package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
)

func TestOtherServicesAreTested(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"version":"2.0.1"}`))
	}))
	defer srv.Close()
	s := &Server{}
	if m := s.testOther("tdarr", config.Map{"url": srv.URL}); m["ok"] != true || !strings.Contains(m["message"].(string), "2.0.1") {
		t.Fatalf("tdarr: %v", m)
	}
	if m := s.testOther("sabnzbd", config.Map{"url": ""}); m["ok"] != false {
		t.Fatalf("empty address must fail: %v", m)
	}
	if m := s.testOther("qbittorrent", config.Map{"url": "http://127.0.0.1:1"}); m["ok"] != false {
		t.Fatalf("closed port must fail: %v", m)
	}
}

func TestBrowseListsFolders(t *testing.T) {
	d := t.TempDir()
	_ = os.Mkdir(d+"/a", 0o755)
	mux := http.NewServeMux()
	(&Server{}).moreRoutes(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/browse?path="+d, nil))
	if !strings.Contains(rec.Body.String(), `"a"`) {
		t.Fatal(rec.Body.String())
	}
}
