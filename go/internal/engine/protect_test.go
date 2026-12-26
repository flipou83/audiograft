//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/planner"
)

func lsDir(t *testing.T, dir string) string {
	t.Helper()
	ents, _ := os.ReadDir(dir)
	var n []string
	for _, e := range ents {
		n = append(n, e.Name())
	}
	return strings.Join(n, " | ")
}

// film makes a small real video: secs long, one noise track (seed) and nothing else.
func makeFilm(t *testing.T, p, secs, seed string) {
	t.Helper()
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	out, err := exec.Command("ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc=size=320x180:rate=10:duration="+secs,
		"-f", "lavfi", "-i", "anoisesrc=r=48000:a=0.4:seed="+seed+":duration="+secs, "-map", "0:v", "-map", "1:a", "-c:v", "libx264", "-preset", "ultrafast",
		"-c:a", "ac3", "-metadata:s:a:0", "language=eng", "-f", "matroska", p).CombinedOutput()
	if err != nil {
		t.Fatalf("ffmpeg: %v %s", err, out)
	}
}

// answeringRadarr answers everything Finalize asks; onParse is called at each reading of a name.
func answeringRadarr(t *testing.T, c *Ctx, app string, onParse func()) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		p := r.URL.Path
		switch {
		case strings.HasSuffix(p, "/parse"):
			if onParse != nil {
				onParse()
			}
			_, _ = w.Write([]byte(`{"customFormatScore":10,"customFormats":[]}`))
		case strings.Contains(p, "/command/"):
			_, _ = w.Write([]byte(`{"status":"completed"}`))
		case strings.HasSuffix(p, "/moviefile"), strings.HasSuffix(p, "/episodefile"):
			_, _ = w.Write([]byte(`[{"id":1,"customFormatScore":10}]`))
		case strings.HasSuffix(p, "/customformat"), strings.HasSuffix(p, "/qualitydefinition"):
			_, _ = w.Write([]byte(`[]`))
		default:
			_, _ = w.Write([]byte(`{"id":1}`))
		}
	}))
	t.Cleanup(srv.Close)
	if err := c.Cfg.Update(config.Map{app: config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}, "after": config.Map{"tag_manage": false}}); err != nil {
		t.Fatal(err)
	}
}

func storePlan(t *testing.T, c *Ctx, key, app, target string, sp *StoredPlan) {
	t.Helper()
	st, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if sp.TargetSize == 0 {
		sp.TargetSize, sp.TargetMTime = st.Size(), float64(st.ModTime().UnixNano())/1e9
	}
	if sp.Donors == nil {
		sp.Donors = []PlanDonor{}
	}
	b, _ := json.Marshal(sp)
	c.DB.UpsertItem(key, F{"app": app, "title": "T", "path": target, "arr_id": 1, "search_id": 1, "series_id": 1, "status": "queued", "plan": string(b)})
}

// A release that brings video AND sound is compared with nothing: 8 s replace a 40 s film.
func TestShorterReleaseReplacesTheFilm(t *testing.T) {
	if _, err := exec.LookPath("mkvmerge"); err != nil {
		t.Skip("no mkvmerge")
	}
	c, dir := newTestCtx(t)
	answeringRadarr(t, c, "radarr", nil)
	target, rel := filepath.Join(dir, "lib", "Film", "Film.mkv"), filepath.Join(dir, "dl", "rel.mkv")
	makeFilm(t, target, "40", "1")
	makeFilm(t, rel, "8", "2")
	cur, err := media.Probe(target, media.DefaultOptions)
	if err != nil {
		t.Fatal(err)
	}
	mi, err := media.Probe(rel, media.DefaultOptions)
	if err != nil {
		t.Fatal(err)
	}
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film", "path": target, "arr_id": 1})
	item := *c.DB.GetItem("radarr-1")
	src := SourceFromMedia("g", "release", "Film.2000.1080p.BluRay.x264-GRP", mi)
	plan := &planner.Combo{VideoSource: "g", KeepBase: []int{0}, BaseTitle: src.Title}
	cands := []*Cand{{S: src}}
	sp, retry, err := c.alignAndPlan("radarr-1", item, plan, cur, SourceFromMedia("existing", "existing", "Film", cur), cands,
		map[string]*Real{"g": {Path: rel, MI: mi, Src: src}}, "eng", target, nil)
	if err != nil || retry {
		return // refused: what we want
	}
	storePlan(t, c, "radarr-1", "radarr", target, sp)
	if err := c.Finalize("radarr-1"); err != nil {
		return
	}
	after, err := media.Probe(c.DB.GetItem("radarr-1").Path, media.DefaultOptions)
	if err != nil {
		t.Fatal(err)
	}
	if after.Duration < cur.Duration/2 {
		t.Fatalf("a film of %.0f s was replaced by one of %.0f s and the original is gone: %s", cur.Duration, after.Duration, lsDir(t, filepath.Dir(target)))
	}
}

