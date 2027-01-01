package clients

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestRealNzbget drives a real NZBGet when AG_REAL is the folder where it runs, with a small news server beside it.
func TestRealNzbget(t *testing.T) {
	root := os.Getenv("AG_REAL")
	if root == "" {
		t.Skip("no real program here")
	}
	good, _ := os.ReadFile(filepath.Join(root, "good.nzb"))
	bad, _ := os.ReadFile(filepath.Join(root, "bad.nzb"))
	want, _ := os.ReadFile(filepath.Join(root, "src", "Film One (2020) 1080p", "Film One.mkv"))
	n := NewUsenet("nzbget", "127.0.0.1:16789/jsonrpc", "", "nz", "p w").(*NZBGet)
	n.Erase = os.RemoveAll
	n.every = 100 * time.Millisecond
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := NewNZBGet("127.0.0.1:16789", "nz", "wrong").Version(); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Error("wrong password:", err)
	}
	v, err := n.Version()
	must(err)
	a, b, err := n.Folders()
	must(err)
	free, err := n.FreeGB()
	must(err)
	cats, err := n.Categories()
	must(err)
	srv, err := n.NewsServers()
	must(err)
	t.Log(v, a, b, *free, cats, srv)
	if a == "" || strings.Contains(a+b, "$") || *free <= 0 || len(cats) == 0 || cats[0] != "audiograft" || len(srv) != 1 || srv[0].Port != 11900 {
		t.Fatal("settings")
	}
	wait := func(id string) JobStatus {
		t.Helper()
		seen := map[string]bool{}
		for end := time.Now().Add(90 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			s, err := n.Status(id)
			must(err)
			seen[s.State+" "+s.Msg] = true
			if s.State == "completed" || s.State == "failed" || s.State == "gone" {
				t.Log(seen)
				return s
			}
		}
		t.Fatal("never finished", seen)
		return JobStatus{}
	}
	id, err := n.AddNZB(good, "audiograft", "Good.Film.2020.1080p")
	must(err)
	s := wait(id)
	if s.State != "completed" || s.Path == nil {
		t.Fatalf("%+v", s)
	}
	got, _ := os.ReadFile(filepath.Join(*s.Path, "Film One.mkv"))
	if string(got) != string(want) {
		l, _ := os.ReadDir(*s.Path)
		t.Fatal("the film is not the one sent", *s.Path, l)
	}
	jobs, err := n.Jobs("audiograft")
	must(err)
	if len(jobs) != 1 || jobs[0].Where != "history" || jobs[0].Done == nil || jobs[0].Path == nil {
		t.Fatalf("%+v", jobs)
	}
	if f, err := n.FindByName(func(x string) bool { return x == "Good.Film.2020.1080p" }, 0, time.Second); err != nil || f != id {
		t.Error(f, err)
	}
	// a link: the number must stay the same once the NZB is there
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/no" {
			w.WriteHeader(404)
			return
		}
		time.Sleep(300 * time.Millisecond)
		w.Header().Set("Content-Type", "application/x-nzb")
		_, _ = w.Write(good)
	}))
	defer web.Close()
	u, err := n.AddURL(web.URL+"/x.nzb", "audiograft", "Good.Film.2020.1080p")
	must(err)
	if s := wait(u); s.State != "completed" {
		t.Errorf("by its link: %+v", s)
	}
	no, err := n.AddURL(web.URL+"/no", "audiograft", "Missing.Film")
	must(err)
	t.Logf("a dead link: %+v", wait(no))
	lost, err := n.AddNZB(bad, "audiograft", "Bad.Film.2020.1080p")
	must(err)
	if s := wait(lost); s.State != "failed" {
		t.Errorf("incomplete: %+v", s)
	} else {
		t.Logf("%+v", s)
	}
	must(n.Pause())
	p, err := n.AddNZB(good, "audiograft", "Third")
	must(err)
	time.Sleep(time.Second)
	if s, _ := n.Status(p); s.State != "queued" || s.Progress != 0 {
		t.Errorf("paused: %+v", s)
	}
	must(n.SetPriority(p, 1))
	must(n.Delete(p))
	must(n.Resume())
	for _, x := range []string{id, u, no, lost} {
		must(n.Delete(x))
	}
	for range 50 {
		if jobs, _ = n.AllJobs(""); len(jobs) == 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	left, _ := filepath.Glob(filepath.Join(root, "ng", "completed", "*", "*"))
	inter, _ := filepath.Glob(filepath.Join(root, "ng", "intermediate", "*"))
	if len(jobs) != 0 || len(left)+len(inter) != 0 {
		t.Errorf("left: %+v %v %v", jobs, left, inter)
	}
	if _, err := os.Stat(filepath.Join(root, "ng", "completed")); err != nil {
		t.Error("the folder of the downloads is gone")
	}
	must(n.Delete(id))
	_, err = n.Troubles()
	must(err)
}
