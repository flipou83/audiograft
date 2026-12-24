//go:build cgo

package engine

import (
	"errors"
	"math"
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
)

// "original" is a real language: a file that has it does not lack it, and one without it looks for it by its name.
func TestOriginalIsARealLanguage(t *testing.T) {
	P := planner.Prefs{Audio: planner.AudioPrefs{Languages: []string{"original", "eng", "fra"}}}
	has := func(l ...string) *media.Info {
		mi := &media.Info{}
		for _, x := range l {
			mi.Audio = append(mi.Audio, media.AudioTrack{Lang: x})
		}
		return mi
	}
	for _, c := range []struct {
		cur  *media.Info
		orig string
		want string
	}{{has("eng", "fra"), "eng", ""}, {has("eng", "fra"), "Japanese", "jpn"}, {has("eng"), "eng", "fra"}, {has("eng", "fra"), "und", ""}, {has("bul", "eng", "fra"), "Bulgarian", ""}} {
		if got := strings.Join(NeededLanguages(P, c.cur, c.orig), ","); got != c.want {
			t.Errorf("%v original %s: %q, wanted %q", c.cur.Audio, c.orig, got, c.want)
		}
	}
}

// A French dub is compared with its own source when the new file only holds English to compare it with.
func TestADubIsComparedWithItsSource(t *testing.T) {
	shift := 0.0
	dec := func(path string, ord int, start, dur float64) []float32 {
		out := make([]float32, int(dur*SR))
		at := start
		if path == "donor" { // what the new file has at t, the donor has at t+0.5
			at = start - 0.5
		} else {
			at = start - shift
		}
		for i := range out {
			out[i] = noiseAt(77, int(math.Round(at*SR))+i)
		}
		return out
	}
	s := &Syncer{Decode: dec}
	tr := PlanTrack{Ordinal: 1, DelayMS: -500, Lang: "fra"}
	if ok, why := s.alignedLikeItsSource("donor", tr, "new", 2, 900, 60, 120); !ok {
		t.Fatalf("a good track is refused: %s", why)
	}
	shift = 1.5
	if ok, _ := s.alignedLikeItsSource("donor", tr, "new", 2, 900, 60, 120); ok {
		t.Fatal("a track 1.5 s late is accepted")
	}
}

func TestTinyDelaysAndEuropeanSpeed(t *testing.T) {
	d := 0.004
	s := &Syncer{Decode: func(path string, ord int, start, dur float64) []float32 {
		out := make([]float32, int(dur*SR))
		if path == "donor" {
			start -= d
		}
		for i := range out {
			out[i] = noiseAt(5, int(math.Round(start*SR))+i)
		}
		return out
	}}
	r := s.Measure("base", 0, "donor", 0, 3600, 3600, MeasureOpts{Every: 600})
	if !r.OK || r.DelayMS != 0 {
		t.Fatalf("4 ms are not worth moving the sound: %+v", r)
	}
	d = 0.2
	if r = s.Measure("base", 0, "donor", 0, 3600, 3600, MeasureOpts{Every: 600}); !r.OK || math.Abs(r.DelayMS+200) > 2 {
		t.Fatalf("200 ms: %v %v", r.OK, r.DelayMS)
	}
	if r = s.Measure("base", 0, "donor", 0, 7200, 6912, MeasureOpts{Every: 600}); r.OK || !strings.Contains(r.Reason, "European") {
		t.Fatalf("a sound sped up by 4 %% must be refused before the assembly: %+v", r.Reason)
	}
}

// A service that is away stops the line, costs nothing to the files, and the work goes on when it is back.
func TestAServiceThatIsAway(t *testing.T) {
	up := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !up {
			w.WriteHeader(503)
			return
		}
		_, _ = w.Write([]byte(`{"version":"4.5"}`))
	}))
	defer srv.Close()
	c, _ := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"sabnzbd": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
	if _, err := c.sab().Version(); !errors.Is(err, clients.ErrAway) {
		t.Fatalf("503 = away: %v", err)
	}
	c.DB.UpsertItem("a", F{"app": "radarr", "title": "A", "path": "/a", "status": "running", "checked": 5})
	c.RunGuarded("a", func(string) error { return awayOr("SABnzbd", clients.ErrAway) })
	it := c.DB.GetItem("a")
	if it.Status != "wanted" || it.FailCount != 0 || it.Checked != 5 || c.WaitingFor() != "SABnzbd" {
		t.Fatalf("%+v waiting for %q", it, c.WaitingFor())
	}
	c.out.now.until = time.Now().Add(-time.Second)
	if c.WaitingFor() != "SABnzbd" {
		t.Fatal("still away")
	}
	up = true
	c.out.now.until = time.Now().Add(-time.Second)
	if s := c.WaitingFor(); s != "" {
		t.Fatalf("it is back: %q", s)
	}
	// a file that meets it again and again while the others are fine is the one with a problem
	for i := 0; i < 2; i++ {
		c.wentWell("other")
		c.RunGuarded("a", func(string) error { return &Away{"SABnzbd", "x"} })
	}
	if s := c.DB.GetItem("a").Status; s != "failed" {
		t.Fatalf("status %q", s)
	}
}

