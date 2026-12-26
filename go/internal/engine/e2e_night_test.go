//go:build cgo

package engine

import (
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/planner"
	"github.com/flipou83/audiograft/internal/store"
)

// Found by whole runs of the program on a small library of real films (see reports/e2e.md).

// Your own file is damaged and nobody knows it yet: what it gives never comes out the same, whatever is downloaded with it.
func TestAFailureThatComesFromYourFileSaysItIsDamaged(t *testing.T) {
	needTools(t)
	c, dir := newTestCtx(t)
	target := swapReady(t, c, dir, "")
	_ = c.Cfg.Update(config.Map{"integrity": config.Map{"new": true, "library": true, "gpu_device": ""}})
	NewWorker(c, Hooks{})
	makeFilm(t, target, "1800", "1") // (read in an instant, a shorter one has no time to tell its damaged places apart)
	b, _ := os.ReadFile(target)
	r := rand.New(rand.NewSource(1))
	for i := 1; i < 12; i++ {
		r.Read(b[len(b)*i/13 : len(b)*i/13+20000])
	}
	write(t, target, string(b))
	sp := &StoredPlan{Keep: []int{0}}
	sp.Base.ID, sp.Base.Path = "existing", target
	storePlan(t, c, "radarr-1", "radarr", target, sp)
	fi, _ := os.Stat(target)
	c.DB.UpdateItem("radarr-1", F{"size": fi.Size(), "mtime": float64(fi.ModTime().UnixNano()) / 1e9})
	if err := c.Finalize("radarr-1"); err == nil {
		t.Skip("these versions of the tools copy the damage exactly as it was: there is no failure to explain")
	}
	if it := c.DB.GetItem("radarr-1"); !c.Damaged(*it) {
		id, _ := fileCareID(target)
		t.Fatalf("the next try would do the same again: %q %q %d %+v", id, careID(it.Size, it.MTime), it.Size, c.DB.CareGet(careID(it.Size, it.MTime)))
	}
}

// The French sound of a version may not be in step with its own picture.
func TestADubOutOfStepWithItsOwnPictureIsNotKept(t *testing.T) {
	needTools(t)
	c, dir := newTestCtx(t)
	answeringRadarr(t, c, "radarr", nil)
	target := filepath.Join(dir, "lib", "F", "F.mkv")
	makeFilm(t, target, "400", "1")
	cur, _ := media.Probe(target, media.DefaultOptions)
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "F", "path": target, "arr_id": 1})
	for name, x := range map[string]struct {
		filter string
		kept   bool
	}{
		"in step":                 {"adelay=20", true},
		"half a second late":      {"adelay=500", false},
		"another cut at half way": {"asplit[p][q];[p]atrim=0:200,asetpts=N/SR/TB[p2];[q]atrim=197,asetpts=N/SR/TB[q2];[p2][q2]concat=n=2:v=0:a=1", false},
	} {
		rel := filepath.Join(dir, "dl", name+".mkv")
		_ = os.MkdirAll(filepath.Dir(rel), 0o755)
		sh(t, "ffmpeg", "-v", "error", "-y", "-i", target, "-filter_complex", "[0:a]"+x.filter+"[d]", "-map", "0:v", "-map", "0:a", "-map", "[d]", "-c:v", "copy", "-c:a", "ac3",
			"-metadata:s:a:0", "language=eng", "-metadata:s:a:1", "language=fre", rel)
		mi, err := media.Probe(rel, media.DefaultOptions)
		if err != nil {
			t.Fatal(err)
		}
		src := SourceFromMedia("g", "release", "F.2000.MULTi.1080p.BluRay.x264-GRP", mi)
		plan := &planner.Combo{VideoSource: "g", KeepBase: []int{0, 1}, BaseTitle: src.Title}
		_, retry, err := c.alignAndPlan("radarr-1", *c.DB.GetItem("radarr-1"), plan, cur, SourceFromMedia("existing", "existing", "F", cur), []*Cand{{S: src}},
			map[string]*Real{"g": {Path: rel, MI: mi, Src: src}}, "eng", target, nil)
		if err != nil || retry == x.kept || len(src.Tracks) != map[bool]int{true: 2, false: 1}[x.kept] {
			t.Errorf("%s: planned again %v, sounds left %d, %v", name, retry, len(src.Tracks), err)
		}
	}
}

// Another version is tried at once when the track that changed came with a downloaded one, or from a file now known to be damaged.
func TestATrackLostByADownloadedVersionIsNotWaitedFor(t *testing.T) {
	c, dir := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"integrity": config.Map{"library": true}})
	for _, x := range []struct {
		base, state, want string
	}{{"g", "", "wanted"}, {"existing", "", "failed"}, {"existing", "damaged", "wanted"}} {
		sp := &StoredPlan{}
		sp.Base.ID = x.base
		film := filepath.Join(dir, "f.mkv")
		write(t, film, "film")
		storePlan(t, c, "radarr-1", "radarr", film, sp)
		c.DB.UpdateItem("radarr-1", F{"size": 1, "mtime": 2, "fail_count": 0})
		c.DB.CareSet(CareRow{ID: careID(1, 2), State: x.state})
		c.RunGuarded("radarr-1", func(string) error { return skipf("verification failed (kept track 0 changed)") })
		if it := c.DB.GetItem("radarr-1"); it.Status != x.want {
			t.Errorf("picture of %q, file %q: %s", x.base, x.state, it.Status)
		}
	}
}

