package clients

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestNamesMatchPython(t *testing.T) {
	b, err := os.ReadFile("testdata/golden_ratio.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		A, B string
		Same bool
		Na   string
	}
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	same := 0
	for i, c := range cases {
		if got := Norm(c.A); got != c.Na {
			t.Fatalf("case %d: Norm(%q) = %q, python %q", i, c.A, got, c.Na)
		}
		if got := SameName(c.A, c.B); got != c.Same {
			t.Fatalf("case %d: SameName(%q,%q) = %v, python %v", i, c.A, c.B, got, c.Same)
		}
		if c.Same {
			same++
		}
	}
	if same < 800 || same > len(cases)-800 {
		t.Fatalf("golden data unbalanced: %d same of %d", same, len(cases))
	}
}

func jsonOut(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }

func TestProwlarr(t *testing.T) {
	var gotKey, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.Header.Get("X-Api-Key")
		switch {
		case r.URL.Path == "/api/v1/system/status":
			jsonOut(w, map[string]any{"appName": "Prowlarr", "version": "1.2.3"})
		case r.URL.Path == "/api/v1/search" && r.Method == "GET":
			gotQuery = r.URL.RawQuery
			jsonOut(w, []map[string]any{{"guid": "g1", "title": "Film", "size": 5, "indexerId": 7, "seeders": 3}})
		case r.URL.Path == "/api/v1/search" && r.Method == "POST":
			var b map[string]any
			_ = json.NewDecoder(r.Body).Decode(&b)
			if b["guid"] != "g1" || b["indexerId"].(float64) != 7 {
				http.Error(w, "bad", 400)
			}
		case r.URL.Path == "/api/v1/indexer":
			jsonOut(w, []map[string]any{{"id": 1, "name": "A"}, {"id": 2, "name": "B", "enable": false}, {"id": 3}})
		case r.URL.Path == "/api/v1/downloadclient":
			jsonOut(w, []map[string]any{{"name": "q", "implementation": "QBittorrent", "fields": []map[string]any{
				{"name": "host", "value": "10.0.0.2"}, {"name": "port", "value": 8080}, {"name": "useSsl", "value": true}, {"name": "urlBase", "value": "/qb/"},
				{"name": "password", "value": "********"}, {"name": "username", "value": "me"}, {"name": "movieCategory", "value": "radarr"}}}})
		case r.URL.Path == "/api/v1/boom":
			http.Error(w, "x", 500)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	p := NewProwlarr(srv.URL+"/", "KEY")
	if s, err := p.Status(); err != nil || s != "Prowlarr 1.2.3" || gotKey != "KEY" {
		t.Fatalf("status %q %v key %q", s, err, gotKey)
	}
	rs, err := p.Search("film 2013", false, 50)
	if err != nil || len(rs) != 1 || rs[0].GUID != "g1" || !strings.Contains(gotQuery, "categories=2000") || !strings.Contains(gotQuery, "indexerIds=-1") || !strings.Contains(gotQuery, "query=film+2013") {
		t.Fatalf("search %+v %v %q", rs, err, gotQuery)
	}
	if _, err := p.SearchOne(5, "x", true, 10, time.Second); err != nil || !strings.Contains(gotQuery, "categories=5000") || !strings.Contains(gotQuery, "indexerIds=5") {
		t.Fatalf("tv search: %v %q", err, gotQuery)
	}
	if _, err := p.SearchOne(5, "{TmdbId:603}", false, 10, time.Second); err != nil || !strings.Contains(gotQuery, "type=movie") {
		t.Fatalf("search by identifier: %v %q", err, gotQuery)
	}
	if _, err := p.SearchOne(5, "{TvdbId:71663} {Season:2}", true, 10, time.Second); err != nil || !strings.Contains(gotQuery, "type=tvsearch") {
		t.Fatalf("tv search by identifier: %v %q", err, gotQuery)
	}
	if err := p.Grab(rs[0]); err != nil {
		t.Fatal(err)
	}
	if err := p.Grab(Release{GUID: "x"}); err == nil {
		t.Fatal("a release without indexer id must be refused")
	}
	ix, _ := p.Indexers()
	if len(ix) != 2 || ix[0].Name != "A" || ix[1].Name != "3" {
		t.Fatalf("indexers %+v", ix)
	}
	dc, err := p.DownloadClients()
	if err != nil || len(dc) != 1 || dc[0].Kind != "qbittorrent" || dc[0].Password != "" || dc[0].Username != "me" || dc[0].Category != "radarr" {
		t.Fatalf("clients %+v %v", dc, err)
	}
	if u := ClientURL(dc[0]); u != "https://10.0.0.2:8080/qb" {
		t.Fatalf("client url %q", u)
	}
	if _, err := p.req("GET", "boom", nil, nil, 0); err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("500 must be an error: %v", err)
	}
	dead := NewProwlarr("http://127.0.0.1:1", "k")
	if _, err := dead.Status(); err == nil {
		t.Fatal("unreachable must be an error")
	}
}

