//go:build cgo

package engine

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
)

// A Radarr that really rates the names: custom formats, one profile, the files of a folder.
type ratingRadarr struct {
	mu      sync.Mutex
	formats []map[string]any
	prof    map[string]any
	dir     string
	rescans int
	unmon   bool
	less    int               // what a file is worth less than its name
	scene   map[string]string // the release name known for a file that was seen under this name on the disk
}

func (f *ratingRadarr) score(name string) int {
	n := 0
	for _, x := range f.prof["formatItems"].([]any) {
		m := x.(map[string]any)
		for _, cf := range f.formats {
			if toF(cf["id"]) == toF(m["format"]) {
				rx := cf["specifications"].([]any)[0].(map[string]any)["fields"].([]any)[0].(map[string]any)["value"].(string)
				if regexp.MustCompile(`(?i)` + rx).MatchString(name) {
					n += int(toF(m["score"]))
				}
			}
		}
	}
	return n
}

func (f *ratingRadarr) add(name, rx string, score int) {
	id := float64(len(f.formats) + 1)
	f.formats = append(f.formats, map[string]any{"id": id, "name": name, "specifications": []any{map[string]any{"fields": []any{map[string]any{"name": "value", "value": rx}}}}})
	f.prof["formatItems"] = append(f.prof["formatItems"].([]any), map[string]any{"format": id, "name": name, "score": float64(score)})
}

func (f *ratingRadarr) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, _ := io.ReadAll(r.Body)
	send := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	p := strings.TrimPrefix(r.URL.Path, "/api/v3/")
	switch {
	case p == "customformat" && r.Method == "GET":
		send(f.formats)
	case p == "customformat":
		var x map[string]any
		_ = json.Unmarshal(b, &x)
		x["id"] = float64(len(f.formats) + 1)
		f.formats = append(f.formats, x)
		send(x)
	case p == "qualityprofile":
		send([]any{f.prof})
	case strings.HasPrefix(p, "qualityprofile/") && r.Method == "PUT":
		f.prof = map[string]any{}
		_ = json.Unmarshal(b, &f.prof)
		send(f.prof)
	case strings.HasPrefix(p, "qualityprofile/"):
		send(f.prof)
	case p == "parse":
		send(map[string]any{"customFormatScore": f.score(r.URL.Query().Get("title")), "movie": map[string]any{"id": 1}})
	case p == "moviefile":
		l, _ := filepath.Glob(filepath.Join(f.dir, "*.mkv"))
		name := filepath.Base(l[0])
		if s := f.scene[l[0]]; s != "" {
			name = s
		}
		send([]any{map[string]any{"id": 7.0, "path": l[0], "sceneName": f.scene[l[0]], "customFormatScore": f.score(name) - f.less}})
	case p == "moviefile/editor":
		var x struct{ SceneName string }
		_ = json.Unmarshal(b, &x)
		l, _ := filepath.Glob(filepath.Join(f.dir, "*.mkv"))
		if !strings.Contains(x.SceneName, " ") && strings.Contains(x.SceneName, "-") {
			f.scene = map[string]string{l[0]: x.SceneName}
		}
		send([]any{})
	case p == "config/mediamanagement":
		send(map[string]any{"autoUnmonitorPreviouslyDownloadedMovies": f.unmon})
	case p == "command":
		f.rescans++
		send(map[string]any{"id": 5, "status": "completed"})
	case strings.HasPrefix(p, "command/"):
		send(map[string]any{"id": 5, "status": "completed"})
	default:
		send([]any{})
	}
}

func rating(t *testing.T) (*Ctx, *ratingRadarr) {
	c, _ := newTestCtx(t)
	f := &ratingRadarr{prof: map[string]any{"id": 1.0, "name": "P", "formatItems": []any{}, "minFormatScore": 0.0, "cutoffFormatScore": 10000.0}, dir: t.TempDir()}
	f.add("2160p", `\b2160p\b`, 2000)
	f.add("TrueHD", `\bTrueHD\b`, -10000)
	f.add("DDP", `\bDDP\b`, 500)
	f.add("AV1", `\bAV1\b`, -10000)
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	if err := c.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"},
		"preferences": config.Map{"audio": config.Map{"languages": []any{"original", "fra"}}}}); err != nil {
		t.Fatal(err)
	}
	return c, f
}

