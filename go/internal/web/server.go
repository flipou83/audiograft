// Package web is the HTTP server: the JSON API (same routes and shapes as the Python version where they exist) and
// the web page (embedded, built from web/ with Svelte).
package web

import (
	"embed"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/flipou83/audiograft/internal/arr"
	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/engine"
	"github.com/flipou83/audiograft/internal/jobs"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/planner"
	"github.com/flipou83/audiograft/internal/scoring"
	"github.com/flipou83/audiograft/internal/store"
)

//go:embed all:ui
var uiFS embed.FS

// Version is shown by /api/health; set at build time (-ldflags "-X .../web.Version=...").
var Version = "dev"

// Server holds what the routes need.
type Server struct {
	Cfg     *config.Settings
	Store   *store.Store
	Scoring *scoring.Store
	Jobs    *jobs.Runner
	// Engine is the search/assemble engine (nil = inventory only).
	Engine  *engine.Ctx
	headway headwayKept
	places  places // of the films in the list of the activity
	// NewArr builds a Radarr/Sonarr client; replaced in tests.
	NewArr func(kind, url, key string) *arr.Client

	door    door
	closing chan struct{} // closed when the program stops: the live connections end at once
	once    sync.Once
	// the totals read the whole history and the whole library: their answer is kept for a minute
	sumCache kept
	offMu    sync.Mutex // the list of the indexers that are off is changed by one request at a time
}

// New builds the server.
func New(cfg *config.Settings, st *store.Store, sc *scoring.Store, j *jobs.Runner) *Server {
	return &Server{Cfg: cfg, Store: st, Scoring: sc, Jobs: j, NewArr: arr.New, closing: make(chan struct{})}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// Handler returns the routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"ok": true, "version": Version, "release": Release, "engine": "go"})
	})
	mux.HandleFunc("GET /api/state", s.state)
	mux.HandleFunc("GET /api/settings", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, s.Cfg.Masked()) })
	mux.HandleFunc("POST /api/settings", s.saveSettings)
	mux.HandleFunc("POST /api/test/{svc}", s.test)
	mux.HandleFunc("POST /api/scan", func(w http.ResponseWriter, r *http.Request) {
		if s.Engine != nil && s.Engine.Worker != nil { // the worker scans, then registers the files for the searches
			writeJSON(w, 200, map[string]any{"started": s.Engine.Worker.Submit("scan", "")})
			return
		}
		writeJSON(w, 200, map[string]any{"started": s.Jobs.Scan()})
	})
	s.engineRoutes(mux)
	mux.HandleFunc("GET /api/items", s.items)
	mux.HandleFunc("GET /api/events", s.events)
	mux.HandleFunc("GET /api/stats", func(w http.ResponseWriter, r *http.Request) {
		st, err := s.Store.Stats(r.URL.Query().Get("app"))
		if err != nil {
			writeJSON(w, 500, map[string]any{"ok": false, "message": err.Error()})
			return
		}
		writeJSON(w, 200, st)
	})
	mux.HandleFunc("GET /api/logs", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, s.Jobs.Logs()) })
	mux.HandleFunc("GET /api/scoring", s.scoringStatus)
	mux.HandleFunc("POST /api/scoring/refresh", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"started": s.Jobs.RefreshScoring("")})
	})
	mux.HandleFunc("GET /api/penalties", s.penalties)
	s.loginRoutes(mux)
	s.extraRoutes(mux)
	s.moreRoutes(mux)
	s.setupRoutes(mux)
	s.programRoutes(mux)
	s.loaderRoutes(mux)
	s.farmRoutes(mux)
	mux.Handle("GET /", pageFiles())
	return limited(s.ownName(s.auth(sameSite(smaller(mux)))))
}

// EndStreams closes the live connections, so that stopping the program does not wait for the pages that are open.
func (s *Server) EndStreams() { s.once.Do(func() { close(s.closing) }) }

// limited refuses a request of more than 8 MB: nothing the page sends comes near it.
func limited(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != backupPath { // (the backup of another program is bigger, and has its own limit)
			r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
		}
		next.ServeHTTP(w, r)
	})
}

// ownName: without a password, a web site may give its own name the address of this server (DNS rebinding) and send
// commands from the browser of the person. A change is then only taken under a name of the home network, or through the
// person's own web address: the one of a proxy, which has a certificate (https) or the ordinary port of the web. The
// trick has neither: it can only reach the port of Audiograft itself, and the page of a browser cannot lie about it.
func (s *Server) ownName(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead && config.Str(s.Cfg.Get(), "auth.password") == "" && !homeName(r.Host) && !byProxy(r.Header.Get("Origin")) {
			writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "message": "Choose a password first (Settings, Folders and access): without one, changes are only taken from an address of your home network."})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func byProxy(origin string) bool {
	if origin == "" { // not a browser
		return true
	}
	u, err := url.Parse(origin) // ("null": a page that hides where it comes from)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http" && u.Port() == "")
}