func fakeSab(t *testing.T) (*SAB, *[]string) {
	var mu sync.Mutex
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		mu.Lock()
		calls = append(calls, q.Get("mode")+":"+q.Get("name"))
		mu.Unlock()
		if q.Get("apikey") != "K" {
			jsonOut(w, map[string]any{"error": "API Key Incorrect"})
			return
		}
		switch q.Get("mode") {
		case "version":
			jsonOut(w, map[string]any{"version": "4.2"})
		case "addurl":
			if q.Get("nzbname") == "refuse" {
				jsonOut(w, map[string]any{"status": false})
				return
			}
			jsonOut(w, map[string]any{"status": true, "nzo_ids": []string{"nzo1"}})
		case "queue":
			if q.Get("name") == "delete" {
				jsonOut(w, map[string]any{"status": true})
				return
			}
			jsonOut(w, map[string]any{"queue": map[string]any{"diskspace1": "120.5", "diskspace2": 80, "slots": []map[string]any{
				{"nzo_id": "nzo1", "status": "Downloading", "percentage": "42", "filename": "Some.Film.2013.1080p", "cat": "audiograft"},
				{"nzo_id": "nzo2", "status": "Paused", "percentage": "0", "filename": "other", "cat": "tv"}}}})
		case "history":
			if q.Get("name") == "delete" {
				jsonOut(w, map[string]any{"status": true})
				return
			}
			jsonOut(w, map[string]any{"history": map[string]any{"slots": []map[string]any{
				{"nzo_id": "h1", "status": "Completed", "storage": "/dl/h1", "name": "Done.Film", "completed": 1000, "category": "audiograft"},
				{"nzo_id": "h2", "status": "Failed", "fail_message": "", "name": "Bad", "completed": 5, "category": "audiograft"},
				{"nzo_id": "h3", "status": "Extracting", "name": "Busy", "category": "x"}}}})
		case "pause", "resume":
			jsonOut(w, map[string]any{"status": true})
		case "get_config":
			jsonOut(w, map[string]any{"config": map[string]any{"misc": map[string]any{"download_dir": "/inc", "complete_dir": "/done"}}})
		}
	}))
	t.Cleanup(srv.Close)
	s := NewSAB(srv.URL+"/", "K")
	s.Every = 10 * time.Millisecond
	return s, &calls
}