func TestBonusNumbersAreEachWorthThemselves(t *testing.T) {
	c, f := rating(t)
	if err := c.EnsureBonus("radarr"); err != nil {
		t.Fatal(err)
	}
	for n := bonusStep; n <= bonusMax; n += bonusStep {
		if got := f.score("Film.2020.AudioGraft" + strconv.Itoa(n) + "-GRP"); got != n {
			t.Fatalf("%d is worth %d", n, got)
		}
	}
	for _, x := range []string{"Film.2020.AudioGraft-GRP", "Film.2020.250.750", "Film.AudioGraft25000000"} {
		if got := f.score(x); got != 0 {
			t.Fatalf("%s is worth %d", x, got)
		}
	}
	n := len(f.formats)
	for _, x := range f.prof["formatItems"].([]any) { // Profilarr puts back at 0 what it does not know
		if m := x.(map[string]any); strings.HasPrefix(m["name"].(string), "Audiograft") {
			m["score"] = 0.0
		}
	}
	if err := c.EnsureBonus("radarr"); err != nil || f.score("AudioGraft1750") != 1750 || len(f.formats) != n {
		t.Fatal("put back at once, without a second format:", err)
	}
}

func TestEveryTrackCounts(t *testing.T) {
	c, _ := rating(t)
	it := Item{Key: "radarr:1", App: "radarr", ArrID: 1, ProfileID: 1, OrigLang: "eng", Title: "Film (2020)"}
	tr := func(cls, lang, title string) media.AudioTrack {
		return media.AudioTrack{Cls: cls, Lang: lang, Title: title, Channels: 6}
	}
	// TrueHD 2750 + DTS-HD MA 2500 + DD+ Atmos 3000, then the same DTS-HD MA in French
	four := []media.AudioTrack{tr("truehd", "eng", ""), tr("dtshd_ma", "eng", ""), tr("ddp_atmos", "eng", ""), tr("dtshd_ma", "fra", ""),
		tr("dtshd_ma", "fra", "again"), tr("ac3", "eng", "Commentary"), tr("ac3", "jpn", "")}
	if n, d := c.trackPoints(it, four); n != 10750 || len(d) != 4 {
		t.Fatal(n, d)
	}
	name, score, why := c.pointedName(it, "Film.2020.2160p.WEB-DL.TrueHD.7.1.AudioGraft-GRP", four, 0)
	if name != "Film.2020.2160p.WEB-DL.TrueHD.7.1.AudioGraft20750-GRP" || score != 12750 { // 2000 for the picture + 10750; the -10000 of the name is made up for
		t.Fatal(name, score, why)
	}
	// AV1 is what you want: the profile that punishes it does not count
	if _, s, w := c.pointedName(it, "Film.2020.2160p.AV1.DDP.5.1.AudioGraft-GRP", four[2:3], 0); s < 5000 || s >= 5250 {
		t.Fatal(s, w)
	}
	// a version seen online is rated higher and was judged no better: the file stays above it
	c.DB.SaveRelease(it.Key, Rel{GUID: "g", Title: "Film.2020.2160p.BIG", CFScore: 19000})
	if _, s, w := c.pointedName(it, "Film.2020.2160p.AudioGraft-GRP", four, 0); s < 19250 || s >= 19500 || !strings.Contains(w, "BIG") {
		t.Fatal(s, w)
	}
	// never a year in the name
	it.Key = "radarr:2"
	if n, _, _ := c.pointedName(it, "Film.2020.2160p.AudioGraft-GRP", []media.AudioTrack{tr("aac", "eng", ""), tr("aac", "fra", "")}, 0); !strings.Contains(n, "AudioGraft2250") {
		t.Fatal(n)
	}
	_ = c.Cfg.Update(config.Map{"after": config.Map{"track_points": false}})
	if n, _, _ := c.pointedName(it, "Film.2020.2160p.AudioGraft-GRP", four, 0); n != "" {
		t.Fatal("it can be switched off", n)
	}
}

