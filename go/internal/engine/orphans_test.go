//go:build cgo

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

func TestOrphansOfTheDownloadFolders(t *testing.T) {
	c, _ := newTestCtx(t)
	root := t.TempDir()
	put := func(p string, days float64) string {
		p = filepath.Join(root, p)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, make([]byte, 2000), 0o644)
		at := time.Now().Add(-time.Duration(days*24) * time.Hour)
		_ = os.Chtimes(p, at, at)
		_ = os.Chtimes(filepath.Dir(p), at, at)
		return p
	}
	seeding := put("torrents/movies/Seeding.2020/a.mkv", 30)
	lost := put("torrents/movies/Lost.2020/a.mkv", 30)
	recent := put("torrents/movies/Recent.2020/a.mkv", 1)
	importing := put("torrents/movies/Importing.2020/a.mkv", 30)
	own := put("complete/audiograft/Mine.2020/a.mkv", 30)
	failed := put("complete/movies/_FAILED_Old.2020/a.mkv", 30)
	job := put("complete/movies/Job.2020/a.mkv", 30)
	film := put("library/Film (2020)/Film.mkv", 300)
	down, other := false, false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch p := r.URL.Path; {
		case p == "/api/v3/downloadclient":
			more := ""
			if other {
				more = `,{"enable":true,"implementation":"Transmission","fields":[]}`
			}
			fmt.Fprintf(w, `[{"enable":true,"implementation":"QBittorrent","fields":[{"name":"movieCategory","value":"movies"}]},{"enable":true,"implementation":"Sabnzbd","fields":[{"name":"movieCategory","value":"movies"}]}%s]`, more)
		case p == "/api/v3/queue":
			fmt.Fprintf(w, `{"records":[{"id":1,"downloadId":"X","title":"Importing.2020","outputPath":%q}]}`, filepath.Dir(importing))
		case p == "/api/v3/rootfolder":
			fmt.Fprintf(w, `[{"path":%q}]`, root+"/library")
		case strings.HasSuffix(p, "auth/login"):
			fmt.Fprint(w, "Ok.")
		case strings.HasSuffix(p, "torrents/info"):
			if down {
				w.WriteHeader(500)
				return
			}
			fmt.Fprintf(w, `[{"hash":"a","name":"Seeding.2020","category":"movies","save_path":%q,"content_path":%q}]`, root+"/torrents/movies", filepath.Dir(seeding))
		case q.Get("mode") == "queue":
			fmt.Fprint(w, `{"queue":{"slots":[]}}`)
		case q.Get("mode") == "history":
			fmt.Fprintf(w, `{"history":{"slots":[{"nzo_id":"1","name":"Job.2020","category":"movies","storage":%q,"completed":%d}]}}`, filepath.Dir(job), time.Now().Unix()-3600)
		default:
			fmt.Fprint(w, `{}`)
		}
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}, "qbittorrent": config.Map{"url": srv.URL, "username": "u", "password": "p"},
		"sabnzbd": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
	w := NewWorker(c, Hooks{})
	all := []string{seeding, lost, recent, importing, own, failed, job, film}
	there := func(want ...string) {
		t.Helper()
		for _, p := range all {
			w := true
			for _, x := range want {
				w = w && x != p
			}
			if exists(p) != w {
				t.Errorf("%s: %v", strings.TrimPrefix(p, root), exists(p))
			}
		}
	}
	w.orphanRound()
	there()
	if o := c.OrphanState(); len(o.Now) != 2 || !strings.Contains(c.OrphanText(), "2 now") || !strings.Contains(c.OrphanText(), "Lost.2020") || !strings.Contains(c.OrphanText(), "_FAILED_Old") {
		t.Fatal("only counted as long as the box is not ticked:", c.OrphanText())
	}
	_ = c.Cfg.Update(config.Map{"orphans": config.Map{"on": true}})
	last := c.OrphanState().Last
	down = true
	w.orphanRound()
	down, other = false, true
	w.orphanRound()
	other = false
	there()
	if c.OrphanState().Last != last {
		t.Fatal("a program that does not answer, or that is not known: nothing is done")
	}
	w.orphanRound()
	there(lost, failed)
	aside := root + "/torrents/movies/" + orphanDir + "/Lost.2020"
	if !exists(aside) || c.OrphanState().Aside != 2 {
		t.Fatal("put aside, not deleted")
	}
	w.orphanRound()
	if !exists(aside) {
		t.Fatal("never deleted without a number of days")
	}
	_ = c.Cfg.Update(config.Map{"orphans": config.Map{"delete_days": 14}})
	w.orphanRound()
	if !exists(aside) {
		t.Fatal("its days are counted from the moment it was put aside")
	}
	old := time.Now().Add(-15 * 24 * time.Hour)
	_ = os.Chtimes(aside, old, old)
	w.orphanRound()
	if exists(aside) {
		t.Fatal("fifteen days later")
	}
	there(lost, failed)
}

// Radarr downloads with SABnzbd, which Audiograft may not ask: nobody can say what is in use, so nothing is an orphan.
func TestNoOrphanWhenSabnzbdIsUnknown(t *testing.T) {
	c, _ := newTestCtx(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"enable":true,"implementation":"Sabnzbd","fields":[{"name":"movieCategory","value":"movies"}]}]`)
	}))
	defer srv.Close()
	for _, on := range []bool{false, true} {
		_ = c.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}, "sabnzbd": config.Map{"enabled": on, "url": srv.URL, "api_key": "k"}})
		if _, _, known, err := c.arrClients(); err != nil || known != on {
			t.Error(on, known, err)
		}
	}
}
