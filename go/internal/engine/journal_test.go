//go:build cgo

package engine

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/planner"
	"github.com/flipou83/audiograft/internal/releases"
)

// What the journals of the owner's server showed on 23 and 24 December 2026.

// "Is.God.Is.2026.HDR.2160P.WEB.H265-POKE" was refused at 19:52 (another cut), and its copy from another indexer was
// downloaded to be refused again at 20:12.
func TestTheCopiesOfARefusedVersionAreNotDownloaded(t *testing.T) {
	needTools(t)
	c, dir := newTestCtx(t)
	target, rel := filepath.Join(dir, "lib", "Film.mkv"), filepath.Join(dir, "rel.mkv")
	makeFilm(t, target, "40", "1")
	makeFilm(t, rel, "160", "2")
	cur, _ := media.Probe(target, media.DefaultOptions)
	mi, _ := media.Probe(rel, media.DefaultOptions)
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film", "path": target, "arr_id": 1})
	name := "Film.2026.HDR.2160P.WEB.H265-POKE"
	for _, r := range []Rel{{GUID: "g1", Title: name, Size: 10e9}, {GUID: "g2", Title: "Film 2026 HDR 2160P WEB H265-POKE", Size: 10.2e9},
		{GUID: "far", Title: name, Size: 30e9}, {GUID: "other", Title: "Film.2026.2160p.WEB-DL.H265-W4K", Size: 10e9}} {
		r.Protocol = "usenet"
		c.DB.SaveRelease("radarr-1", r)
	}
	src := SourceFromMedia("g1", "release", name, mi)
	plan := &planner.Combo{VideoSource: "g1", KeepBase: []int{0}, BaseTitle: name}
	real := map[string]*Real{"g1": {Path: rel, MI: mi, Src: src}}
	_, retry, err := c.alignAndPlan("radarr-1", *c.DB.GetItem("radarr-1"), plan, cur, SourceFromMedia("existing", "existing", "Film", cur), []*Cand{{S: src}}, real, "eng", target, nil)
	if !retry || err != nil {
		t.Fatal(retry, err)
	}
	got := c.DB.TriedGuids("radarr-1")
	if !got["g1"] || !got["g2"] || got["far"] || got["other"] {
		t.Fatalf("the refused one and its copy, nothing else: %v", got)
	}
}

// The start of a film says how long the film is: another cut is not downloaded to find it out.
func TestAnotherCutIsSeenBeforeTheDownload(t *testing.T) {
	needTools(t)
	c, dir := newTestCtx(t)
	film := filepath.Join(dir, "film.mkv")
	sh(t, "ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc2=s=1280x720:r=1:d=600", "-f", "lavfi", "-i", "sine=d=600", "-c:v", "mpeg4", "-c:a", "ac3", "-metadata:s:a:0", "language=eng", film)
	data, _ := os.ReadFile(film)
	news := &newsroom{pass: "good"}
	nzb := news.post(data, func(int) bool { return false })
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go news.serve(l)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/nzb" {
			_, _ = fmt.Fprint(w, nzb)
			return
		}
		_, _ = fmt.Fprintf(w, `{"config":{"servers":[{"host":"127.0.0.1","port":%d,"ssl":0,"username":"me","enable":1}]}}`, l.Addr().(*net.TCPAddr).Port)
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"sabnzbd": config.Map{"enabled": true, "url": srv.URL, "api_key": "k", "category": "audiograft"},
		"usenet": config.Map{"enabled": true, "password": "good"}})
	lookOff.until = time.Time{}
	item := Item{Key: "radarr-1", App: "radarr", Title: "Film"}
	c.DB.UpsertItem(item.Key, F{"app": "radarr", "title": "Film"})
	name := "Film.2020.720p.WEB-DL.DD2.0-GRP"
	for i, k := range []struct {
		yours float64
		drop  bool
	}{{760, true}, {600.5, false}, {640, false}, {600 * 1.001, false}} { // 160 s more; the same; a longer ending; another speed
		g := fmt.Sprint("g", i)
		raw := Rel{GUID: g, Title: name, Protocol: "usenet", Size: 5e9, DownloadURL: srv.URL + "/nzb"}
		c.DB.SaveRelease(item.Key, raw)
		cand := &Cand{S: &planner.Source{ID: g, Title: name}, Raw: raw}
		failed := map[string]bool{}
		c.lookBefore(item.Key, item, []*Cand{cand}, []string{g}, map[string]bool{}, failed, k.yours)
		if failed[g] != k.drop {
			t.Errorf("your file lasts %.0f s, this one 600 s: left out %v", k.yours, failed[g])
		}
	}
	// two versions of the very same length were downloaded, and their sound drifts: a third one from the same disc is not fetched
	for i, l := range []float64{600.2, 599.9} {
		g := fmt.Sprint("seen", i)
		c.DB.SaveRelease(item.Key, Rel{GUID: g, Title: fmt.Sprint("Film.2020.1080p.BluRay-G", i), Protocol: "usenet", Size: 9e9})
		c.DB.SetReleaseInfo(item.Key, g, releases.View{Probed: 2, Length: l}, 2)
		c.DB.AddAttempt(item.Key, g, "x", "failed", "sound drifts by up to 268 ms: different cut or speed")
		raw := Rel{GUID: "last" + g, Title: "Film.2020.1080p.BluRay-LAST", Protocol: "usenet", Size: 9e9, DownloadURL: srv.URL + "/nzb"}
		c.DB.SaveRelease(item.Key, raw)
		failed := map[string]bool{}
		c.lookBefore(item.Key, item, []*Cand{{S: &planner.Source{ID: raw.GUID, Title: raw.Title}, Raw: raw}}, []string{raw.GUID}, map[string]bool{}, failed, 600.5)
		if failed[raw.GUID] != (i == 1) {
			t.Errorf("after %d refused ones: left out %v", i+1, failed[raw.GUID])
		}
	}
}

