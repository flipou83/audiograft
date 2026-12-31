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

	"github.com/flipou83/audiograft/internal/arr"
	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/planner"
	"github.com/flipou83/audiograft/internal/store"
)

func TestWhatRadarrCannotFind(t *testing.T) {
	c, dir := newTestCtx(t)
	lib := filepath.Join(dir, "films")
	has := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		send := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		switch p := strings.TrimPrefix(r.URL.Path, "/api/v3/"); p {
		case "wanted/missing":
			send(map[string]any{"records": []map[string]any{{"id": 7, "title": "Tower", "year": 1987, "isAvailable": true}}})
		case "movie/7":
			send(map[string]any{"id": 7, "title": "Tower: One", "year": 1987, "path": lib + "/Tower (1987)", "runtime": 100, "qualityProfileId": 4, "hasFile": has, "originalLanguage": map[string]any{"name": "English"}})
		case "history/since":
			send([]any{})
		default:
			send(map[string]any{})
		}
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "r"}, "prowlarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "p"}})
	w := NewWorker(c, Hooks{})
	if _, ok := w.startAbsent("radarr", 7); ok {
		t.Fatal("the library is away: nothing is created")
	}
	if err := os.MkdirAll(lib, 0o755); err != nil {
		t.Fatal(err)
	}
	w.seekRound()
	if c.DB.GetItem("radarr-7") != nil {
		t.Fatal("Radarr has not searched it yet")
	}
	s := c.SeekState()
	s.Tries["radarr|7"] = &tried{N: 2, At: Now() - 86400}
	c.DB.KVSet(seekKey, s)
	w.seekRound()
	it := c.DB.GetItem("radarr-7")
	if it == nil || !c.isMissing(*it) || it.OrigLang != "eng" || !exists(it.Path) || !strings.HasSuffix(it.Path, placeSuffix) {
		t.Fatalf("after two searches Audiograft looks by itself: %+v", it)
	}
	mi, err := c.readCurrent(*it, it.Path, media.Options{})
	if err != nil || !mi.Approx || mi.Duration != 6000 {
		t.Fatal("only its announced length is known:", mi, err)
	}
	o := c.planOpts(*it, c.Config(), nil, 0, nil, new(int), nil)
	if len(o.MustSpeak) != 1 || o.MustSpeak[0] != "eng" || o.MinScore != nil {
		t.Fatal("the original language, whatever the score:", o.MustSpeak, o.MinScore)
	}
	if P := c.EffectivePrefs(*it); P.Video.DamagedMin != "720p" {
		t.Fatal("720p at least:", P.Video.DamagedMin)
	}
	if has = true; !c.arrivedMeanwhile(*it) {
		t.Fatal("Radarr has it now")
	}
	w.mu.Lock()
	clear(w.queued)
	w.mu.Unlock()
	c.DB.UpdateItem("radarr-7", F{"status": "up_to_date"})
	c.endAbsent("radarr-7")
	if c.DB.GetItem("radarr-7") != nil || exists(filepath.Dir(it.Path)) || c.replaceAsked(*it) != "" {
		t.Fatal("nothing was found: no trace is left")
	}
	has = false
	w.seekRound()
	if c.DB.GetItem("radarr-7") != nil {
		t.Fatal("it rests before the next search")
	}
}

func TestTheLanguagesOfAFilmThatIsNotThere(t *testing.T) {
	var p planner.Prefs
	p.Audio.Languages = []string{"original", "fra"}
	for mode, want := range map[string]string{"original": "jpn false", "wanted": "jpn fra false", "one": "jpn fra true", "": "jpn false"} {
		l, one := absentLanguages(config.Map{"seek": config.Map{"own_languages": mode}}, p, "jpn")
		if got := strings.Join(l, " ") + map[bool]string{true: " true", false: " false"}[one]; got != want {
			t.Error(mode, got)
		}
	}
	if l, _ := absentLanguages(config.Map{}, p, "und"); len(l) != 0 {
		t.Error("unknown original: nothing is demanded", l)
	}
}

func TestTheLengthOnTheAir(t *testing.T) {
	for _, x := range []struct {
		said, real float64
		ok         bool
	}{{30, 21.5, true}, {60, 42, true}, {60, 30, false}, {30, 44, false}, {120, 100, false}, {120, 118, true}, {25, 24, true}} {
		if why := aboutTheLength(x.said*60, x.real*60); (why == "") != x.ok {
			t.Error(x.said, x.real, why)
		}
	}
}

func TestTheFolderOfASeason(t *testing.T) {
	c, dir := newTestCtx(t)
	_ = os.MkdirAll(filepath.Join(dir, "S", "Saison 2"), 0o755)
	s := filepath.Join(dir, "S")
	for _, x := range []struct {
		n    int
		in   bool
		want string
	}{{2, true, s + "/Saison 2"}, {3, true, s + "/Season 03"}, {0, true, s + "/Specials"}, {2, false, s}} {
		if got := c.seasonFolder(s+"/", x.n, x.in); got != x.want {
			t.Error(x.n, got)
		}
	}
}

// The inventory lists the files Radarr has: a film it does not have yet, found and waiting for its download, is not in it.
func TestTheInventoryLeavesAMissingFilmThatWaits(t *testing.T) {
	c, dir := newTestCtx(t)
	p := filepath.Join(dir, "a.mkv")
	_ = os.WriteFile(p, []byte("x"), 0o644)
	c.DB.UpsertItem("radarr-7", F{"app": "radarr", "title": "Tower", "path": filepath.Join(dir, "Tower"+placeSuffix), "size": 5, "mtime": 5, "status": "ready"})
	c.DB.UpsertItem("radarr-8", F{"app": "radarr", "title": "Gone", "path": filepath.Join(dir, "gone.mkv"), "size": 5, "mtime": 5, "status": "done"})
	c.Mirror([]store.Entry{{Item: arr.Item{Key: "radarr-1", App: "radarr", Title: "A", Path: p}}})
	if c.DB.GetItem("radarr-7") == nil {
		t.Error("it waits for its download: it stays")
	}
	if c.DB.GetItem("radarr-8") != nil {
		t.Error("what left the library goes")
	}
}

// A search that could not even begin (the library away, Radarr restarting) is not a search made in vain.
func TestASearchThatCouldNotBeginDoesNotCount(t *testing.T) {
	c, dir := newTestCtx(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 7, "title": "Tower", "year": 1987, "path": filepath.Join(dir, "away", "Tower"), "runtime": 100})
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "r"}, "prowlarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "p"}, "seek": config.Map{"own_after": 0}})
	w := NewWorker(c, Hooks{})
	s := c.SeekState()
	list := []wantedOne{{key: "radarr|7", ids: []int{7}}}
	no := func(int) bool { return false }
	w.seekAbsent(&s, "radarr", list, no)
	t7 := s.Own["radarr|7"]
	if t7 == nil || t7.N != 0 {
		t.Fatalf("nothing was searched: %+v", t7)
	}
	_ = os.MkdirAll(filepath.Join(dir, "away"), 0o755)
	w.seekAbsent(&s, "radarr", list, no)
	if c.DB.GetItem("radarr-7") != nil {
		t.Fatal("not asked again at once")
	}
	t7.At -= 7 * 3600
	w.seekAbsent(&s, "radarr", list, no)
	if c.DB.GetItem("radarr-7") == nil || s.Own["radarr|7"].N != 1 {
		t.Fatalf("a few hours later: %+v", s.Own["radarr|7"])
	}
}
