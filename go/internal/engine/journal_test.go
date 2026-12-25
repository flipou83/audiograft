//go:build cgo

package engine

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/planner"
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
	_, retry, err := c.alignAndPlan("radarr-1", *c.DB.GetItem("radarr-1"), plan, cur, SourceFromMedia("existing", "existing", "Film", cur), []*Cand{{S: src}}, real, "eng", target)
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
