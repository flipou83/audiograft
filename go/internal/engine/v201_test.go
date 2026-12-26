//go:build cgo

package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/planner"
	"github.com/flipou83/audiograft/internal/store"
)

func scanned(t *testing.T, key, p string) store.Entry {
	t.Helper()
	var e store.Entry
	raw := fmt.Sprintf(`{"key":%q,"app":"radarr","title":"F","path":%q,"video":{"codec":"h264","res":"1080p"},"audio":[{"lang":"eng","cls":"ac3","channels":6}]}`, key, p)
	if err := json.Unmarshal([]byte(raw), &e); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestAScanKeepsTheWaitsOfTheFailures(t *testing.T) {
	c, dir := newTestCtx(t)
	p := filepath.Join(dir, "F.mkv")
	write(t, p, "x")
	st, _ := os.Stat(p)
	base := F{"app": "radarr", "title": "F", "path": p, "size": st.Size(), "mtime": float64(st.ModTime().Unix()), "status": "failed", "current": `{"video":{"codec":"h264"},"audio":[{"lang":"eng"}]}`}
	add := func(key, note string, fails int, age float64) {
		c.DB.UpsertItem(key, base)
		c.DB.UpdateItem(key, F{"note": note, "fail_count": fails})
		_ = c.DB.x("UPDATE items SET updated=? WHERE key=?", Now()-age, key)
	}
	add("radarr:1", "verification failed (kept track 1 changed) - your original file was NOT touched", 4, 3600)
	add("radarr:2", "mkvmerge failed: boom", 3, 3600)
	add("radarr:3", "file not found - check path mapping", 0, 3600)
	before := NextTry(*c.DB.GetItem("radarr:1"), Now())
	c.Mirror([]store.Entry{scanned(t, "radarr:1", p), scanned(t, "radarr:2", p), scanned(t, "radarr:3", p)})
	if it := c.DB.GetItem("radarr:1"); it.Status != "failed" || absf(NextTry(*it, Now())-before) > 1 {
		t.Errorf("the waiting time changed: %s, %.0f s", it.Status, NextTry(*it, Now())-before)
	}
	if it := c.DB.GetItem("radarr:2"); it.Status != "failed" {
		t.Errorf("a file given up is back at once: %s", it.Status)
	}
	if it := c.DB.GetItem("radarr:3"); it.Status == "failed" {
		t.Error("a file that can be seen again must be judged again")
	}
	// a month later the one given up gets another chance
	_ = c.DB.x("UPDATE items SET updated=? WHERE key='radarr:2'", Now()-31*86400)
	_ = c.Cfg.Update(config.Map{"auto_search": true, "search_confirmed": true})
	c.setPreflight(Preflight{State: "ok"})
	w := NewWorker(c, Hooks{})
	w.lastScan = time.Now()
	w.autoRetry(c.Config())
	if it := c.DB.GetItem("radarr:2"); it.Status != "wanted" || it.FailCount != 0 {
		t.Errorf("after a month: %s %d", it.Status, it.FailCount)
	}
}

func TestUsenetGoesOnWithoutQbittorrent(t *testing.T) {
	c, _ := newTestCtx(t)
	up := atomic.Bool{}
	qb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !up.Load() {
			hj, _, _ := w.(http.Hijacker).Hijack()
			hj.Close()
			return
		}
		fmt.Fprint(w, "v5.0.0")
	}))
	defer qb.Close()
	_ = c.Cfg.Update(config.Map{"auto_search": true, "search_confirmed": true, "search": config.Map{"protocol_priority": "usenet_first"}, "qbittorrent": config.Map{"url": qb.URL},
		"sabnzbd": config.Map{"enabled": true, "url": "http://127.0.0.1:2", "api_key": "k"}})
	w := NewWorker(c, Hooks{})
	c.setPreflight(Preflight{State: "ok"})
	w.lastScan = time.Now()
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "usenet film", "status": "ready"})
	c.DB.UpsertItem("radarr:2", F{"app": "radarr", "title": "its torrent is under way", "status": "ready"})
	c.DB.DlAdd("qbit", "h", "radarr:2", "x", 1, "g")
	c.serviceAway(&Away{"qBittorrent", "connection refused"})
	if f := w.feed(c.Config()); f.Why == "away" || !w.queued[tag{"process", "radarr:1"}] || w.queued[tag{"process", "radarr:2"}] {
		t.Errorf("%+v %v", f, w.queued)
	}
	it := *c.DB.GetItem("radarr:1")
	if p := c.protocols(it); len(p) != 1 || p[0] != "usenet" {
		t.Errorf("while it is away: %v", p)
	}
	up.Store(true)
	c.out.tor.until = time.Now()
	if p := c.protocols(it); len(p) != 2 || c.TorrentsAway() {
		t.Errorf("once it is back: %v", p)
	}
	// someone who only takes torrents: everything waits, as before
	up.Store(false)
	_ = c.Cfg.Update(config.Map{"search": config.Map{"protocol_priority": "torrent_only"}})
	c.serviceAway(&Away{"qBittorrent", "connection refused"})
	if c.WaitingFor() != "qBittorrent" {
		t.Error("torrents only: the work must wait")
	}
}

