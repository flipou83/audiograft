//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
)

func TestGroupCommandsKeepWhatWasRefused(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.AddAttempt("k", "a", "A", "failed", "x")
	c.DB.AddAttempt("k", "b", "B", "rejected", "rejected by user")
	c.DB.ForgetTries("k")
	if l := c.DB.TriedGuids("k"); len(l) != 1 || !l["b"] {
		t.Fatalf("%v", l)
	}
}

func TestOldReleasesLeaveTheDatabase(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("k", F{"app": "radarr", "title": "k"})
	for i, x := range []struct {
		age    float64
		probed int
		status string
	}{{300, 0, "seen"}, {10, 0, "seen"}, {300, 2, "seen"}, {300, 0, "failed"}} {
		_ = c.DB.x("INSERT INTO releases(item_key,guid,title,last_seen,probed,status) VALUES('k',?,'t',?,?,?)", fmt.Sprint(i), Now()-x.age*86400, x.probed, x.status)
	}
	c.DB.Prune(30, 1000)
	left := ""
	for _, r := range c.DB.ListReleases("k") {
		left += r.Guid
	}
	if len(left) != 3 || strings.Contains(left, "0") {
		t.Fatalf("left: %s", left)
	}
}

func TestAFileRenamedByRadarrIsFollowed(t *testing.T) {
	c, dir := newTestCtx(t)
	now := filepath.Join(dir, "lib", "Film", "New name.mkv")
	write(t, now, "x")
	path := now
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := json.Marshal([]map[string]any{{"id": 5, "path": path}})
		_, _ = w.Write(b)
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
	old := filepath.Join(dir, "lib", "Film", "Old name.mkv")
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film", "path": old, "arr_id": 1})
	if s := c.HealMissing(*c.DB.GetItem("radarr-1")); s != "moved" || c.DB.GetItem("radarr-1").Path != now {
		t.Fatalf("%s %s", s, c.DB.GetItem("radarr-1").Path)
	}
	path = old // Radarr says the same name, and nothing is there
	c.DB.UpdateItem("radarr-1", F{"path": old})
	if s := c.HealMissing(*c.DB.GetItem("radarr-1")); s != "missing" {
		t.Fatal(s)
	}
}

func TestSkipOnAFileAtWork(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("k", F{"app": "radarr", "title": "k", "status": "running"})
	c.Skip("k")
	c.RunGuarded("k", func(string) error { c.Step("k", "next step", 1); return nil })
	it := c.DB.GetItem("k")
	if it.Status != "wanted" || it.Note != "Skipped by you" || Now()-it.Checked > 10 {
		t.Fatalf("%s %q %v", it.Status, it.Note, it.Checked)
	}
	c.DB.UpdateItem("k", F{"status": "running"})
	c.Cancel("k", false)
	c.RunGuarded("k", func(string) error { c.Step("k", "next step", 1); return nil })
	if it := c.DB.GetItem("k"); it.Note == "Skipped by you" {
		t.Fatal("the wish must be used once")
	}
}

func TestADeadNewsServerBlamesNoVersion(t *testing.T) {
	c, _ := newTestCtx(t)
	speed := "0"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"queue":{"paused":false,"status":"Downloading","kbpersec":%q,"slots":[{"nzo_id":"n1","status":"Downloading","mb":"1000","percentage":"40","filename":"x"}]}}`, speed)
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"sabnzbd": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
	c.Sleep = func(time.Duration) { time.Sleep(2 * time.Millisecond) }
	wait := func() error {
		_, err := c.WaitDone(Handle{Client: "sab", ID: "n1"}, Item{Key: "k"}, func(float64, string) {}, 30*time.Millisecond, time.Hour)
		return err
	}
	if err := wait(); !AsAway(err) {
		t.Errorf("nothing comes in for anybody: %v", err)
	}
	speed = "50000" // the others receive: this one is at fault
	if err := wait(); err == nil || AsAway(err) {
		t.Errorf("only this one is stuck: %v", err)
	}
}

func TestAMediaToolAtWorkIsSeen(t *testing.T) {
	needTools(t)
	cmd := exec.Command("ffmpeg", "-v", "error", "-nostdin", "-re", "-f", "lavfi", "-i", "anullsrc", "-t", "20", "-f", "null", "-")
	if err := cmd.Start(); err != nil {
		t.Skip(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	time.Sleep(300 * time.Millisecond)
	if !mediaToolRuns() {
		t.Error("ffmpeg is running")
	}
}

func TestTheTitleTellsTheLanguage(t *testing.T) {
	l := media.MarkFrench("Film", []media.AudioTrack{{Lang: "eng"}, {Lang: "und", Title: "VFQ"}, {Lang: "und", Title: "Surround"}})
	if l[1].Lang != "fra" || !l[1].IsVFQ() || l[2].Lang != "und" {
		t.Fatalf("%+v", l)
	}
}

// The questions of one step go out together; each site is still asked each question once.
func TestLanguageQuestionsAreAskedTogether(t *testing.T) {
	c, _ := newTestCtx(t)
	var now, most, asked atomic.Int32
	pr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/indexer"):
			fmt.Fprint(w, `[{"id":1,"name":"A","enable":true,"protocol":"usenet","priority":25},{"id":2,"name":"B","enable":true,"protocol":"usenet","priority":25}]`)
		case strings.HasSuffix(r.URL.Path, "/search"):
			asked.Add(1)
			n := now.Add(1)
			for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
			}
			time.Sleep(150 * time.Millisecond)
			now.Add(-1)
			fmt.Fprint(w, `[]`)
		default:
			fmt.Fprint(w, `[]`)
		}
	}))
	defer pr.Close()
	// (Radarr is this server too: looking for a machine called "radarr" can take seconds where the names are slow)
	_ = c.Cfg.Update(config.Map{"prowlarr": config.Map{"enabled": true, "url": pr.URL, "api_key": "k"}, "radarr": config.Map{"url": pr.URL, "api_key": "k"}})
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film"})
	t0 := time.Now()
	c.tierSearch("radarr-1", *c.DB.GetItem("radarr-1"), tier{"words", []string{"q1", "q2", "q3"}}, nil)
	if asked.Load() != 6 || most.Load() < 3 || time.Since(t0) > 700*time.Millisecond {
		t.Errorf("%d questions, %d at the same time, %s", asked.Load(), most.Load(), time.Since(t0))
	}
}