// The same during the assembly and the checks (minutes): nothing looks at the library file again before the swap.
func TestFileChangedDuringTheAssembly(t *testing.T) {
	if _, err := exec.LookPath("mkvmerge"); err != nil {
		t.Skip("no mkvmerge")
	}
	c, dir := newTestCtx(t)
	target, rel := filepath.Join(dir, "lib", "Film", "Film.mkv"), filepath.Join(dir, "dl", "rel.mkv")
	makeFilm(t, target, "8", "1")
	makeFilm(t, rel, "8", "2")
	answeringRadarr(t, c, "radarr", func() { // names are read once the new file is verified, just before the swap
		if fi, e := os.Stat(target); e == nil && fi.Size() > 1000 {
			_ = os.WriteFile(target, []byte("RADARR UPGRADE"), 0o644)
		}
	})
	sp := &StoredPlan{Keep: []int{0}, NewTitle: "Film.2000.1080p-GRP"}
	sp.Base.ID, sp.Base.Path = "g", rel
	storePlan(t, c, "radarr-1", "radarr", target, sp)
	if err := c.Finalize("radarr-1"); err == nil {
		t.Fatalf("the file Radarr put in place during the assembly was deleted without a word: %s", lsDir(t, filepath.Dir(target)))
	}
}

// The video of a season pack: the episode takes the name of the pack and loses its number.
func TestEpisodeTakesTheNameOfTheSeasonPack(t *testing.T) {
	if _, err := exec.LookPath("mkvmerge"); err != nil {
		t.Skip("no mkvmerge")
	}
	c, dir := newTestCtx(t)
	answeringRadarr(t, c, "sonarr", nil)
	target, rel := filepath.Join(dir, "lib", "Show", "Show - S02E05.mkv"), filepath.Join(dir, "dl", "Show.S02E05.mkv")
	makeFilm(t, target, "8", "1")
	makeFilm(t, rel, "8", "2")
	mi, _ := media.Probe(rel, media.DefaultOptions)
	se, ep := 2, 5
	c.DB.UpsertItem("sonarr-1", F{"app": "sonarr", "title": "Show S02E05", "path": target, "season": se, "episode": ep})
	sp := &StoredPlan{Keep: []int{0}, NewTitle: c.newTitle(*c.DB.GetItem("sonarr-1"), &planner.Combo{VideoSource: "g", BaseTitle: "Show.S02.1080p.BluRay.x265-GRP",
		FinalAudio: []planner.FinalAudio{{Cls: "ac3", Channels: 1, Lang: "eng"}}}, mi.Video)}
	sp.Base.ID, sp.Base.Path = "g", rel
	storePlan(t, c, "sonarr-1", "sonarr", target, sp)
	if err := c.Finalize("sonarr-1"); err != nil {
		t.Fatal(err)
	}
	if l := lsDir(t, filepath.Dir(target)); !strings.Contains(strings.ToUpper(l), "E05") {
		t.Fatalf("the episode number is gone from the file name: %s", l)
	}
}

// noiseAt is an endless reproducible soundtrack: the sample number i of the film `seed`.
func noiseAt(seed uint64, i int) float32 {
	x := uint64(i)*0x9E3779B97F4A7C15 + seed*0xD1B54A32D192ED03
	x ^= x >> 30
	x *= 0xBF58476D1CE4E5B9
	x ^= x >> 27
	x *= 0x94D049BB133111EB
	x ^= x >> 31
	return float32(int32(uint32(x))) / math.MaxInt32 * 0.3
}

// Same film, but the donor has one more scene of 30 s after 25 % of the film (another cut): two hours, usual settings.
func TestAnotherCutIsAccepted(t *testing.T) {
	const dur, scene = 7200.0, 30.0
	const at = 0.25 * dur
	dec := func(path string, ord int, start, d float64) []float32 {
		out := make([]float32, int(d*SR))
		for i := range out {
			n := int(start*SR) + i
			switch {
			case ord == 0 || float64(n)/SR < at:
				out[i] = noiseAt(1, n)
			case float64(n)/SR < at+scene:
				out[i] = noiseAt(2, n)
			default:
				out[i] = noiseAt(1, n-int(scene*SR))
			}
		}
		return out
	}
	s := &Syncer{Decode: dec}
	r := s.Measure("base", 0, "donor", 1, dur, dur+scene, MeasureOpts{MaxShift: 60, TolMS: 60, Every: 600})
	if r.OK || !strings.Contains(r.Reason, "another cut") {
		t.Errorf("sound 30 s late for 75%% of the film: OK=%v %s", r.OK, r.Reason)
	}
}

