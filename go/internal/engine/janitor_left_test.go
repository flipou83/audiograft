package engine

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
)

// A folder of Audiograft's own download directory that the database does not know and nothing needs is removed;
// a recent one, and a folder in another directory, stay.
func TestSweepRemovesUnknownLeftovers(t *testing.T) {
	c, dir := newTestCtx(t)
	cat := filepath.Join(dir, "a", "b", "audiograft")
	_ = c.Cfg.Update(config.Map{"sabnzbd": config.Map{"category": "audiograft"}})
	write(t, filepath.Join(cat, "known", "x.mkv"), "x")
	write(t, filepath.Join(cat, "old-leftover", "y.mkv"), "y")
	write(t, filepath.Join(cat, "fresh", "z.mkv"), "z")
	other := filepath.Join(dir, "a", "b", "radarr-stuff", "keep")
	write(t, filepath.Join(other, "k.mkv"), "k")
	c.DB.DlAdd("sab", "id1", "radarr:1", "known", 1, "g")
	c.DB.DlRoot("sab", "id1", filepath.Join(cat, "known"))
	old := time.Now().Add(-2 * time.Hour)
	for _, p := range []string{filepath.Join(cat, "known"), filepath.Join(cat, "old-leftover")} {
		_ = os.Chtimes(p, old, old)
	}
	c.DB.DlRelease("sab", "id1")
	got := c.Sweep(false, false, false)
	if _, err := os.Stat(filepath.Join(cat, "old-leftover")); err == nil {
		t.Fatalf("leftover still there, sweep said %v", got)
	}
	if _, err := os.Stat(filepath.Join(cat, "fresh")); err != nil {
		t.Fatal("a recent folder must stay")
	}
	if _, err := os.Stat(filepath.Join(other, "k.mkv")); err != nil {
		t.Fatal("a folder outside Audiograft's own directory must stay")
	}
}

// A SABnzbd job of Audiograft's category that no worker uses is removed even while it sits in the queue, after the
// grace time; one used by a running file, or one just added, stays.
func TestSweepRemovesUnusedQueuedJobs(t *testing.T) {
	var deleted []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case q.Get("name") == "delete":
			deleted = append(deleted, q.Get("mode")+":"+q.Get("value"))
			_, _ = w.Write([]byte(`{"status":true}`))
		case q.Get("mode") == "queue":
			_, _ = w.Write([]byte(`{"queue":{"slots":[` +
				`{"nzo_id":"orphan","cat":"audiograft","filename":"Old.Film"},` +
				`{"nzo_id":"used","cat":"audiograft","filename":"Busy.Film"},` +
				`{"nzo_id":"other","cat":"movies","filename":"Radarr.Film"}]}}`))
		default:
			_, _ = w.Write([]byte(`{"history":{"slots":[]}}`))
		}
	}))
	defer srv.Close()
	c, _ := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"sabnzbd": config.Map{"enabled": true, "url": srv.URL, "api_key": "k", "category": "audiograft"}})
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "Busy", "path": "/x.mkv", "status": "running"})
	c.DB.DlAdd("sab", "used", "radarr:1", "Busy.Film", 1, "g")
	c.Sweep(false, false, false) // first sight of the unknown job: it gets the grace time
	if len(deleted) != 0 {
		t.Fatalf("removed too early: %v", deleted)
	}
	firstSeen[clientID{"sab", "orphan"}] = Now() - 2*grace
	c.Sweep(false, false, false)
	got := strings.Join(deleted, ",")
	if !strings.Contains(got, "orphan") || strings.Contains(got, "used") || strings.Contains(got, "other") {
		t.Fatalf("removed: %q", got)
	}
}

func TestAnIndexerThatMakesSabWaitIsSetAside(t *testing.T) {
	c, _ := newTestCtx(t)
	if c.IndexerCooling("NZBgeek") {
		t.Fatal("cooling at the start")
	}
	c.CoolIndexer("NZBgeek")
	if !c.IndexerCooling("NZBgeek") || c.IndexerCooling("Other") || c.IndexerCooling("") {
		t.Fatal("only the indexer that made SABnzbd wait is set aside")
	}
	if !AsFetchWait(&FetchWait{DownloadError{"x"}}) || AsFetchWait(dlErr("y")) {
		t.Fatal("error kind")
	}
	coolMu.Lock()
	delete(cooling, "NZBgeek")
	coolMu.Unlock()
}

// The versions a file's preparation downloaded and kept stay while the file is "ready", however old they are.
func TestSweepKeepsDownloadsOfReadyFiles(t *testing.T) {
	var deleted []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case q.Get("name") == "delete":
			deleted = append(deleted, q.Get("value"))
			_, _ = w.Write([]byte(`{"status":true}`))
		case q.Get("mode") == "history":
			_, _ = w.Write([]byte(`{"history":{"slots":[{"nzo_id":"kept","category":"audiograft","name":"Kept.Film","status":"Completed","completed":1}]}}`))
		default:
			_, _ = w.Write([]byte(`{"queue":{"slots":[]}}`))
		}
	}))
	defer srv.Close()
	c, _ := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"sabnzbd": config.Map{"enabled": true, "url": srv.URL, "api_key": "k", "category": "audiograft"}})
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "Ready", "path": "/x.mkv", "status": "ready"})
	c.DB.DlAdd("sab", "kept", "radarr:1", "Kept.Film", 1, "g")
	_ = c.DB.x("UPDATE downloads SET started=? WHERE ref=?", Now()-5*3600, "sab:kept") // old: only the kept version of the file protects it
	_ = c.DB.x("INSERT INTO releases(item_key,guid,title,indexer,protocol,size,seeders,cf_score,info,probed,status,raw) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)",
		"radarr:1", "gk", "Kept.Film", "", "usenet", 1, 0, 0, `{"cache":{"path":"/nowhere","handle":{"client":"sab","id":"kept"}}}`, 2, "", "{}")
	c.Sweep(false, false, false)
	if len(deleted) != 0 {
		t.Fatalf("a download kept for a ready file was removed: %v", deleted)
	}
}