// A film prepared an hour ago starts its download: nothing has been stuck for an hour.
func TestANewJobDoesNotInheritTheClockOfTheLast(t *testing.T) {
	c, _ := newTestCtx(t)
	w := NewWorker(c, Hooks{})
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "F"})
	c.Step("radarr-1", "Done", 0)
	c.touchAt("radarr-1", time.Now().Add(-time.Hour))
	w.run(tag{"process", "radarr-1"})
	if d := w.StuckFor("process", "radarr-1"); d > 0 {
		t.Fatal("said to be stuck for", d)
	}
}

// A quick look at the start and the end does not see a hole in the middle, but mkvmerge has just gone through it.
func TestDamageMetWhileAssemblingIsLookedAt(t *testing.T) {
	needTools(t)
	c, dir := newTestCtx(t)
	target := swapReady(t, c, dir, "")
	_ = c.Cfg.Update(config.Map{"integrity": config.Map{"new": true, "gpu_device": ""}})
	NewWorker(c, Hooks{}).queued[tag{"process", "radarr-2"}] = true // another film waits: only a quick look
	rel := filepath.Join(dir, "dl", "rel.mkv")
	makeFilm(t, rel, "600", "1")
	makeFilm(t, target, "600", "1")
	hurt(t, rel, 700, 5, 7, 9, 11, 13)
	sp := &StoredPlan{Keep: []int{0}}
	sp.Base.ID, sp.Base.Path = "g", rel
	storePlan(t, c, "radarr-1", "radarr", target, sp)
	before, _ := fileCareID(target)
	err := c.Finalize("radarr-1")
	if after, _ := fileCareID(target); err == nil || after != before {
		t.Fatal("a damaged film took the place of a good one: ", err)
	} else if strings.Contains(err.Error(), "not identical") {
		t.Skip("this version of mkvmerge leaves pictures out: the comparison refuses the film before it is read")
	} else if !strings.Contains(err.Error(), "damaged file") {
		t.Fatal("refused for another reason: ", err)
	}
}

// hurt writes rubbish at some twentieths of a file.
func hurt(t *testing.T, p string, size int, places ...int) {
	t.Helper()
	b, _ := os.ReadFile(p)
	r := rand.New(rand.NewSource(1))
	for _, i := range places {
		r.Read(b[len(b)*i/20 : len(b)*i/20+size])
	}
	write(t, p, string(b))
}

// SABnzbd in trouble answers with an error page: no version is to blame.
func TestAnErrorPageOfSabIsNotHeldAgainstTheVersion(t *testing.T) {
	c, _ := newTestCtx(t)
	for name, x := range map[string]struct {
		code int
		body string
		well bool // it answers the other questions
		away bool
	}{
		"500 everywhere":        {500, "oops", false, true},
		"a page of the proxy":   {200, "<html>", false, true},
		"only this one refused": {500, "oops", true, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if x.well && r.URL.Query().Get("mode") != "addurl" {
				_, _ = w.Write([]byte(`{"queue":{"slots":[]}}`))
				return
			}
			w.WriteHeader(x.code)
			_, _ = w.Write([]byte(x.body))
		}))
		_ = c.Cfg.Update(config.Map{"sabnzbd": config.Map{"enabled": true, "url": srv.URL, "api_key": "k", "category": "audiograft"}})
		_, err := c.StartDownload(Rel{Protocol: "usenet", DownloadURL: "http://x/a.nzb"}, Item{Key: "radarr-1"}, "F.2000", "t", "g")
		srv.Close()
		if err == nil || AsAway(err) != x.away {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The share of the library is away during an inventory: what is known of the files is still true when it is back.
func TestALibraryAwayForAMomentForgetsNothing(t *testing.T) {
	c, dir := newTestCtx(t)
	lib := filepath.Join(dir, "lib")
	var all []store.Entry
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		p := filepath.Join(lib, n, n+".mkv")
		write(t, p, "data")
		e := scanned(t, "radarr-"+n, p)
		e.App = "radarr"
		all = append(all, e)
	}
	c.Mirror(all)
	c.DB.UpdateItem("radarr-a", F{"status": "done", "checked": 1000, "note": "improved"})
	c.DB.UpdateItem("radarr-b", F{"status": "no_source", "checked": 1000, "note": "not enough disk space", "fail_count": 1})
	_ = os.Rename(lib, lib+".away")
	c.Mirror(all)
	_ = os.Rename(lib+".away", lib)
	c.Mirror(all)
	a, b := c.DB.GetItem("radarr-a"), c.DB.GetItem("radarr-b")
	if a.Status != "done" || a.Note != "improved" || b.Status != "no_source" || b.FailCount != 1 {
		t.Fatalf("%s %q, %s %q", a.Status, a.Note, b.Status, b.Note)
	}
	// one file alone away: looked at again, not in three months
	_ = os.Rename(all[1].Path, all[1].Path+".x")
	c.Mirror(all)
	_ = os.Rename(all[1].Path+".x", all[1].Path)
	c.Mirror(all)
	if b = c.DB.GetItem("radarr-b"); b.Checked != 0 {
		t.Fatalf("%s, looked at %v", b.Status, b.Checked)
	}
}

// SABnzbd answers rubbish just when a download is to be picked up again: the same film is not fetched a second time.
func TestAnErrorPageOfSabStartsNoSecondDownload(t *testing.T) {
	c, _ := newTestCtx(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"sabnzbd": config.Map{"enabled": true, "url": srv.URL, "api_key": "k", "category": "audiograft"}})
	c.DB.DlAdd("sab", "J1", "radarr-1", "F.2000", 1, "g")
	if h := c.Reattach(Item{Key: "radarr-1"}, "g"); h == nil || h.ID != "J1" {
		t.Fatal("forgotten: it would be downloaded twice", h)
	}
}