func TestOldFilesGetTheirPoints(t *testing.T) {
	c, f := rating(t)
	old := filepath.Join(f.dir, "Film.2020.2160p.TrueHD.AudioGraft-GRP.mkv")
	makeVideo(t, old)
	sub := filepath.Join(f.dir, "Film.2020.2160p.TrueHD.AudioGraft-GRP.fr.srt")
	_ = os.WriteFile(sub, []byte("1"), 0o644)
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "arr_id": 1, "title": "Film (2020)", "path": old, "profile_id": 1, "orig_lang": "eng", "status": "done", "arr_score": 9400})
	w := NewWorker(c, Hooks{})
	if !c.needsPoints(*c.DB.GetItem("radarr:1")) || !w.retag("radarr:1") {
		t.Fatal("renamed")
	}
	it := *c.DB.GetItem("radarr:1")
	want := filepath.Join(f.dir, "Film.2020.2160p.TrueHD.AudioGraft10750-GRP.mkv") // DD 5.1 in English: 750; the -10000 is made up for
	if it.Path != want || !exists(want) || exists(old) || it.Status != "done" || it.ArrScore == nil || *it.ArrScore != 2750 || f.rescans != 1 {
		t.Fatalf("%+v %d", it, f.rescans)
	}
	if !exists(strings.TrimSuffix(want, ".mkv")+".fr.srt") || len(w.running) != 0 {
		t.Fatal("the subtitles follow, the file is let go")
	}
	if c.needsPoints(it) || w.retag("radarr:1") {
		t.Fatal("only once")
	}
	c.DB.SaveRelease("radarr:1", Rel{GUID: "g", Title: "Film.2020.2160p.NEW", CFScore: 2800})
	if !c.needsPoints(it) || !w.retag("radarr:1") || !strings.Contains(c.DB.GetItem("radarr:1").Path, "AudioGraft11250-") {
		t.Fatal("above a new version that was judged no better", c.DB.GetItem("radarr:1").Path)
	}
	// Radarr may give the file less than its name is worth: the points make up for that too, once
	f.less = 1500
	low := f.score(filepath.Base(c.DB.GetItem("radarr:1").Path)) - f.less
	c.DB.UpdateItem("radarr:1", F{"arr_score": low})
	if it = *c.DB.GetItem("radarr:1"); !c.needsPoints(it) || !w.retag("radarr:1") {
		t.Fatal("worth less than the version online")
	}
	if it = *c.DB.GetItem("radarr:1"); *it.ArrScore <= 2800 || c.needsPoints(it) || w.retag("radarr:1") {
		t.Fatal(it.Path, *it.ArrScore)
	}
	f.unmon = true
	if !unmonitorsMissing(c, "radarr") {
		t.Fatal("a new name would un-monitor the film")
	}
}

// All the President's Men, 26 December 2026: 3965 points before, 2550 after. Radarr would have taken the old release back.
func TestTheFileThatWasReplacedIsWorthLess(t *testing.T) {
	c, _ := newTestCtx(t)
	n := func(i int) *int { return &i }
	five := int64(5)
	it := Item{Key: "radarr-1", Path: "/m/Film.2020-GRP.mkv", ArrScore: n(3965), Status: "running", Size: 5}
	if c.replacedScore(it) != 3965 {
		t.Fatal("the file about to be replaced")
	}
	it.Path, it.ArrScore = "/m/Film.2020.AudioGraft5000-GRP.mkv", n(7940)
	if c.replacedScore(it) != 7940 {
		t.Fatal("made here, and about to be replaced")
	}
	for _, x := range [][2]int{{3965, 2550}, {2550, 4250}, {5000, 5250}} {
		c.DB.AddChange("radarr-1", "applied", Change{ScoreBefore: n(x[0]), ScoreAfter: n(x[1]), SizeAfter: &five})
	}
	it.Path, it.ArrScore, it.Status = "/m/Film.2020.AudioGraft250-GRP.mkv", n(5250), "done"
	if got := c.replacedScore(it); got != 5000 { // finished: its own score does not count
		t.Fatal(got)
	}
	c.DB.AddChange("radarr-1", "applied", Change{ScoreBefore: n(7940), ScoreAfter: n(5440), SizeAfter: &five})
	if got := c.replacedScore(it); got != 7940 {
		t.Fatal("a file made here was worth more", got)
	}
}

// A profile that gives -10000 to a name without sound hid the points of every track (26 December 2026: AudioGraft500 for a DTS:X).
func TestTheNameWithoutSoundIsPunished(t *testing.T) {
	c, f := rating(t)
	f.add("No Audio", `^Film.2020.2160p-GRP$`, -10000)
	it := Item{Key: "radarr-1", App: "radarr", ProfileID: 1, OrigLang: "eng"}
	n, why, ok := c.bonusOf(it, "Film.2020.2160p.DDP.5.1.AudioGraft-GRP", []media.AudioTrack{{Cls: "dtshd_ma", Lang: "eng", Channels: 6}}, 0)
	if !ok || n < 2000 {
		t.Fatal(n, why)
	}
}
