package web

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/engine"
	"github.com/flipou83/audiograft/internal/tools"
)

var orders = map[string]bool{"worth": true, "worst_video": true, "lowest_score": true, "oldest": true, "lossy_only": true, "one_language": true, "biggest": true, "alphabetical": true, "smallest": true, "bitrate_high": true, "bitrate_low": true}

func body(r *http.Request) config.Map {
	var b config.Map
	_ = json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20)).Decode(&b)
	if b == nil {
		b = config.Map{}
	}
	return b
}

func toInt(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case string:
		n, _ := strconv.Atoi(x)
		return n
	}
	return 0
}

// pathsReport checks that Audiograft can see the folders of Radarr/Sonarr and of the download clients.
func (s *Server) pathsReport() []map[string]any {
	cfg := s.Cfg.Get()
	var out []map[string]any
	seen := func(kind, label, p string) {
		maps, _ := config.At(cfg, "path_maps."+kind).([]any)
		q := config.MapPath(p, maps)
		st, err := os.Stat(q)
		out = append(out, map[string]any{"what": label, "path": p, "seen_as": q, "ok": err == nil && st.IsDir()})
	}
	fail := func(label, url string, err error) {
		out = append(out, map[string]any{"what": label, "path": "", "ok": false, "error": friendly(err, url)})
	}
	for _, app := range []string{"radarr", "sonarr"} {
		if !config.Bool(cfg, app+".enabled") {
			continue
		}
		u := config.Str(cfg, app+".url")
		var rf []struct {
			Path string `json:"path"`
		}
		if err := s.NewArr(app, u, config.Str(cfg, app+".api_key")).Req("GET", "rootfolder", nil, nil, 0, &rf); err != nil {
			fail(strings.Title(app)+" folders", u, err)
			continue
		}
		for _, f := range rf {
			seen("arr", strings.Title(app)+" root folder", f.Path)
		}
	}
	if config.Str(cfg, "qbittorrent.url") != "" {
		q := clients.NewQBit(config.Str(cfg, "qbittorrent.url"), config.Str(cfg, "qbittorrent.username"), config.Str(cfg, "qbittorrent.password"))
		if p, err := q.DefaultSavePath(); err != nil {
			fail("qBittorrent folders", config.Str(cfg, "qbittorrent.url"), err)
		} else {
			seen("download", "qBittorrent save folder", p)
		}
	}
	if config.Bool(cfg, "sabnzbd.enabled") {
		if _, comp, err := clients.NewSAB(config.Str(cfg, "sabnzbd.url"), config.Str(cfg, "sabnzbd.api_key")).Folders(); err != nil {
			fail("SABnzbd folders", config.Str(cfg, "sabnzbd.url"), err)
		} else {
			seen("download", "SABnzbd completed folder", comp)
		}
	}
	return out
}

// goFirst puts a file at the head of the line. One that was finished, or that failed, is put back in line first:
// otherwise the button would answer "done" and nothing would happen.
func goFirst(e *engine.Ctx, key string) {
	if it := e.DB.GetItem(key); it != nil {
		switch it.Status {
		case "queued", "running", "ready", "awaiting_approval":
		case "wanted", "new", "satisfied":
			e.DB.UpdateItem(key, engine.F{"checked": 0})
		default:
			e.DB.UpdateItem(key, engine.F{"status": "wanted", "checked": 0, "fail_count": 0, "step": "", "progress": 0, "note": "searched again because you asked"})
		}
	}
	pin := []string{key}
	for _, x := range e.Worker.Pinned() {
		if x != key {
			pin = append(pin, x)
		}
	}
	e.Worker.SetPinned(pin)
}