// Tdarr was switched off for good: each film was slowed down and got two or three warnings (34 films on 24 December).
func TestATdarrThatIsOffIsLeftAlone(t *testing.T) {
	c, _ := newTestCtx(t)
	asked, answer := 0, 502
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { asked++; w.WriteHeader(answer) }))
	defer srv.Close()
	cfg := config.Map{"tdarr": config.Map{"enabled": true, "url": srv.URL}}
	for i := 0; i < 10; i++ {
		c.tdarrRequeue(fmt.Sprint("radarr-", i), cfg, "lib", "/m/old.mkv", "/m/new.mkv")
	}
	warned := 0
	for _, l := range c.DB.Logs("", 0, 1000) {
		if l.Level == "warning" {
			warned++
		}
	}
	if asked > 3 || warned != 1 {
		t.Fatalf("%d questions and %d warnings for ten films", asked, warned)
	}
}

// Toy Story 4, 25 December 2026: the DTS-HD lent by one version was damaged. The picture of the other version was blamed for it
// (a perfect 4K), and the same damaged sound came back in the next two assemblies.
func TestTheVersionWithTheDamagedSoundIsTheOneSetAside(t *testing.T) {
	needTools(t)
	c, dir := newTestCtx(t)
	good, bad, base, tmp := filepath.Join(dir, "good.mkv"), filepath.Join(dir, "bad.mkv"), filepath.Join(dir, "base.mkv"), filepath.Join(dir, "new.mkv")
	makeFilm(t, base, "120", "1")
	makeFilm(t, good, "120", "1")
	sh(t, "ffmpeg", "-v", "error", "-y", "-i", good, "-map", "0:a", "-c", "copy", bad)
	b, _ := os.ReadFile(bad)
	for k := 1; k < 6; k++ { // five places, a few packets each
		for i := k * len(b) / 6; i < k*len(b)/6+1500; i += 9 {
			b[i] ^= 0x5a
		}
	}
	_ = os.WriteFile(bad, b, 0o644)
	sh(t, "ffmpeg", "-v", "error", "-y", "-i", base, "-i", good, "-i", bad, "-map", "0", "-map", "1:a", "-map", "2:a", "-c", "copy", tmp)
	nw, _ := media.Probe(tmp, media.DefaultOptions)
	plan := StoredPlan{Donors: []PlanDonor{{ID: "good"}, {ID: "bad"}}}
	seen := "3 damaged places, the first at 0:41:37: [dca @ 0x24c98300] Too many segments per XLL frame"
	if !reSoundError.MatchString(seen) || reSoundError.MatchString("13 damaged places, the first at 0:14:07: [hevc @ 0x178cd140] CABAC_MAX_BIN : 7") {
		t.Fatal("the sound, not the picture")
	}
	fault := map[string]bool{}
	if l := c.damagedSound(plan, nw, tmp, [][]int{{1}, {2}}, fault, seen); len(l) != 1 || aboutThePicture(l[0]) || !fault["bad"] || fault["good"] {
		t.Fatal(l, fault)
	}
	if l := c.damagedSound(plan, nw, tmp, [][]int{{0}, {1}}, map[string]bool{}, seen); len(l) != 0 {
		t.Fatal("no lender is damaged: it is the sound that came with the picture", l)
	}
}