func homeName(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(strings.Trim(host, "[]."))
	if net.ParseIP(host) != nil || !strings.Contains(host, ".") {
		return true
	}
	for _, x := range append([]string{"local", "lan", "home", "internal", "arpa", "localhost", "localdomain", "ts.net"}, strings.Fields(strings.ReplaceAll(os.Getenv("AUDIOGRAFT_HOSTS"), ",", " "))...) {
		if x = strings.ToLower(x); host == x || strings.HasSuffix(host, "."+x) {
			return true
		}
	}
	return false
}

// sameSite stops another web site, open in the same browser, from sending commands to Audiograft (cross-site request
// forgery). A change is accepted when it is JSON or a file (a browser only lets our own page send those: another site
// would need a permission this server never gives), or when it does not come from a browser page at all, or from this
// address (a proxy may lose its port, so that alone would refuse our own page).
func sameSite(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			origin := r.Header.Get("Origin")
			kind := r.Header.Get("Content-Type")
			if !strings.HasPrefix(kind, "application/json") && !strings.HasPrefix(kind, "application/octet-stream") && origin != "" {
				u, err := url.Parse(origin)
				if err != nil || u.Host == "" || (u.Host != r.Host && u.Host != r.Header.Get("X-Forwarded-Host")) {
					http.Error(w, "request from another site refused", http.StatusForbidden)
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) stateData() map[string]any {
	c := s.Cfg.Get()
	total, counts := s.Store.Counts()
	files := map[string]int{} // where the files stand, for the closed lines of the page
	if s.Engine != nil {
		for st, n := range s.Engine.DB.Counts() {
			switch st {
			case "done":
				files["improved"] += n
			case "up_to_date", "skipped":
				files["best"] += n
			case "failed", "no_source":
				files["failed"] += n
			default:
				files["todo"] += n
			}
		}
	}
	return map[string]any{"files": files, "engine": "go", "version": Version, "release": Release, "page": pageFile(), "mode": config.Str(c, "mode"),
		"scan": s.Jobs.ScanState(), "items": total, "by_status": counts,
		"radarr": config.Bool(c, "radarr.enabled"), "sonarr": config.Bool(c, "sonarr.enabled")}
}

func (s *Server) state(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, s.stateData()) }

// events pushes the state to the page as soon as it changes (Server-Sent Events), so the page does not have to ask
// again and again. One short check every 2 s while someone is watching, nothing when nobody is.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no") // a reverse proxy (nginx) must not hold the stream back
	last := ""
	send := func() bool {
		b, _ := json.Marshal(s.stateData())
		if string(b) == last {
			return true
		}
		last = string(b)
		_, err := fmt.Fprintf(w, "event: state\ndata: %s\n\n", b)
		fl.Flush()
		return err == nil
	}
	if !send() {
		return
	}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.closing:
			return
		case <-tick.C:
			if !send() {
				return
			}
		case <-ping.C: // keeps proxies from closing a quiet connection
			fmt.Fprint(w, ": ping\n\n")
			fl.Flush()
		}
	}
}