func fakeQbit(t *testing.T, h func(path string, r *http.Request) string) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseMultipartForm(1 << 20)
		_ = r.ParseForm()
		fmt.Fprint(w, h(strings.TrimPrefix(r.URL.Path, "/api/v2/"), r))
	}))
	t.Cleanup(s.Close)
	return s.URL
}

// 2. Qbittorrent at 99.92 %, stalled for ever: 40 MB of a 50 GB film are missing.
func TestIncompleteTorrentIsTakenAsFinished(t *testing.T) {
	c, dir := newTestCtx(t)
	write(t, filepath.Join(dir, "f.mkv"), "x")
	u := fakeQbit(t, func(p string, r *http.Request) string {
		switch p {
		case "torrents/info":
			return fmt.Sprintf(`[{"hash":"h1","name":"Film","state":"stalledDL","progress":0.9992,"completion_on":-1,"save_path":%q}]`, dir)
		case "torrents/files":
			return `[{"index":0,"name":"f.mkv","size":53687091200,"progress":0.9992}]`
		}
		return "Ok."
	})
	setClients(t, c, u, "")
	_ = c.Cfg.Update(config.Map{"download": config.Map{"torrent_stall_hours": 0.000001}})
	n := 0
	p, err := c.WaitDone(Handle{Client: "qbit", ID: "h1", File: &DlFile{0, "f.mkv", 53687091200}}, Item{Key: "radarr:1"}, func(float64, string) { n++ }, time.Second, time.Second)
	if err == nil {
		t.Fatalf("a torrent at 99.92 %% (43 MB missing, stalled) was given as finished: %s", filepath.Base(p))
	}
}

// A version whose name says "upscale" may give its sound. The file keeps its good picture: it is not "built from an
// upscale" and must not be offered for deletion.
func TestUpscaleUsedOnlyForItsSound(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "Film", "status": "done"})
	c.DB.AddChange("radarr:1", "applied", Change{Title: "Film", VideoBefore: "HEVC 2160p", VideoAfter: "HEVC 2160p",
		Sources: []map[string]any{{"guid": "g", "release": "Film.2013.2160p.AI.Upscale.TrueHD.Atmos-GRP", "gives": []string{"audio: English TrueHD Atmos 7.1"}}}})
	if l := c.UpscaledApplied(); len(l) > 0 {
		t.Fatalf("a file that only took the SOUND of an upscale is listed for deletion: %+v", l[0])
	}
}

// A small trailer beside the film must not pass for the film when an interrupted swap is repaired.
func TestTrailerDoesNotBlockTheRecovery(t *testing.T) {
	c, dir := newTestCtx(t)
	lib := filepath.Join(dir, "lib", "Film (2000)")
	target := filepath.Join(lib, "Film (2000).mkv")
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film", "path": target})
	write(t, target+".audiograft-old", strings.Repeat("ORIGINAL", 1000))
	write(t, filepath.Join(lib, "Film (2000)-trailer.mkv"), "trailer")
	if n := c.RecoverInterruptedSwaps(); n != 1 || !exists(target) {
		t.Fatalf("recovered %d: %s", n, lsDir(t, lib))
	}
}

// The library file is replaced while the versions are being downloaded: the plan made for the old one is dropped.
func TestFileChangedDuringTheDownload(t *testing.T) {
	c, dir := newTestCtx(t)
	target, rel := filepath.Join(dir, "lib", "Film", "Film.mkv"), filepath.Join(dir, "dl", "rel.mkv")
	makeFilm(t, target, "8", "1")
	makeFilm(t, rel, "8", "1")
	cur, _ := media.Probe(target, media.DefaultOptions)
	mi, _ := media.Probe(rel, media.DefaultOptions)
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film", "path": target, "arr_id": 1})
	write(t, target, "A BETTER FILE")
	src := SourceFromMedia("g", "release", "Film.2000.1080p.BluRay.x264-GRP", mi)
	sp, _, err := c.alignAndPlan("radarr-1", *c.DB.GetItem("radarr-1"), &planner.Combo{VideoSource: "existing", KeepBase: []int{0}}, cur,
		SourceFromMedia("existing", "existing", "Film", cur), []*Cand{{S: src}}, map[string]*Real{}, "eng", target, nil)
	if err == nil {
		t.Fatalf("a plan was made against a file that is no longer there: %+v", sp)
	}
}