func TestSAB(t *testing.T) {
	s, calls := fakeSab(t)
	if v, err := s.Version(); err != nil || v != "4.2" {
		t.Fatalf("%q %v", v, err)
	}
	if id, err := s.AddURL("http://nzb", "audiograft", "name"); err != nil || id != "nzo1" {
		t.Fatalf("%q %v", id, err)
	}
	if _, err := s.AddURL("http://nzb", "audiograft", "refuse"); err == nil {
		t.Fatal("a refused NZB must be an error")
	}
	if st, _ := s.Status("nzo1"); st.State != "downloading" || st.Progress != 0.42 || st.Path != nil {
		t.Fatalf("%+v", st)
	}
	if st, _ := s.Status("nzo2"); st.State != "queued" {
		t.Fatalf("%+v", st)
	}
	if st, _ := s.Status("h1"); st.State != "completed" || st.Path == nil || *st.Path != "/dl/h1" || st.Progress != 1 {
		t.Fatalf("%+v", st)
	}
	if st, _ := s.Status("h2"); st.State != "failed" || st.Msg != "failed" {
		t.Fatalf("%+v", st)
	}
	if st, _ := s.Status("h3"); st.State != "post" || st.Msg != "extracting" {
		t.Fatalf("%+v", st)
	}
	if st, _ := s.Status("nope"); st.State != "gone" {
		t.Fatalf("%+v", st)
	}
	jobs, _ := s.Jobs("audiograft")
	if len(jobs) != 3 || jobs[0].Where != "queue" || jobs[1].Done == nil || jobs[2].Done == nil || jobs[2].Path != nil {
		t.Fatalf("%+v", jobs)
	}
	if a, b, _ := s.Folders(); a != "/inc" || b != "/done" {
		t.Fatalf("%q %q", a, b)
	}
	if f, _ := s.FreeGB(); f == nil || *f != 80 {
		t.Fatalf("free %v", f)
	}
	if err := s.Delete("nzo1"); err != nil {
		t.Fatal(err)
	}
	if id, err := s.FindByName(func(n string) bool { return SameName(n, "Some Film 2013 1080p") }, 0, time.Second); err != nil || id != "nzo1" {
		t.Fatalf("find %q %v", id, err)
	}
	if id, err := s.FindByName(func(n string) bool { return n == "Done.Film" }, 990, time.Second); err != nil || id != "h1" {
		t.Fatalf("find in history %q %v", id, err)
	}
	if _, err := s.FindByName(func(n string) bool { return n == "Done.Film" }, 5000, 60*time.Millisecond); err == nil {
		t.Fatal("an old history entry must not match")
	}
	bad := NewSAB(strings.TrimSuffix(s.Base, "/"), "WRONG")
	if _, err := bad.Version(); err == nil || !strings.Contains(err.Error(), "API Key Incorrect") {
		t.Fatalf("wrong key: %v", err)
	}
	if err := bad.Delete("x"); err == nil {
		t.Fatal("delete must raise when SABnzbd answers an error for both calls")
	}
	if len(*calls) == 0 {
		t.Fatal("no call made")
	}
}

type qbState struct {
	mu        sync.Mutex
	user, pw  string
	loggedSID string
	logins    int
	expire    bool
	added     url_form
	banned    bool
	fail      bool
}
type url_form map[string]string