// Of two versions that lend their sound, only the one out of step is set aside.
func TestOnlyTheVersionOutOfStepIsSetAside(t *testing.T) {
	needTools(t)
	c, dir := newTestCtx(t)
	answeringRadarr(t, c, "radarr", nil)
	base, good, late, tmp := filepath.Join(dir, "base.mkv"), filepath.Join(dir, "good.mkv"), filepath.Join(dir, "late.mkv"), filepath.Join(dir, "new.mkv")
	makeFilm(t, base, "300", "1")
	sh(t, "ffmpeg", "-v", "error", "-y", "-i", base, "-map", "0:a", "-c", "copy", "-metadata:s:a:0", "language=fra", good)
	sh(t, "ffmpeg", "-v", "error", "-y", "-i", base, "-map", "0:a", "-af", "adelay=300", "-t", "300", "-c:a", "ac3", "-metadata:s:a:0", "language=ita", late)
	sh(t, "ffmpeg", "-v", "error", "-y", "-i", base, "-i", good, "-i", late, "-map", "0", "-map", "1:a", "-map", "2:a", "-c", "copy", tmp)
	sp := &StoredPlan{Keep: []int{0}}
	sp.Base.ID, sp.Base.Path = "existing", base
	for _, x := range [][3]string{{"good", good, "fra"}, {"late", late, "ita"}} {
		sp.Donors = append(sp.Donors, PlanDonor{ID: x[0], Path: x[1], Tracks: []PlanTrack{{Lang: x[2], Cls: "ac3", Name: x[2]}}})
	}
	storePlan(t, c, "radarr-1", "radarr", base, sp)
	bi, _ := media.Probe(base, media.DefaultOptions)
	_, err := c.verify("radarr-1", *sp, bi, base, tmp, c.Config())
	if got := c.DB.TriedGuids("radarr-1"); err == nil || !got["late"] || got["good"] {
		t.Fatal(err, got)
	}
	// the report says what was found at each place, not only the worst figure
	l := c.Forensics()
	if len(l) != 1 {
		t.Fatal(l)
	}
	if said := strings.Join(l[0].Tests, "\n"); !strings.Contains(said, "SOUND AFTER the assembly: track 3 of the new file against ") ||
		!strings.Contains(said, " ms (") || !strings.Contains(said, "SOUND BEFORE the assembly, same file: ") {
		t.Fatal(said)
	}
}

func TestThePlacesOfAMeasureAreWritten(t *testing.T) {
	got := soundPlaces([]SyncPoint{{T: 288, Offset: 0.012, Conf: 0.81}, {T: 3725.4, Offset: -5.678, Conf: 0.4}})
	if want := "0:04:48 +12 ms (0.81), 1:02:05 -5678 ms (0.40)"; got != want {
		t.Fatalf("%q, wanted %q", got, want)
	}
	if got := soundPlaces(nil); got != "no place matches" {
		t.Fatal(got)
	}
}

// The journal of 24 December counted 98 names with the tag, the one of the 25th only 5: "Rename Files" in Radarr writes the names again.
func TestATagWipedByARenameComesBack(t *testing.T) {
	c, f := rating(t)
	p := filepath.Join(f.dir, "Film (2020) [2160p][TrueHD]-GRP.mkv")
	makeVideo(t, p)
	st, _ := os.Stat(p)
	size := st.Size()
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "arr_id": 1, "title": "Film (2020)", "path": p, "profile_id": 1, "orig_lang": "eng", "status": "done", "size": size})
	w := NewWorker(c, Hooks{})
	if c.needsPoints(*c.DB.GetItem("radarr:1")) {
		t.Fatal("not built here: its name is left alone")
	}
	c.DB.AddChange("radarr:1", "applied", Change{SizeAfter: &size})
	if !c.needsPoints(*c.DB.GetItem("radarr:1")) || !w.retag("radarr:1") {
		t.Fatal("the tag must come back")
	}
	it := *c.DB.GetItem("radarr:1")
	if !pointed(c.Config(), it.Path) || !strings.HasSuffix(it.Path, "-GRP.mkv") || !exists(it.Path) || c.needsPoints(it) {
		t.Fatal(it.Path)
	}
}

// Everything had been analysed again on request: "5607 files wait; at the pace of the last week that is about 39249 days".
func TestThePaceSurvivesANewAnalysis(t *testing.T) {
	c, _ := newTestCtx(t)
	for i := 0; i < 300; i++ {
		k := fmt.Sprint("radarr-", i)
		c.DB.UpsertItem(k, F{"app": "radarr", "title": k, "path": "/x/" + k, "status": "wanted"})
		if i < 70 {
			c.DB.AddChange(k, []string{"applied", "nothing"}[i%2], Change{})
		}
	}
	if s := c.Architect().Text(); !strings.Contains(s, "about 30 days") {
		t.Fatal(s)
	}
}