func (s *Server) moreRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/browse", func(w http.ResponseWriter, r *http.Request) {
		path := filepath.Clean(r.URL.Query().Get("path"))
		if path == "." || path == "" {
			path = "/"
		}
		ents, err := os.ReadDir(path)
		parent := filepath.Dir(strings.TrimRight(path, "/"))
		if err != nil {
			writeJSON(w, 200, map[string]any{"path": path, "error": err.Error(), "dirs": []string{}, "parent": parent})
			return
		}
		dirs := []string{}
		for _, e := range ents {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
				dirs = append(dirs, e.Name())
			}
		}
		sort.Strings(dirs)
		out := map[string]any{"path": path, "parent": parent, "dirs": dirs, "writable": syscall.Access(path, 2) == nil}
		var sf syscall.Statfs_t
		if syscall.Statfs(path, &sf) == nil {
			out["free_gb"] = float64(int(float64(sf.Bavail)*float64(sf.Bsize)/(1<<30)*10)) / 10
		}
		writeJSON(w, 200, out)
	})
	mux.HandleFunc("GET /api/indexers", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, s.Engine.Indexers()) })
	mux.HandleFunc("GET /api/server", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, s.Engine.Server()) })
	mux.HandleFunc("POST /api/check-paths", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, s.pathsReport()) })
	mux.HandleFunc("POST /api/tdarr/libraries", func(w http.ResponseWriter, r *http.Request) {
		b := body(r)
		u := strings.TrimRight(str(b["url"]), "/")
		if u == "" {
			u = strings.TrimRight(config.Str(s.Cfg.Get(), "tdarr.url"), "/")
		}
		if u == "" {
			writeJSON(w, 200, map[string]any{"ok": false, "message": "Fill in the Tdarr address first"})
			return
		}
		req, _ := http.NewRequest("POST", u+"/api/v2/cruddb", strings.NewReader(`{"data":{"collection":"LibrarySettingsJSONDB","mode":"getAll","docID":""}}`))
		req.Header.Set("Content-Type", "application/json")
		resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
		if err != nil {
			writeJSON(w, 200, map[string]any{"ok": false, "message": friendly(err, u)})
			return
		}
		defer resp.Body.Close()
		var l []map[string]any
		if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&l) != nil {
			writeJSON(w, 200, map[string]any{"ok": false, "message": fmt.Sprintf("Tdarr answered %d", resp.StatusCode)})
			return
		}
		libs := []map[string]any{}
		for _, x := range l {
			if id := str(x["_id"]); id != "" {
				n := str(x["name"])
				if n == "" {
					n = id
				}
				libs = append(libs, map[string]any{"id": id, "name": n})
			}
		}
		writeJSON(w, 200, map[string]any{"ok": true, "libraries": libs})
	})
	mux.HandleFunc("POST /api/test-search", func(w http.ResponseWriter, r *http.Request) {
		cfg := s.Cfg.Get()
		var steps []map[string]any
		stage := func(name string, fn func() (string, error)) bool {
			t := time.Now()
			m, err := fn()
			ok := err == nil
			if err != nil {
				m = friendly(err, "")
			}
			steps = append(steps, map[string]any{"ok": ok, "what": name, "seconds": float64(int(time.Since(t).Seconds()*10)) / 10, "message": m})
			return ok
		}
		pr := clients.NewProwlarr(config.Str(cfg, "prowlarr.url"), config.Str(cfg, "prowlarr.api_key"))
		var res []clients.Release
		if stage("Prowlarr searches all indexers (limit 45 s)", func() (string, error) {
			var err error
			res, err = pr.Search("The Matrix 1999", false, 50)
			if err != nil {
				return "", err
			}
			by := map[string]int{}
			for _, x := range res {
				by[x.Indexer]++
			}
			var p []string
			for k, v := range by {
				p = append(p, fmt.Sprintf("%s (%d)", k, v))
			}
			sort.Strings(p)
			return fmt.Sprintf("%d results from %s", len(res), strings.Join(p, ", ")), nil
		}) && len(res) > 0 {
			stage("Radarr reads one result name", func() (string, error) {
				p, err := s.NewArr("radarr", config.Str(cfg, "radarr.url"), config.Str(cfg, "radarr.api_key")).Parse(res[0].Title)
				if err != nil || p == nil || p.Score == nil {
					return "", fmt.Errorf("Radarr could not read it")
				}
				return fmt.Sprintf("score %d", *p.Score), nil
			})
		}
		all := true
		for _, x := range steps {
			all = all && x["ok"] == true
		}
		writeJSON(w, 200, map[string]any{"ok": all, "steps": steps})
	})
	mux.HandleFunc("POST /api/selfcheck", func(w http.ResponseWriter, r *http.Request) {
		cfg := s.Cfg.Get()
		out := []engine.Row{}
		for _, sv := range [][2]string{{"radarr", "Radarr"}, {"sonarr", "Sonarr"}, {"prowlarr", "Prowlarr"}, {"qbittorrent", "qBittorrent"}, {"qbittorrent2", "qBittorrent (backup)"}, {"sabnzbd", "SABnzbd"}, {"tdarr", "Tdarr"}} {
			if !config.Bool(cfg, sv[0]+".enabled") && !(strings.HasPrefix(sv[0], "qbittorrent") && config.Str(cfg, sv[0]+".url") != "") {
				continue
			}
			sec, _ := cfg[sv[0]].(config.Map)
			var res map[string]any
			if sv[0] == "radarr" || sv[0] == "sonarr" {
				m, err := s.NewArr(sv[0], str(sec["url"]), str(sec["api_key"])).Status()
				res = map[string]any{"ok": err == nil, "message": m}
				if err != nil {
					res["message"] = friendly(err, str(sec["url"]))
				}
			} else {
				res = s.testOther(sv[0], sec)
			}
			out = append(out, engine.Row{What: sv[1], OK: res["ok"] == true, Message: str(res["message"])})
		}
		for _, p := range s.pathsReport() {
			parts := []string{str(p["path"]), str(p["error"])}
			if p["ok"] != true && p["error"] == nil {
				parts = append(parts, "not visible from Audiograft: mount this folder in the container (same path)")
			}
			var kept []string
			for _, x := range parts {
				if x != "" {
					kept = append(kept, x)
				}
			}
			m := strings.Join(kept, " - ")
			if m == "" {
				m = "ok"
			}
			out = append(out, engine.Row{What: str(p["what"]), OK: p["ok"] == true, Message: m})
		}
		versions := tools.Versions()
		for _, n := range []string{"ffmpeg", "ffprobe", "mkvmerge", "mediainfo"} {
			v := versions[n]
			out = append(out, engine.Row{What: n, OK: !strings.HasPrefix(v, "missing") && !strings.HasPrefix(v, "error"), Message: v})
		}
		if s.Engine != nil {
			out = append(out, s.Engine.Audit()...)
		}
		writeJSON(w, 200, out)
	})
	mux.HandleFunc("GET /api/poster/{key}", func(w http.ResponseWriter, r *http.Request) {
		key := r.PathValue("key")
		var app string
		var id int
		if s.Engine == nil {
			http.NotFound(w, r)
			return
		}
		it := s.Engine.DB.GetItem(key)
		if it == nil {
			http.NotFound(w, r)
			return
		}
		app, id = it.App, it.ArrID
		if app == "sonarr" {
			id = it.SeriesID
		}
		clean := strings.Map(func(r rune) rune {
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
				return r
			}
			return -1
		}, key)
		dir := filepath.Join(ConfigDir, "posters")
		_ = os.MkdirAll(dir, 0o755)
		fn := filepath.Join(dir, clean+".jpg")
		if st, err := os.Stat(fn); err != nil || st.Size() < 500 {
			cfg := s.Cfg.Get()
			base, k := strings.TrimRight(config.Str(cfg, app+".url"), "/"), config.Str(cfg, app+".api_key")
			var got []byte
			for _, suf := range []string{"poster-250.jpg", "poster-500.jpg", "poster.jpg"} {
				req, _ := http.NewRequest("GET", fmt.Sprintf("%s/MediaCover/%d/%s", base, id, suf), nil)
				req.Header.Set("X-Api-Key", k)
				resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
				if err != nil {
					continue
				}
				b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
				resp.Body.Close()
				if resp.StatusCode == 200 && len(b) > 0 && strings.HasPrefix(resp.Header.Get("Content-Type"), "image") {
					got = b
					break
				}
			}
			if got == nil {
				http.NotFound(w, r)
				return
			}
			_ = os.WriteFile(fn, got, 0o644)
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "max-age=604800")
		http.ServeFile(w, r, fn)
	})
	if s.Engine == nil {
		return
	}
	e := s.Engine
	mux.HandleFunc("GET /api/releases/{key}", func(w http.ResponseWriter, r *http.Request) {
		out := []map[string]any{}
		for _, x := range e.DB.ListReleases(r.PathValue("key")) {
			if x.Status == "failed" {
				continue
			}
			var info any
			if x.Info != "" {
				_ = json.Unmarshal([]byte(x.Info), &info)
			}
			out = append(out, map[string]any{"guid": x.Guid, "title": x.Title, "indexer": x.Indexer, "protocol": x.Protocol, "size": x.Size,
				"seeders": x.Seeders, "cf_score": x.CFScore, "probed": x.Probed, "status": x.Status, "info": info})
		}
		writeJSON(w, 200, out)
	})
	mux.HandleFunc("GET /api/history/{key}", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, e.DB.History(r.PathValue("key"), 200)) })
	mux.HandleFunc("GET /api/forecast/{key}", func(w http.ResponseWriter, r *http.Request) {
		it := e.DB.GetItem(r.PathValue("key"))
		if it == nil || it.ProfileID == 0 {
			writeJSON(w, 200, map[string]any{"error": "unknown item"})
			return
		}
		cur := e.Arr(it.App).FileScoreOf(it.Arr(), e.Local(it.Path))
		rep := e.ReportFor(it.App, it.ProfileID, []engine.Item{*it}, false)
		out := map[string]any{"current": cur.Score, "error": rep.Error}
		if rep.BestMenu != nil {
			out["best_menu"] = rep.BestMenu.Score
		}
		if rep.BestAny != nil {
			out["best_any"] = rep.BestAny.Score
		}
		writeJSON(w, 200, out)
	})
	mux.HandleFunc("POST /api/bulk", func(w http.ResponseWriter, r *http.Request) {
		b := body(r)
		type spec struct {
			st   []string
			kind string
		}
		table := map[string]spec{"search": {[]string{"wanted"}, "process"}, "approve": {[]string{"awaiting_approval"}, "finalize"},
			"retry": {[]string{"no_source", "failed", "skipped"}, "process"}, "recheck": {[]string{"satisfied", "up_to_date", "done"}, "process"}}
		sp, ok := table[str(b["action"])]
		if !ok {
			writeJSON(w, 400, map[string]any{"error": "unknown action"})
			return
		}
		n := 0
		for _, it := range e.DB.ListItems() {
			match := false
			for _, st := range sp.st {
				match = match || it.Status == st
			}
			if !match || (str(b["app"]) != "" && it.App != str(b["app"])) {
				continue
			}
			if sp.kind == "process" && (engine.LeftByOwner(it) || e.Worker.Assembling(it.Key)) {
				continue
			}
			if sp.kind == "process" {
				e.DB.ForgetTries(it.Key)
				e.DB.AddHistory(it.Key, "manual_search", "started by you (all)")
			}
			if e.Worker.Submit(sp.kind, it.Key) {
				n++
			}
		}
		writeJSON(w, 200, map[string]any{"queued": n})
	})
	mux.HandleFunc("POST /api/fix", func(w http.ResponseWriter, r *http.Request) {
		b := body(r)
		action := str(b["action"])
		switch action {
		case "retry", "fresh", "rescan", "remove", "ignore", "free_space", "test", "scan":
		default:
			writeJSON(w, 400, map[string]any{"error": "unknown action"})
			return
		}
		key, kind, app := str(b["key"]), str(b["kind"]), str(b["app"])
		if action == "test" || action == "scan" {
			if action == "test" {
				e.SetPreflightState("queued")
				e.Worker.Submit("preflight", "")
			} else {
				e.Worker.Submit("scan", "")
			}
			for _, it := range e.DB.ListItems() {
				if fx := engine.Classify(it.Status, it.Note); fx != nil && (kind == "" || fx.Kind == kind) {
					e.DB.UpdateItem(it.Key, engine.F{"fail_count": 0})
				}
			}
			writeJSON(w, 200, map[string]any{"done": 0, "started": true})
			return
		}
		var todo []engine.Item
		for _, it := range e.DB.ListItems() {
			fx := engine.Classify(it.Status, it.Note)
			if fx == nil || (key != "" && it.Key != key) || (key == "" && fx.Kind != kind) || (app != "" && it.App != app) {
				continue
			}
			todo = append(todo, it)
		}
		if action == "free_space" {
			go func() {
				e.Sweep(false, true, false)
				for _, it := range todo {
					e.DB.UpdateItem(it.Key, engine.F{"fail_count": 0})
					e.Worker.Submit("process", it.Key)
				}
			}()
			writeJSON(w, 200, map[string]any{"done": len(todo), "started": true})
			return
		}
		n := 0
		var rescan []engine.Item
		for _, it := range todo {
			k := it.Key
			switch action {
			case "retry", "fresh":
				how := "another version"
				if action == "fresh" {
					if key != "" {
						e.DB.ClearAttempts(k)
					} else { // a whole group: what was refused by hand, file by file, stays refused
						e.DB.ForgetTries(k)
					}
					e.DB.UnfailReleases(k)
					how = "from zero"
				}
				e.DB.UpdateItem(k, engine.F{"fail_count": 0})
				e.DB.AddHistory(k, "manual_search", "started by you ("+how+")")
				if e.Worker.Submit("process", k) {
					n++
				}
			case "ignore":
				e.DB.UpdateItem(k, engine.F{"status": "up_to_date", "note": "Left as it is, by you", "step": "", "checked": engine.Now(), "fail_count": 0})
				e.DB.AddHistory(k, "ignored", "left as it is, by you")
				n++
			case "remove":
				e.DB.DeleteItem(k)
				n++
			case "rescan":
				rescan = append(rescan, it)
				n++
			}
		}
		if len(rescan) > 0 {
			go func() { // one after the other: hundreds at once would flood Radarr/Sonarr
				for _, item := range rescan {
					if e.HealMissing(item) != "still" && e.DB.GetItem(item.Key) != nil {
						e.Worker.Submit("process", item.Key)
					}
				}
			}()
		}
		writeJSON(w, 200, map[string]any{"done": n})
	})
	mux.HandleFunc("POST /api/pause", func(w http.ResponseWriter, r *http.Request) {
		e.Worker.SetPaused(body(r)["paused"] == true)
		writeJSON(w, 200, e.Worker.Status())
	})
	// Stop: nothing new starts and the work in progress is cancelled at its next step (downloads are removed).
	mux.HandleFunc("POST /api/stop", func(w http.ResponseWriter, r *http.Request) {
		e.Worker.SetPaused(true)
		n := 0
		for _, k := range e.Worker.ActiveKeys() {
			e.Cancel(k, false)
			n++
		}
		writeJSON(w, 200, map[string]any{"ok": true, "cancelled": n})
	})
	mux.HandleFunc("POST /api/queue/first", func(w http.ResponseWriter, r *http.Request) {
		if k := str(body(r)["key"]); k != "" {
			goFirst(e, k)
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	})
	mux.HandleFunc("POST /api/item/cancel", func(w http.ResponseWriter, r *http.Request) {
		b := body(r)
		it := e.DB.GetItem(str(b["key"]))
		if it == nil {
			writeJSON(w, 404, map[string]any{"error": "unknown file"})
			return
		}
		restart := b["restart"] == true
		if it.Status == "running" || it.Status == "queued" {
			e.Cancel(it.Key, restart)
		} else if restart {
			e.DB.ClearAttempts(it.Key)
			e.DB.UnfailReleases(it.Key)
			e.DB.UpdateItem(it.Key, engine.F{"fail_count": 0})
			e.Worker.Submit("process", it.Key)
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	})
	mux.HandleFunc("POST /api/queue/skip", func(w http.ResponseWriter, r *http.Request) {
		if k := str(body(r)["key"]); k != "" {
			f := engine.F{"checked": engine.Now()}
			if it := e.DB.GetItem(k); it != nil && it.Status == "ready" { // prepared: it would be downloaded all the same
				f["status"], f["available"], f["note"] = "wanted", nil, "Skipped by you"
			}
			if it := e.DB.GetItem(k); it != nil && (it.Status == "running" || it.Status == "queued") {
				e.Skip(k)
			} else {
				e.DB.UpdateItem(k, f)
			}
			var keep []string
			for _, x := range e.Worker.Pinned() {
				if x != k {
					keep = append(keep, x)
				}
			}
			e.Worker.SetPinned(keep)
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	})
	mux.HandleFunc("POST /api/queue/settings", func(w http.ResponseWriter, r *http.Request) {
		d := body(r)
		upd := config.Map{}
		if o, ok := d["order"]; ok {
			if !orders[str(o)] {
				writeJSON(w, 400, map[string]any{"error": "unknown order"})
				return
			}
			upd["search_order"] = o
		}
		if c, ok := d["concurrency"]; ok {
			upd["concurrency"] = float64(max(1, min(8, toInt(c))))
		}
		if c, ok := d["prepare_workers"]; ok {
			upd["prepare_workers"] = float64(max(1, min(6, toInt(c))))
		}
		if c, ok := d["priority"]; ok {
			if p := str(c); p == "any" || p == "movies" || p == "series" {
				upd["search_priority"] = p
			}
		}
		if a, ok := d["queues_auto"]; ok {
			upd["queues_auto"] = a == true
		}
		if a, ok := d["auto_search"]; ok {
			upd["auto_search"] = a == true
		}
		if len(upd) > 0 {
			_ = s.Cfg.Update(upd)
		}
		upd["ok"] = true
		writeJSON(w, 200, upd)
	})
	mux.HandleFunc("POST /api/start-search", func(w http.ResponseWriter, r *http.Request) {
		o := str(body(r)["order"])
		if o == "" {
			o = "worst_video"
		}
		if !orders[o] {
			writeJSON(w, 400, map[string]any{"error": "unknown order"})
			return
		}
		_ = s.Cfg.Update(config.Map{"search_order": o, "search_confirmed": true, "auto_search": true})
		writeJSON(w, 200, map[string]any{"ok": true})
	})
	mux.HandleFunc("POST /api/preflight", func(w http.ResponseWriter, r *http.Request) {
		e.SetPreflightState("queued")
		e.Worker.Submit("preflight", "")
		writeJSON(w, 200, map[string]any{"ok": true})
	})
}