func fakeQbit(t *testing.T, st *qbState) *QBit {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		st.mu.Lock()
		defer st.mu.Unlock()
		if r.URL.Path == "/api/v2/auth/login" {
			st.logins++
			_ = r.ParseForm()
			switch {
			case st.banned:
				w.WriteHeader(403)
				fmt.Fprint(w, "Your IP address has been banned after too many failed authentication attempts.")
			case r.PostForm.Get("username") == st.user && r.PostForm.Get("password") == st.pw:
				http.SetCookie(w, &http.Cookie{Name: "SID", Value: "abc", Path: "/"})
				fmt.Fprint(w, "Ok.")
			default:
				fmt.Fprint(w, "Fails.")
			}
			return
		}
		if c, err := r.Cookie("SID"); (err != nil || c.Value != "abc" || st.expire) && st.user != "" {
			st.expire = false
			w.WriteHeader(403)
			return
		}
		switch r.URL.Path {
		case "/api/v2/app/version":
			fmt.Fprint(w, "v4.6.0")
		case "/api/v2/torrents/add":
			if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
				_ = r.ParseMultipartForm(1 << 20)
				f, _, err := r.FormFile("torrents")
				st.added = url_form{"file": fmt.Sprint(err == nil && f != nil), "category": r.FormValue("category"), "tags": r.FormValue("tags")}
			} else {
				_ = r.ParseForm()
				st.added = url_form{"urls": r.PostForm.Get("urls"), "category": r.PostForm.Get("category"), "savepath": r.PostForm.Get("savepath"), "autoTMM": r.PostForm.Get("autoTMM")}
			}
			if st.fail {
				fmt.Fprint(w, "Fails.")
			} else {
				fmt.Fprint(w, "Ok.")
			}
		case "/api/v2/torrents/info":
			jsonOut(w, []map[string]any{{"hash": "H1", "name": "Some.Film.2013", "added_on": 2000, "progress": 0.5, "category": "audiograft"}})
		case "/api/v2/torrents/files":
			jsonOut(w, []map[string]any{{"index": 0, "name": "a.mkv"}, {"index": 1, "name": "b.nfo"}, {"index": 2, "name": "c.srt"}})
		case "/api/v2/torrents/filePrio":
			_ = r.ParseForm()
			st.added = url_form{"id": r.PostForm.Get("id"), "priority": r.PostForm.Get("priority")}
		case "/api/v2/torrents/pause":
			w.WriteHeader(404)
		case "/api/v2/torrents/stop":
			fmt.Fprint(w, "")
		case "/api/v2/sync/maindata":
			jsonOut(w, map[string]any{"server_state": map[string]any{"free_space_on_disk": 2147483648}})
		case "/api/v2/torrents/delete":
			_ = r.ParseForm()
			st.added = url_form{"hashes": r.PostForm.Get("hashes"), "deleteFiles": r.PostForm.Get("deleteFiles")}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	q := NewQBit(strings.TrimPrefix(srv.URL, "http://")+"/api/v2/", st.user, st.pw)
	q.Every = 10 * time.Millisecond
	return q
}

func TestQBitLoginAndCalls(t *testing.T) {
	st := &qbState{user: "me", pw: "secret"}
	q := fakeQbit(t, st)
	if q.Base != strings.TrimSuffix(q.Base, "/") || strings.Contains(q.Base, "/api") || !strings.HasPrefix(q.Base, "http://") {
		t.Fatalf("address not normalised: %q", q.Base)
	}
	if v, err := q.Version(); err != nil || v != "v4.6.0" || st.logins != 1 {
		t.Fatalf("%q %v logins %d", v, err, st.logins)
	}
	st.expire = true // the session expires: one automatic new login
	if _, err := q.Version(); err != nil || st.logins != 2 {
		t.Fatalf("expired session: %v logins %d", err, st.logins)
	}
	if err := q.Add("magnet:?xt=urn:btih:abc", "audiograft", "tag1", "/dl"); err != nil || st.added["urls"] != "magnet:?xt=urn:btih:abc" || st.added["autoTMM"] != "false" || st.added["savepath"] != "/dl" {
		t.Fatalf("%v %v", err, st.added)
	}
	st.fail = true
	if err := q.Add("magnet:?x", "c", "t", ""); err == nil {
		t.Fatal("'Fails.' must be an error")
	}
	st.fail = false
	if h, err := q.WaitHash("tag1", time.Second); err != nil || h != "H1" {
		t.Fatalf("%q %v", h, err)
	}
	if h, err := q.FindByName(func(n string) bool { return SameName(n, "some film 2013") }, 1990, time.Second); err != nil || h != "H1" {
		t.Fatalf("%q %v", h, err)
	}
	if _, err := q.FindByName(func(n string) bool { return true }, 99999, 50*time.Millisecond); err == nil {
		t.Fatal("a torrent added before the call must not match")
	}
	files, _ := q.WaitFiles("H1", time.Second)
	if err := q.OnlyFile("H1", files, 0); err != nil || st.added["id"] != "0" || st.added["priority"] != "7" {
		t.Fatalf("%v %v", err, st.added)
	}
	if f := q.FreeGB(); f == nil || *f != 2 {
		t.Fatalf("free %v", f)
	}
	if one, err := q.One("H1"); err != nil || one == nil || one.Hash != "H1" {
		t.Fatalf("%v %v", one, err)
	}
	if err := q.Pause("H1"); err != nil { // "pause" gives 404 on newer versions: falls back to "stop"
		t.Fatal(err)
	}
	if err := q.Delete("H1", false); err != nil || st.added["deleteFiles"] != "false" {
		t.Fatalf("%v %v", err, st.added)
	}
}