func TestPictureEndSeesAFileCutShort(t *testing.T) {
	dir := t.TempDir()
	whole, cut := filepath.Join(dir, "w.mkv"), filepath.Join(dir, "c.mkv")
	makeFilm(t, whole, "300", "1")
	b, _ := os.ReadFile(whole)
	_ = os.WriteFile(cut, b[:len(b)*55/100], 0o644)
	for p, bad := range map[string]bool{whole: false, cut: true} {
		mi, err := media.Probe(p, media.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if _, why := pictureEnd(mi, p); (why != "") != bad {
			t.Errorf("%s: length %.0f, said %q", filepath.Base(p), mi.Duration, why)
		}
	}
}

// Everything that decides whether another version may take the film's place.
func TestSameFilm(t *testing.T) {
	dir := t.TempDir()
	mk := func(name, secs, seed string) (string, *media.Info) {
		p := filepath.Join(dir, name)
		makeFilm(t, p, secs, seed)
		mi, err := media.Probe(p, media.DefaultOptions)
		if err != nil {
			t.Fatal(err)
		}
		return p, mi
	}
	c, _ := newTestCtx(t)
	lib, cur := mk("lib.mkv", "400", "1")
	for _, x := range []struct {
		name, secs, seed string
		lang             string
		ok               bool
	}{
		{"same", "400", "1", "eng", true},
		{"longer end", "410", "1", "eng", true},
		{"one episode of two", "200", "1", "eng", false},
		{"another film of the same length", "400", "7", "eng", false},
		{"dub, same length", "400", "7", "fra", true},
		{"dub, 40 s more", "440", "7", "fra", false},
	} {
		p, mi := mk("n"+x.secs+x.seed+".mkv", x.secs, x.seed)
		mi.Audio[0].Lang = x.lang
		if why := c.sameFilm(cur, lib, mi, p, "eng", false); (why == "") != x.ok {
			t.Errorf("%s: %q", x.name, why)
		}
	}
	// 24 against 23.976 images per second is a normal difference, not a shorter film
	if d, _ := lengthGap(7200, 7200*1000.0/1001); math.Abs(d) > 1 {
		t.Errorf("23.976: %v s", d)
	}
	if d, _ := lengthGap(7200, 7200*24.0/25); math.Abs(d) > 1 {
		t.Errorf("PAL: %v s", d)
	}
}

func TestKeepsEpisode(t *testing.T) {
	it := Item{App: "sonarr"}
	for _, x := range []struct {
		old, new string
		ok       bool
	}{
		{"/tv/Show - S02E05 - Title.mkv", "Show.S02E05.1080p-GRP", true},
		{"/tv/Show - S02E05 - Title.mkv", "Show.S02.1080p-GRP", false},
		{"/tv/Show - S01E01-E02.mkv", "Show.S01E01E02.1080p", true},
		{"/tv/Show - S01E01-02.mkv", "Show.S01E01-E02.1080p", true},
		{"/tv/Show - S01E01E02.mkv", "Show.S01E01.1080p", false},
		{"/tv/Show - 2024-01-05.mkv", "Show.2024.01.05.1080p", false}, // nothing sure: the present name stays
	} {
		if got := keepsEpisode(it, x.new, x.old); got != x.ok {
			t.Errorf("%s -> %s: %v", x.old, x.new, got)
		}
	}
	if !keepsEpisode(Item{App: "radarr"}, "Film.2000", "/f/x.mkv") {
		t.Error("films are not concerned")
	}
}

// A plan stored before this check existed (or before a restart) goes through it too.
func TestAnOldPlanIsCheckedBeforeTheSwap(t *testing.T) {
	if _, err := exec.LookPath("mkvmerge"); err != nil {
		t.Skip("no mkvmerge")
	}
	c, dir := newTestCtx(t)
	answeringRadarr(t, c, "radarr", nil)
	target, rel := filepath.Join(dir, "lib", "Film", "Film.mkv"), filepath.Join(dir, "dl", "rel.mkv")
	makeFilm(t, target, "80", "1")
	makeFilm(t, rel, "40", "1")
	before, _ := os.ReadFile(target)
	sp := &StoredPlan{Keep: []int{0}}
	sp.Base.ID, sp.Base.Path = "g", rel
	storePlan(t, c, "radarr-1", "radarr", target, sp)
	if err := c.Finalize("radarr-1"); err == nil {
		t.Fatal("a film twice shorter took the place of the film")
	}
	if after, _ := os.ReadFile(target); string(after) != string(before) {
		t.Fatal("the library file was touched")
	}
}
