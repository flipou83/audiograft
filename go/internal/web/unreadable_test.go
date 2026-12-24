//go:build cgo

package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/arr"
	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/engine"
	"github.com/flipou83/audiograft/internal/jobs"
	"github.com/flipou83/audiograft/internal/scoring"
	"github.com/flipou83/audiograft/internal/store"
)

func protectServer(t *testing.T) (*Server, string) {
	dir := t.TempDir()
	cfg := config.Open(filepath.Join(dir, "settings.json"))
	st, err := store.Open(filepath.Join(dir, "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	db, err := engine.OpenDB(filepath.Join(dir, "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	sc := &scoring.Store{Path: filepath.Join(dir, "scoring.json")}
	s := New(cfg, st, sc, jobs.New(cfg, st, sc))
	s.Engine = engine.NewCtx(cfg, db, sc)
	s.Engine.Worker = engine.NewWorker(s.Engine, engine.Hooks{})
	return s, dir
}

// deletingRadarr: Radarr sees and reads the film perfectly; it deletes the real file when asked.
func deletingRadarr(t *testing.T, film, mediaInfo string) (*httptest.Server, *int) {
	n := new(int)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "DELETE":
			*n++
			_ = os.Remove(film)
			io.WriteString(w, `{}`)
		case strings.HasSuffix(r.URL.Path, "/moviefile"):
			io.WriteString(w, `[{"id":100,"path":"/data/media/Film/Film.mkv","size":123`+mediaInfo+`}]`)
		default:
			io.WriteString(w, `[]`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, n
}

const goodInfo = `,"mediaInfo":{"videoCodec":"x265","audioCodec":"TrueHD Atmos","runTime":"2:00:00","resolution":"3840x2160"}`

// The media dataset is not mounted in Audiograft's container (or a path rule is wrong): Radarr still has the film.
func TestUnreadableDeleteWhenOnlyAudiograftCannotSeeTheFile(t *testing.T) {
	s, dir := protectServer(t)
	film := filepath.Join(dir, "nas", "Film.mkv") // where the film really is (as Radarr sees it)
	_ = os.MkdirAll(filepath.Dir(film), 0o755)
	_ = os.WriteFile(film, []byte("THE FILM"), 0o644)
	srv, dels := deletingRadarr(t, film, goodInfo)
	_ = s.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
	s.Store.Sync("radarr", []arr.Item{{Key: "radarr-1", App: "radarr", ArrID: 1, Title: "Film", Path: "/data/media/Film/Film.mkv", Size: 123}})
	s.Store.Analysed("radarr-1", nil, 0, "no such file") // the scan could not open it: the folder is not mounted
	h := s.Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/unreadable", nil))
	t.Logf("shown on the page: %s", rec.Body.String())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/unreadable/delete", strings.NewReader(`{"keys":["radarr-1"]}`)))
	if _, err := os.Stat(film); err != nil || *dels != 0 {
		t.Fatalf("LIBRARY FILE LOST: Radarr reads the film, yet Audiograft had it deleted (%d DELETE sent): %s", *dels, rec.Body.String())
	}
}

// The bad file was replaced by Radarr since the last scan (new name): the page still lists the old one.
func TestUnreadableDeleteTakesTheNewGoodFile(t *testing.T) {
	s, dir := protectServer(t)
	good := filepath.Join(dir, "lib", "Film.REMUX-new.mkv")
	_ = os.MkdirAll(filepath.Dir(good), 0o755)
	_ = os.WriteFile(good, []byte("NEW GOOD FILE"), 0o644)
	srv, _ := deletingRadarr(t, good, goodInfo)
	_ = s.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
	s.Store.Sync("radarr", []arr.Item{{Key: "radarr-1", App: "radarr", ArrID: 1, Title: "Film", Path: filepath.Join(dir, "lib", "Film.old-broken.mkv"), Size: 9}})
	s.Store.Analysed("radarr-1", nil, 0, "invalid data")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/api/unreadable/delete", strings.NewReader(`{"keys":["radarr-1"]}`)))
	if _, err := os.Stat(good); err != nil {
		t.Fatalf("LIBRARY FILE LOST: the new file Radarr had just put in place was deleted: %s", rec.Body.String())
	}
}

// Nobody can read it: another version is looked for, and the old file stays until then.
func TestUnreadableFilesAreReplacedNotDeleted(t *testing.T) {
	s, dir := protectServer(t)
	film := filepath.Join(dir, "lib", "Film.mkv")
	_ = os.MkdirAll(filepath.Dir(film), 0o755)
	_ = os.WriteFile(film, []byte("NOT A FILM"), 0o644)
	dels := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "DELETE" {
			dels++
		}
		if strings.HasSuffix(r.URL.Path, "/moviefile") {
			_, _ = w.Write([]byte(`[{"id":100,"path":"` + film + `","size":10}]`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	_ = s.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
	s.Store.Sync("radarr", []arr.Item{{Key: "radarr-1", App: "radarr", ArrID: 1, Title: "Film", Path: film, Size: 10}})
	s.Store.Analysed("radarr-1", nil, 0, "invalid data")
	s.Engine.DB.UpsertItem("radarr-1", engine.F{"app": "radarr", "title": "Film", "path": film, "arr_id": 1, "status": "failed", "note": "invalid data"})
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/api/unreadable/delete", strings.NewReader(`{"keys":["radarr-1"]}`)))
	it := s.Engine.DB.GetItem("radarr-1")
	if _, err := os.Stat(film); err != nil || dels != 0 || it == nil || it.Status != "wanted" || !strings.Contains(rec.Body.String(), `"asked"`) {
		t.Fatalf("%v, %d deletions, %+v, %s", err, dels, it, rec.Body.String())
	}
}