// A file that failed and tried again leaves one finished job per try: those finished more than 2 hours ago go,
// unless a version kept for the file points at them; the one finished recently stays.
func TestSweepRemovesOldFinishedJobsOfAFileBeingWorkedOn(t *testing.T) {
	var deleted []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case q.Get("name") == "delete":
			deleted = append(deleted, q.Get("value"))
			_, _ = w.Write([]byte(`{"status":true}`))
		case q.Get("mode") == "queue":
			_, _ = w.Write([]byte(`{"queue":{"slots":[{"nzo_id":"running","cat":"audiograft","filename":"Film"}]}}`))
		default:
			_, _ = w.Write([]byte(fmt.Sprintf(`{"history":{"slots":[`+
				`{"nzo_id":"old1","category":"audiograft","name":"Film A","status":"Completed","completed":%f},`+
				`{"nzo_id":"kept","category":"audiograft","name":"Film B","status":"Completed","completed":%f},`+
				`{"nzo_id":"new","category":"audiograft","name":"Film C","status":"Completed","completed":%f}]}}`, Now()-5*3600, Now()-8*3600, Now()-3600)))
		}
	}))
	defer srv.Close()
	c, _ := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"sabnzbd": config.Map{"enabled": true, "url": srv.URL, "api_key": "k", "category": "audiograft"}})
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "Film", "path": "/x.mkv", "status": "running"})
	for i, id := range []string{"old1", "kept", "new", "running"} {
		c.DB.DlAdd("sab", id, "radarr:1", "Film", 1, "g"+id)
		c.DB.x("UPDATE downloads SET started=? WHERE ref=?", Now()-float64(10-i)*3600, "sab:"+id)
	}
	// a version of this file kept for its work, which lives in the finished job "kept"
	c.DB.x("INSERT INTO releases(item_key,guid,title,indexer,protocol,size,seeders,cf_score,info,probed,status,raw) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)",
		"radarr:1", "gkept", "Film B", "", "usenet", 1, 0, 0, `{"cache":{"path":"/nowhere","handle":{"client":"sab","id":"kept"}}}`, 2, "", "{}")
	c.holdDownload("radarr:1", Handle{Client: "sab", ID: "running"}) // the job of the film is at work
	c.Sweep(false, false, false)
	got := strings.Join(deleted, ",")
	if !strings.Contains(got, "old1") || strings.Contains(got, "kept") || strings.Contains(got, "new") || strings.Contains(got, "running") {
		t.Fatalf("removed: %q", got)
	}
}

// While a file is being worked on, the versions its job already downloaded stay, however long the other downloads take.
func TestSweepKeepsWhatARunningJobHolds(t *testing.T) {
	var deleted []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case q.Get("name") == "delete":
			deleted = append(deleted, q.Get("value"))
			_, _ = w.Write([]byte(`{"status":true}`))
		case q.Get("mode") == "queue":
			_, _ = w.Write([]byte(`{"queue":{"slots":[]}}`))
		default:
			_, _ = w.Write([]byte(fmt.Sprintf(`{"history":{"slots":[`+
				`{"nzo_id":"held","category":"audiograft","name":"Dragon 1","status":"Completed","completed":%f},`+
				`{"nzo_id":"leftover","category":"audiograft","name":"Dragon 2","status":"Completed","completed":%f}]}}`, Now()-9*3600, Now()-9*3600)))
		}
	}))
	defer srv.Close()
	c, _ := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"sabnzbd": config.Map{"enabled": true, "url": srv.URL, "api_key": "k", "category": "audiograft"}})
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "Dragon", "path": "/x.mkv", "status": "running"})
	for _, id := range []string{"held", "leftover"} {
		c.DB.DlAdd("sab", id, "radarr:1", "Dragon", 1, "g"+id)
		c.DB.x("UPDATE downloads SET started=? WHERE ref=?", Now()-10*3600, "sab:"+id)
	}
	c.holdDownload("radarr:1", Handle{Client: "sab", ID: "held"})
	c.Sweep(false, false, false)
	got := strings.Join(deleted, ",")
	if strings.Contains(got, "held") || !strings.Contains(got, "leftover") {
		t.Fatalf("removed: %q", got)
	}
	c.releaseDownloads("radarr:1")
	c.DB.UpdateItem("radarr:1", F{"status": "done"})
	c.Sweep(false, false, false)
	if !strings.Contains(strings.Join(deleted, ","), "held") {
		t.Fatal("once the work is over, nothing holds it any more")
	}
}