// Nothing in the journals said what Radarr, Sonarr, Prowlarr, SABnzbd, qBittorrent or Bazarr complained about.
func TestTheJournalSaysWhatTheProgramsSay(t *testing.T) {
	c, _ := newTestCtx(t)
	now, day := time.Now(), time.Now().Add(-26*time.Hour)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		say := func(f string, a ...any) { _, _ = fmt.Fprintf(w, f, a...) }
		switch p := r.URL.Path; {
		case strings.HasPrefix(p, "/bz") && strings.HasSuffix(p, "system/logs"):
			say(`{"data":[{"timestamp":"%s,000","type":"ERROR   ","message":"no provider"},{"timestamp":"%s,000","type":"INFO","message":"hello"}]}`, now.Format("2006-01-02 15:04:05"), now.Format("2006-01-02 15:04:05"))
		case strings.HasPrefix(p, "/bz") && strings.HasSuffix(p, "system/health"):
			say(`{"data":[{"object":"/tv","issue":"not accessible"}]}`)
		case strings.HasPrefix(p, "/bz"):
			say(`{"data":{"bazarr_version":"1.5"}}`)
		case strings.HasSuffix(p, "system/status"):
			say(`{"appName":"Radarr","version":"6.0"}`)
		case strings.HasSuffix(p, "/health"):
			say(`[{"type":"warning","message":"Indexers unavailable due to failures: NZBFinder"}]`)
		case strings.HasSuffix(p, "/log") && r.URL.Query().Get("level") == "warn":
			l := func(at time.Time, n int) string {
				return fmt.Sprintf(`{"time":"%s","level":"error","logger":"DownloadService","message":"Import failed, path does not exist: 'Film %d' from 203.0.113.9 or 192.168.1.19","exceptionType":"IOException"}`, at.UTC().Format(time.RFC3339), n)
			}
			say(`{"records":[%s,%s,%s]}`, l(now, 1), l(now, 2), l(day, 3))
		case r.URL.Query().Get("mode") == "version":
			say(`{"version":"4.5"}`)
		case r.URL.Query().Get("mode") == "warnings":
			say(`{"warnings":[{"type":"WARNING","text":"Too many connections to server news https://x/api?apikey=0123456789abcdef","time":%d}]}`, now.Unix())
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	sec := func(u string) config.Map { return config.Map{"enabled": true, "url": u, "api_key": "k"} }
	_ = c.Cfg.Update(config.Map{"radarr": sec(srv.URL), "sonarr": sec("http://127.0.0.1:1"), "sabnzbd": sec(srv.URL), "bazarr": sec(srv.URL + "/bz")})
	out := c.ProgramsText(now.Add(-6*time.Hour), clients.Redact)
	for _, s := range []string{"  Radarr 6.0", "[warning] Indexers unavailable due to failures: NZBFinder", "2 times, ", "[error] DownloadService: Import failed", "IOException",
		"(an address) or 192.168.1.19", "Sonarr  · cannot be asked", "SABnzbd 4.5", "Too many connections", "Bazarr 1.5", "/tv: not accessible", "[error] no provider"} {
		if !strings.Contains(out, s) {
			t.Errorf("missing %q in\n%s", s, out)
		}
	}
	if strings.Contains(out, "hello") || strings.Contains(out, "0123456789") || strings.Contains(out, "203.0.113.9") || strings.Contains(out, "3 times") {
		t.Error(out)
	}
}

// Only the last 3000 lines were read: the warnings of 14:38 to 18:21 on 24 December were in no journal. They are counted now.
func TestTheJournalKeepsEveryWarning(t *testing.T) {
	c, _ := newTestCtx(t)
	c.Warn("radarr-1", "Skipping 'A.2020-X': SABnzbd: Repair failed, not enough repair blocks (12 short)")
	c.Warn("radarr-2", "Skipping 'B.2021-Y': SABnzbd: Repair failed, not enough repair blocks (3400 short)")
	for i := 0; i < 3500; i++ {
		c.Log("radarr-3", "a line")
	}
	c.DB.AddTiming("job:process", 100)
	c.MarkTimes()
	c.DB.AddTiming("job:process", 30)
	c.DB.AddChange("radarr-1", "failed", Change{Note: "x"})
	c.DB.AddChange("radarr-1", "failed", Change{Note: "x"})
	if s := c.TroublesText(time.Now().Add(-time.Hour), clients.Redact); !strings.Contains(s, "2 times, 2 files") || !strings.Contains(s, "(2)") {
		t.Error(s)
	}
	if s := c.TimesText(); !strings.Contains(s, "job:process 1 times, 30 s each") || !strings.Contains(s, "2 failed") {
		t.Error(s)
	}
	if s := c.AgainText(7); !strings.Contains(s, "radarr-1): 2 times") {
		t.Error(s)
	}
	for i := 0; i < 5; i++ {
		c.logOnce("radarr-9", "aside", "17 indexers")
	}
	if n := len(c.DB.Logs("radarr-9", 0, 100)); n != 1 {
		t.Error("said once", n)
	}
}