func TestAJobLeftPausedIsStartedAgain(t *testing.T) {
	old := heldFor
	heldFor = 0.05
	defer func() { heldFor = old }()
	run := func(always, whole bool) (resumed int32, err error) {
		c, dir := newTestCtx(t)
		film := filepath.Join(dir, "x", "film.mkv")
		write(t, film, "x")
		var n atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			switch {
			case q.Get("name") == "resume":
				if q.Get("value") != "n1" {
					t.Errorf("another job was resumed: %s", q.Get("value"))
				}
				n.Add(1)
				fmt.Fprint(w, `{"status":true}`)
			case q.Get("mode") == "queue" && (always || n.Load() == 0):
				fmt.Fprintf(w, `{"queue":{"paused":%v,"slots":[{"nzo_id":"n1","status":"Paused","mb":"1000","percentage":"40","filename":"x"}]}}`, whole)
			case q.Get("mode") == "queue":
				fmt.Fprint(w, `{"queue":{"paused":false,"slots":[]}}`)
			default:
				fmt.Fprintf(w, `{"history":{"slots":[{"nzo_id":"n1","status":"Completed","storage":%q}]}}`, filepath.Dir(film))
			}
		}))
		defer srv.Close()
		_ = c.Cfg.Update(config.Map{"sabnzbd": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
		looks := 0
		stop := errors.New("still waiting")
		c.Sleep = func(time.Duration) {
			time.Sleep(2 * time.Millisecond)
			if looks++; looks > 300 {
				panic(stop)
			}
		}
		defer func() {
			if r := recover(); r != nil {
				resumed, err = n.Load(), stop
			}
		}()
		_, err = c.WaitDone(Handle{Client: "sab", ID: "n1"}, Item{Key: "k"}, func(float64, string) {}, time.Hour, time.Hour)
		return n.Load(), err
	}
	if n, err := run(false, false); n != 1 || err != nil {
		t.Errorf("paused once: resumed %d times, %v", n, err)
	}
	if n, err := run(true, false); n != heldTries || err == nil || !strings.Contains(err.Error(), "keeps pausing") {
		t.Errorf("always paused again: %d %v", n, err)
	}
	if n, err := run(true, true); n != 0 || err == nil || !strings.Contains(err.Error(), "still waiting") {
		t.Errorf("the whole queue is paused by its owner: %d %v", n, err)
	}
}

// A file nobody can read is replaced, and only once the new one is ready.
func TestAnUnreadableFileIsReplacedLast(t *testing.T) {
	needTools(t)
	for _, x := range []struct {
		minutes int
		ok      bool
	}{{7, true}, {90, false}} {
		c, dir := newTestCtx(t)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/customformat"), strings.HasSuffix(r.URL.Path, "/qualitydefinition"):
				fmt.Fprint(w, `[]`)
			case strings.Contains(r.URL.Path, "/command/"):
				fmt.Fprint(w, `{"status":"completed"}`)
			case strings.HasSuffix(r.URL.Path, "/moviefile"):
				fmt.Fprint(w, `[{"id":1,"customFormatScore":10}]`)
			default:
				fmt.Fprintf(w, `{"id":1,"runtime":%d}`, x.minutes)
			}
		}))
		defer srv.Close()
		_ = c.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}, "after": config.Map{"tag_manage": false}})
		target, rel := filepath.Join(dir, "lib", "F", "F.mkv"), filepath.Join(dir, "dl", "rel.mkv")
		write(t, target, "NOT A FILM")
		makeFilm(t, rel, "400", "1")
		c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "F", "path": target, "arr_id": 1, "search_id": 1, "status": "failed", "note": "the file could not be read"})
		if _, err := c.readCurrent(*c.DB.GetItem("radarr-1"), target, media.DefaultOptions); err == nil {
			t.Fatal("nothing was asked: it stays unreadable")
		}
		if err := c.AskReplacement("radarr-1", whyUnreadable, "asked"); err != nil {
			t.Fatal(err)
		}
		if !exists(target) {
			t.Fatal("the old file left at once")
		}
		item := *c.DB.GetItem("radarr-1")
		if !c.Damaged(item) {
			t.Fatal("it must be treated like a damaged file")
		}
		cur, err := c.readCurrent(item, target, media.DefaultOptions)
		if err != nil || !cur.Approx {
			t.Fatalf("%+v %v", cur, err)
		}
		mi, _ := media.Probe(rel, media.DefaultOptions)
		mi.Video.Res = "1080p"
		src := SourceFromMedia("g", "release", "F.2000.1080p.BluRay.x264-GRP", mi)
		P := c.EffectivePrefs(item)
		plan, why := planner.Plan(P, "eng", SourceFromMedia("existing", "existing", "F", cur), []*planner.Source{src}, c.planOpts(item, c.Config(), nil, 0, nil, nil, nil))
		if plan == nil {
			t.Fatalf("no plan: %s", why)
		}
		sp, retry, err := c.alignAndPlan("radarr-1", item, plan, cur, SourceFromMedia("existing", "existing", "F", cur), []*Cand{{S: src}},
			map[string]*Real{"g": {Path: rel, MI: mi, Src: src}}, "eng", target, nil)
		if !x.ok {
			if err == nil && !retry {
				t.Error("a film of 7 minutes for one of 90 was accepted")
			}
			continue
		}
		if err != nil || retry {
			t.Fatalf("%v %v %v", retry, err, c.DB.Logs("radarr-1", 0, 20))
		}
		b, _ := json.Marshal(sp)
		c.DB.UpdateItem("radarr-1", F{"plan": string(b), "status": "queued"})
		if err := c.Finalize("radarr-1"); err != nil {
			t.Fatal(err)
		}
		now := c.DB.GetItem("radarr-1")
		if got, err := media.Probe(c.Local(now.Path), media.Options{}); err != nil || got.Duration < 390 {
			t.Fatalf("%+v %v", got, err)
		}
		if c.replaceAsked(*now) != "" {
			t.Error("the wish is fulfilled")
		}
	}
}