func (s *Server) saveSettings(w http.ResponseWriter, r *http.Request) {
	var body config.Map
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&body); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "message": "unreadable settings"})
		return
	}
	if a, ok := body["after"].(config.Map); ok {
		delete(a, "cleanup_dirs") // the folders the cleanup may empty are found by the program, never typed
	}
	if err := s.securePassword(body); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "message": err.Error()})
		return
	}
	if msg := s.categoryTaken(body); msg != "" {
		writeJSON(w, 400, map[string]any{"ok": false, "message": msg})
		return
	}
	if name := s.keyForAnother(body); name != "" {
		writeJSON(w, 400, map[string]any{"ok": false, "message": fmt.Sprintf("The address of %s changed: type its key or its password again", name)})
		return
	}
	old := s.Cfg.Get()
	if err := s.Cfg.Update(body); err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "message": err.Error()})
		return
	}
	if _, ok := body["clean"]; ok && s.Engine != nil {
		s.Engine.FlowFollows(old)
	}
	if _, ok := body["auth"]; ok {
		s.openSession(w, r) // whoever has just chosen the password does not have to type it again
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// keyForAnother names the program whose address moves to another machine without its key being typed again ("" = none):
// a saved key is never sent to an address it was not given for.
func (s *Server) keyForAnother(body config.Map) string {
	cfg := s.Cfg.Get()
	for _, sk := range config.Secrets {
		nw, _ := body[sk[0]].(config.Map)
		old, _ := cfg[sk[0]].(config.Map)
		to, moved := nw["url"].(string)
		v, typed := nw[sk[1]]
		if !moved || to == "" || str(old[sk[1]]) == "" || typed && v != nil && v != config.Mask || hostOf(to) == hostOf(str(old["url"])) {
			continue
		}
		return capital(sk[0])
	}
	nw, _ := body["clients"].(config.Map)
	old, _ := cfg["clients"].(config.Map)
	for id := range nw {
		if a, _ := nw[id].(config.Map); otherMachine(a, old[id]) {
			return str(a["name"])
		}
	}
	return ""
}

// otherMachine: the address of a download program moves to another machine, and its key or password was not typed again.
func otherMachine(nw config.Map, old any) bool {
	was, _ := old.(config.Map)
	to, moved := nw["url"].(string)
	if !moved || to == "" || hostOf(to) == hostOf(str(was["url"])) {
		return false
	}
	for _, k := range []string{"password", "api_key"} {
		if v, typed := nw[k]; str(was[k]) != "" && (!typed || v == nil || v == config.Mask) {
			return true
		}
	}
	return false
}

func hostOf(u string) string {
	if !strings.Contains(u, "://") {
		u = "http://" + u
	}
	p, err := url.Parse(strings.TrimSpace(u))
	if err != nil {
		return u
	}
	return strings.ToLower(p.Hostname())
}

func capital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// test checks a connection with the values typed in the form (merged over the saved ones). Radarr/Sonarr also start
// copying their scoring system as soon as they answer.
func (s *Server) test(w http.ResponseWriter, r *http.Request) {
	svc := r.PathValue("svc")
	var body config.Map
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body)
	saved, _ := s.Cfg.Get()[svc].(config.Map)
	sec := config.Map{}
	for k, v := range saved {
		sec[k] = v
	}
	for k, v := range body {
		if v != nil && v != config.Mask {
			sec[k] = v
		}
	}
	// the saved key is only ever sent to the saved address: typing another address asks for the key again
	if svc != "surveillance" && !sameURL(str(sec["url"]), str(saved["url"])) {
		for _, k := range []string{"api_key", "password"} {
			if v, typed := body[k]; str(saved[k]) != "" && (!typed || v == config.Mask || v == nil) {
				writeJSON(w, 200, map[string]any{"ok": false, "message": "The address changed: type the key or the password again to test it"})
				return
			}
		}
	}
	switch svc {
	case "radarr", "sonarr":
		c := s.NewArr(svc, str(sec["url"]), str(sec["api_key"]))
		msg, err := c.Status()
		if err != nil {
			writeJSON(w, 200, map[string]any{"ok": false, "message": friendly(err, str(sec["url"]))})
			return
		}
		s.Jobs.ImportFrom(svc, c)
		writeJSON(w, 200, map[string]any{"ok": true, "message": msg})
	case "surveillance": // "Send now": the journal leaves at once, with what is typed on the page
		if s.Engine == nil {
			writeJSON(w, 200, map[string]any{"ok": false, "message": "not available"})
			return
		}
		st := s.sendWatch(str(sec["repo"]), str(sec["token"]))
		writeJSON(w, 200, map[string]any{"ok": st.OK, "message": st.Message})
	case "prowlarr", "tdarr", "usenet", "bazarr", "jellyfin", "emby", "plex", "seerr":
		writeJSON(w, 200, s.testOther(svc, sec))
	default:
		writeJSON(w, 404, map[string]any{"ok": false, "message": "unknown service"})
	}
}

func str(v any) string { s, _ := v.(string); return s }

func sameURL(a, b string) bool {
	n := func(s string) string {
		s = strings.ToLower(strings.TrimRight(strings.TrimSpace(s), "/"))
		return strings.TrimPrefix(s, "http://")
	}
	return n(a) == n(b)
}

// friendly turns a network error into a sentence a person can act on.
func friendly(err error, url string) string {
	m := err.Error()
	switch {
	case strings.Contains(m, "401") || strings.Contains(m, "403") || strings.Contains(m, "API Key"):
		return "The address answers, but the API key is refused. Check the API key."
	case strings.Contains(m, "connection refused"):
		return "Nothing answers at " + url + ": wrong port, or the program is stopped."
	case strings.Contains(m, "no such host"):
		return "The address " + url + " cannot be found (check the name or IP address)."
	case strings.Contains(m, "deadline exceeded") || strings.Contains(m, "timeout"):
		return "No answer from " + url + " in time."
	case strings.Contains(m, "404") || strings.Contains(m, "answer unreadable") || strings.Contains(m, "is not JSON"):
		return "The address answers, but it is not this program (wrong port or URL base?)."
	}
	return m
}