// Sonarr gave the improved episode a new number: it is still the same episode.
func TestRekeyKeepsEverything(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("sonarr-1", F{"app": "sonarr", "title": "S", "path": "/a", "status": "done"})
	c.DB.AddHistory("sonarr-1", "x", "y")
	c.DB.AddAttempt("sonarr-1", "g", "t", "failed", "r")
	c.DB.SaveRelease("sonarr-1", Rel{GUID: "g", Title: "t"})
	c.DB.Rekey("sonarr-1", "sonarr-2")
	if c.DB.GetItem("sonarr-1") != nil || c.DB.GetItem("sonarr-2") == nil || len(c.DB.History("sonarr-2", 5)) != 1 || !c.DB.TriedGuids("sonarr-2")["g"] ||
		len(c.DB.ListReleases("sonarr-2")) != 1 {
		t.Fatal("something was left behind")
	}
}

func TestADamagedDatabaseDeletesNothing(t *testing.T) {
	c, dir := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"sabnzbd": config.Map{"category": "audiograft"}, "after": config.Map{"cleanup_dirs": []any{filepath.Join(dir, "dl", "x", "audiograft")}}})
	p := filepath.Join(dir, "dl", "x", "audiograft", "Film", "f.mkv")
	write(t, p, "x")
	old := time.Now().Add(-48 * time.Hour)
	_ = os.Chtimes(filepath.Dir(p), old, old)
	_ = c.DB.x("ALTER TABLE items RENAME TO gone")
	c.Sweep(false, false, false)
	if !exists(p) {
		t.Fatal("the database did not answer, and the cleanup took that for 'nothing is needed'")
	}
	_ = c.DB.x("ALTER TABLE gone RENAME TO items")
	c.Sweep(false, false, false)
	if exists(p) {
		t.Fatal("a real leftover must still go")
	}
}

func TestTheMostUsefulFilesFirst(t *testing.T) {
	c, _ := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"search_order": "worth"})
	add := func(k, cur string, checked float64) {
		c.DB.UpsertItem(k, F{"app": "radarr", "title": k, "path": "/" + k, "size": 1, "status": "wanted", "checked": checked, "current": cur})
	}
	old := Now() - 200*86400
	add("old-poor-loved", `{"video":{"codec":"h264","hdr":"sdr"},"audio":[{"cls":"ac3","lang":"eng"}]}`, old)
	add("good-loved", `{"video":{"codec":"av1","hdr":"dv"},"audio":[{"cls":"truehd_atmos","lang":"eng"},{"cls":"ddp","lang":"fra"}]}`, 0)
	add("poor-unknown", `{"video":{"codec":"h264","hdr":"sdr"},"audio":[{"cls":"ac3","lang":"eng"}]}`, 0)
	add("poor-loved", `{"video":{"codec":"h264","hdr":"sdr"},"audio":[{"cls":"ac3","lang":"eng"}]}`, 0)
	c.interest = map[string]float64{"old-poor-loved": 3, "good-loved": 3, "poor-loved": 2.5}
	w := NewWorker(c, Hooks{})
	var got []string
	for _, i := range w.DueItems() {
		got = append(got, i.Key)
	}
	if s := strings.Join(got, " "); s != "poor-loved poor-unknown good-loved old-poor-loved" {
		t.Fatalf("order: %s", s)
	}
}

// Two versions lend the same sound: the small one is downloaded.
func TestTheLightestDonor(t *testing.T) {
	cur := &planner.Source{ID: "existing", Title: "Film.2019.2160p.x265", SizeGB: 15, Duration: 7200,
		Video: planner.Vid{Codec: "hevc", Res: "2160p", HDR: "hdr10"}, Tracks: []media.AudioTrack{{Lang: "eng", Cls: "ddp", Channels: 6}}}
	mk := func(id string, gb float64, here bool) *planner.Source {
		return &planner.Source{ID: id, Kind: "release", Title: "Film." + id, SizeGB: gb, Here: here, Video: planner.Vid{Codec: "h264", Res: "1080p"},
			Tracks: []media.AudioTrack{{Lang: "eng", Cls: "dtshd_ma", Channels: 8, Features: media.FeaturesOf("dtshd_ma")}}, VideoBlocked: []string{"test"}}
	}
	var P planner.Prefs
	P.Audio.Languages = []string{"eng"}
	for _, c := range []struct {
		l    []*planner.Source
		want string
	}{{[]*planner.Source{mk("big", 62, false), mk("small", 14, false)}, "small"}, {[]*planner.Source{mk("small", 14, false), mk("big", 62, false)}, "small"},
		{[]*planner.Source{mk("small", 14, false), mk("big", 62, true)}, "big"}} {
		p, why := planner.Plan(P, "eng", cur, c.l, planner.Options{NoRemux: true, Lightest: true})
		if p == nil {
			t.Fatal(why)
		}
		if p.Donors[0].Source != c.want {
			t.Errorf("taken: %s, wanted %s", p.Donors[0].Source, c.want)
		}
	}
}