func TestQBitLoginErrorsAreExplained(t *testing.T) {
	st := &qbState{user: "me", pw: "secret"}
	q := fakeQbit(t, st)
	q.PW = "wrong"
	if _, err := q.Version(); err == nil || !strings.Contains(err.Error(), "refused the user name or password") || !strings.Contains(err.Error(), "5 characters") {
		t.Fatalf("wrong password: %v", err)
	}
	st.banned = true
	q2 := fakeQbit(t, st)
	if _, err := q2.Version(); err == nil || !strings.Contains(err.Error(), "BANNED") {
		t.Fatalf("banned: %v", err)
	}
	none := fakeQbit(t, &qbState{user: "me", pw: "secret"})
	none.User, none.PW = "", ""
	if _, err := none.Version(); err == nil || !strings.Contains(err.Error(), "no user name") {
		t.Fatalf("no credentials: %v", err)
	}
}

func TestFetchTorrent(t *testing.T) {
	torrent := "d8:announce20:http://tracker/ann4:infod4:name1:aee"
	mux := http.NewServeMux()
	mux.HandleFunc("/file", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, torrent) })
	mux.HandleFunc("/mag", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "magnet:?xt=urn:btih:zzz", 302) })
	mux.HandleFunc("/hop", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/file", 302) })
	mux.HandleFunc("/page", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "<html>please log in</html>") })
	mux.HandleFunc("/gone", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", 404) })
	mux.HandleFunc("/loop", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/loop", 302) })
	mux.HandleFunc("/text", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "  magnet:?xt=1") })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	if k, b, err := FetchTorrent(srv.URL + "/hop"); err != nil || k != "file" || string(b) != torrent {
		t.Fatalf("hop: %s %v", k, err)
	}
	if k, b, _ := FetchTorrent(srv.URL + "/mag"); k != "magnet" || !strings.HasPrefix(string(b), "magnet:") {
		t.Fatalf("magnet %s %s", k, b)
	}
	for _, p := range []string{"/page", "/gone", "/loop", "/text"} {
		k, _, err := FetchTorrent(srv.URL + p)
		if p == "/text" {
			if k == "magnet" || err == nil {
				t.Fatalf("%s: text starting with spaces is not a magnet (as in Python): %s %v", p, k, err)
			}
			continue
		}
		if err == nil {
			t.Fatalf("%s must be an error", p)
		}
	}
	if k, b, _ := FetchTorrent("http://127.0.0.1:1/x"); k != "url" || string(b) != "http://127.0.0.1:1/x" {
		t.Fatalf("unreachable link must be handed to qBittorrent: %s %s", k, b)
	}
}

func TestProwlarrDisabledIndexers(t *testing.T) {
	later := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"indexerId":3,"disabledTill":"` + later + `"},{"indexerId":4,"disabledTill":"2001-01-01T00:00:00Z"},{"indexerId":5}]`))
	}))
	defer srv.Close()
	got, err := NewProwlarr(srv.URL, "k").DisabledTill()
	if err != nil || len(got) != 1 || got[3].IsZero() {
		t.Fatalf("%v %v", got, err)
	}
}

func TestSabPauseAndResume(t *testing.T) {
	s, calls := fakeSab(t)
	if err := s.Pause(); err != nil {
		t.Fatal(err)
	}
	if err := s.Resume(); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(*calls, ","); got != "pause:,resume:" {
		t.Fatalf("calls: %s", got)
	}
}