func TestStoppedDuringTheVideoCheck(t *testing.T) {
	c, dir := newTestCtx(t)
	target := filepath.Join(dir, "F.mkv")
	write(t, target, "film")
	sp := &StoredPlan{Keep: []int{0}}
	sp.Base.ID, sp.Base.Path = "g", filepath.Join(dir, "gone.mkv")
	storePlan(t, c, "radarr-1", "radarr", target, sp)
	c.DB.KVSet("early:radarr-1", true)
	c.RunGuarded("radarr-1", c.Finalize)
	if it := c.DB.GetItem("radarr-1"); it.Status != "wanted" || it.Checked != 0 || it.FailCount != 0 {
		t.Errorf("%s %q %d", it.Status, it.Note, it.FailCount)
	}
	if n := c.DB.ChangeCounts()["failed"]; n != 0 {
		t.Errorf("written down as a failure (%d)", n)
	}
	var b bool
	if c.DB.KVGet("early:radarr-1", &b) {
		t.Error("the note must be used once")
	}
}

func TestNothingBetterIsNotForMonthsWhenAVersionOnlyWaits(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("a", F{"app": "radarr", "title": "a", "status": "wanted"})
	c.DB.UpsertItem("b", F{"app": "radarr", "title": "b", "status": "wanted"})
	run := func(key string, left bool) float64 {
		c.RunGuarded(key, func(string) error {
			if left {
				c.lookAgainIn(key, 7200)
			}
			return &UpToDate{Msg: "nothing better"}
		})
		return c.DB.GetItem(key).Checked + recheckDays(c.Config())*86400 - Now()
	}
	if d := run("a", true); d < 7000 || d > 7300 {
		t.Errorf("looked at again in %.0f s", d)
	}
	if d := run("b", false); d < 80*86400 {
		t.Errorf("an ordinary answer: %.0f s", d)
	}
	if d := run("a", false); d < 80*86400 {
		t.Errorf("the note must be used once: %.0f s", d)
	}
}

// A failed verification has more tries than the other problems: what is written must say how many ("try 5 of 3" was seen).
func TestTheTryOfAVerificationSaysItsOwnMaximum(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film", "path": "/x.mkv", "status": "failed", "checked": Now(), "fail_count": 4,
		"note": "verification failed (added track is 81 ms out of sync) - your original file was NOT touched"})
	_ = c.DB.x("UPDATE items SET updated=?", Now()-10*86400)
	_ = c.Cfg.Update(config.Map{"auto_search": true, "search_confirmed": true})
	w := NewWorker(c, Hooks{})
	w.lastScan = time.Now()
	c.setPreflight(Preflight{State: "ok"})
	w.autoRetry(c.Config())
	want := fmt.Sprintf("try 5 of %d, by itself", MaxTries("verify"))
	for _, h := range c.DB.History("radarr-1", 10) {
		if h.Event == "auto_retry" {
			if h.Detail != want {
				t.Fatalf("written %q, expected %q", h.Detail, want)
			}
			return
		}
	}
	t.Fatal("no try was made")
}
