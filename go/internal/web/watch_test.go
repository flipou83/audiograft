package web

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/engine"
)

// fakeGitHub is one repository: private or not, with or without a STOP file; it keeps what is written in it.
type fakeGitHub struct {
	private, stop bool
	written       []string
}

func (f *fakeGitHub) serve(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer good-key" {
			w.WriteHeader(401)
			return
		}
		switch {
		case r.URL.Path == "/repos/me/journal":
			json.NewEncoder(w).Encode(map[string]any{"private": f.private})
		case strings.HasSuffix(r.URL.Path, "/contents/STOP") && f.stop:
			w.Write([]byte(`{}`))
		case r.Method == "PUT":
			b, _ := io.ReadAll(r.Body)
			var p struct{ Content string }
			json.Unmarshal(b, &p)
			text, _ := base64.StdEncoding.DecodeString(p.Content)
			f.written = append(f.written, string(text))
			w.WriteHeader(201)
		default:
			w.WriteHeader(404)
		}
	}))
	old := githubAPI
	githubAPI = srv.URL
	t.Cleanup(func() { githubAPI = old; srv.Close() })
}

func TestJournalOnlyGoesToAPrivateRepositoryAndCanBeStopped(t *testing.T) {
	gh := &fakeGitHub{private: true}
	gh.serve(t)
	send := func(repo, key string) (string, error) { return publish(repo, key, func() string { return "hello" }) }
	if msg, err := send("https://github.com/me/journal", "good-key"); err != nil || len(gh.written) != 1 || gh.written[0] != "hello" {
		t.Fatal(msg, err, gh.written)
	}
	gh.stop = true
	if msg, err := send("me/journal", "good-key"); err != nil || !strings.HasPrefix(msg, "Paused") || len(gh.written) != 1 {
		t.Fatal(msg, err, gh.written)
	}
	gh.stop, gh.private = false, false
	if _, err := send("me/journal", "good-key"); err == nil || len(gh.written) != 1 {
		t.Fatal("nothing may go to a public repository", err)
	}
	gh.private = true
	for _, bad := range [][2]string{{"me/journal", "wrong"}, {"me/journal", ""}, {"../x", "good-key"}, {"me/other", "good-key"}} {
		if _, err := send(bad[0], bad[1]); err == nil {
			t.Fatal("must be refused:", bad)
		}
	}
}

func TestJournalHasNoPasswords(t *testing.T) {
	cfg := config.Map{"sabnzbd": config.Map{"api_key": "abcd1234sab"}, "qbittorrent": config.Map{"password": "hunter22"}}
	out := scrub("key abcd1234sab pass hunter22 http://bob:s3cret@nas:8080/x?apikey=zzz999 github_pat_11AAAA_bbbb mine-token", cfg, "mine-token")
	for _, s := range []string{"abcd1234sab", "hunter22", "s3cret", "zzz999", "11AAAA", "mine-token"} {
		if strings.Contains(out, s) {
			t.Fatalf("%q must be blanked: %s", s, out)
		}
	}
}

func TestWatchRetriesSoonAfterAFailure(t *testing.T) {
	now := 100000.0
	if watchDue(watchStatus{Tried: now - 3*3600, OK: true}, 6, now) || !watchDue(watchStatus{Tried: now - 6*3600, OK: true}, 6, now) {
		t.Fatal("every 6 hours")
	}
	if !watchDue(watchStatus{Tried: now - 3601}, 6, now) || watchDue(watchStatus{Tried: now - 600}, 6, now) {
		t.Fatal("one hour after a failure")
	}
}

// "server: cpu ? · disks ? · gpu ?" in each of the six first journals: one look at the machine says nothing.
func TestTheJournalMeasuresTheServer(t *testing.T) {
	dir := t.TempDir()
	db, err := engine.OpenDB(filepath.Join(dir, "e.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cfg := config.Open(filepath.Join(dir, "s.json"))
	s := &Server{Cfg: cfg, Engine: engine.NewCtx(cfg, db, nil)}
	old := journalGap
	journalGap = 2100 * time.Millisecond
	defer func() { journalGap = old }()
	out := s.journal(0)
	if strings.Contains(out, "cpu ?") || strings.Contains(out, "disks ?") {
		t.Fatal(out[:300])
	}
	for _, part := range []string{"TIMES SINCE", "WHAT THE PROGRAMS SAY", "FILES THAT FAILED SEVERAL TIMES", "ALL THE WARNINGS", "LATEST LINES"} {
		if !strings.Contains(out, part) {
			t.Error("missing", part)
		}
	}
	if d := os.Getenv("JOURNAL_OUT"); d != "" {
		_ = os.WriteFile(d, []byte(out), 0o644)
	}
}