func (s *Server) items(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	app := q.Get("app")
	if app != "radarr" && app != "sonarr" && app != "all" {
		writeJSON(w, 400, map[string]any{"ok": false, "message": "app must be radarr, sonarr or all"})
		return
	}
	off, _ := strconv.Atoi(q.Get("offset"))
	lim, _ := strconv.Atoi(q.Get("limit"))
	page, err := s.Store.Page(app, q.Get("filter"), q.Get("q"), off, lim)
	if err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "message": err.Error()})
		return
	}
	writeJSON(w, 200, s.withJobs(page))
}

// withJobs adds to every library line what Audiograft aims for ("Target"): the versions being downloaded for it, or what
// the last search found better, plus the state of the work and how many times it was tried.
func (s *Server) withJobs(page any) any {
	if s.Engine == nil {
		return page
	}
	raw, err := json.Marshal(page)
	if err != nil {
		return page
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return page
	}
	items, _ := m["items"].([]any)
	for _, x := range items {
		row, _ := x.(map[string]any)
		key, _ := row["key"].(string)
		it := s.Engine.DB.GetItem(key)
		if row == nil || it == nil {
			continue
		}
		job := map[string]any{"step": it.Step, "progress": it.Progress, "status": it.Status, "attempts": len(s.Engine.DB.Attempts(key))}
		var target []map[string]any
		active := it.Status == "queued" || it.Status == "running" || it.Status == "awaiting_approval"
		if dl := s.Engine.DlPlan(key); active && dl != nil {
			for _, d := range dl.Items {
				for _, g := range d.Gives {
					label := ""
					if v, ok := g["video"].(planner.Vid); ok {
						label = strings.ToUpper(strings.TrimSpace(v.Codec + " " + v.Res))
					} else if a, ok := g["audio"].(map[string]any); ok {
						cls, _ := a["cls"].(string)
						if p, ok := media.Pretty[cls]; ok {
							cls = p
						}
						lang, _ := a["lang"].(string)
						label = strings.TrimSpace(cls + " " + lang)
					}
					if label == "" {
						continue
					}
					st := map[string]string{"done": "ok", "run": "run", "wait": "wait"}[d.State]
					target = append(target, map[string]any{"label": label, "state": st, "progress": d.Pct / 100})
				}
			}
		}
		if len(target) == 0 && it.Available != "" {
			var av engine.Available
			if json.Unmarshal([]byte(it.Available), &av) == nil {
				for _, g := range av.Gains {
					target = append(target, map[string]any{"label": strings.TrimPrefix(g.T, "+ "), "state": "add"})
				}
			}
		}
		job["target"] = target
		row["job"], row["orig"] = job, it.OrigLang
		s.Engine.Look(it, row)
	}
	return m
}

func (s *Server) blockAt() int {
	n := config.Int(s.Cfg.Get(), "search.penalty_block_at")
	if n == 0 {
		n = -1000
	}
	return n
}

func (s *Server) scoringStatus(w http.ResponseWriter, r *http.Request) {
	st := s.Scoring.StatusOf(s.Store, s.blockAt())
	st.Busy = s.Jobs.ScoringBusy()
	writeJSON(w, 200, st)
}

// penalties: every quality profile with its scored custom formats, the most penalised first (read-only).
func (s *Server) penalties(w http.ResponseWriter, r *http.Request) {
	d := s.Scoring.Load()
	type prof struct {
		ID      int      `json:"id"`
		Name    string   `json:"name"`
		Min     int      `json:"min"`
		Cutoff  int      `json:"cutoff"`
		Formats [][2]any `json:"formats"`
		App     string   `json:"app"`
	}
	out := []prof{}
	for _, app := range []string{"radarr", "sonarr"} {
		sn := d.Snap(app)
		if sn == nil {
			continue
		}
		names := map[string]string{}
		for _, f := range sn.Formats {
			names[config.Itoa(f.ID)] = f.Name
		}
		for _, p := range sn.Profiles {
			rows := [][2]any{}
			for k, v := range p.Scores {
				if v != 0 {
					rows = append(rows, [2]any{names[k], v})
				}
			}
			sortRows(rows)
			out = append(out, prof{p.ID, p.Name, p.Min, p.Cutoff, rows, app})
		}
	}
	writeJSON(w, 200, map[string]any{"block_at": s.blockAt(), "profiles": out})
}

func sortRows(rows [][2]any) {
	for i := 1; i < len(rows); i++ {
		for j := i; j > 0 && less(rows[j], rows[j-1]); j-- {
			rows[j], rows[j-1] = rows[j-1], rows[j]
		}
	}
}

func less(a, b [2]any) bool {
	x, y := a[1].(int), b[1].(int)
	if x != y {
		return x < y
	}
	return str(a[0]) < str(b[0])
}
