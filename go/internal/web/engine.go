package web

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/engine"
)

// Engine routes: searching a file, approving, cancelling, the worker, per-file details. They exist only when the engine
// is plugged in (Server.Engine).
func (s *Server) engineRoutes(mux *http.ServeMux) {
	e := s.Engine
	if e == nil {
		return
	}
	bad := func(w http.ResponseWriter, code int, msg string) {
		writeJSON(w, code, map[string]any{"ok": false, "message": msg})
	}
	item := func(w http.ResponseWriter, r *http.Request) *engine.Item {
		it := e.DB.GetItem(r.PathValue("key"))
		if it == nil {
			bad(w, 404, "unknown file")
		}
		return it
	}
	mux.HandleFunc("POST /api/items/{key}/search", func(w http.ResponseWriter, r *http.Request) {
		if it := item(w, r); it != nil {
			ok := e.Worker.Submit("process", it.Key)
			writeJSON(w, 200, map[string]any{"ok": true, "queued": ok})
		}
	})
	mux.HandleFunc("POST /api/items/{key}/approve", func(w http.ResponseWriter, r *http.Request) {
		it := item(w, r)
		if it == nil {
			return
		}
		if it.Status != "awaiting_approval" {
			bad(w, 409, "nothing is waiting for approval on this file")
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "queued": e.Worker.Submit("finalize", it.Key)})
	})
	mux.HandleFunc("POST /api/items/{key}/reject", func(w http.ResponseWriter, r *http.Request) {
		if it := item(w, r); it != nil {
			e.Reject(it.Key)
			writeJSON(w, 200, map[string]any{"ok": true})
		}
	})
	mux.HandleFunc("POST /api/items/{key}/cancel", func(w http.ResponseWriter, r *http.Request) {
		if it := item(w, r); it != nil {
			e.Cancel(it.Key, r.URL.Query().Get("restart") == "1")
			writeJSON(w, 200, map[string]any{"ok": true})
		}
	})
	mux.HandleFunc("GET /api/items/{key}/detail", func(w http.ResponseWriter, r *http.Request) {
		it := item(w, r)
		if it == nil {
			return
		}
		writeJSON(w, 200, map[string]any{"item": it, "job": e.JobOf(*it), "logs": e.DB.Logs(it.Key, 0, 300),
			"history": e.DB.History(it.Key, 100), "attempts": e.DB.Attempts(it.Key)})
	})
	// What makes the Radarr/Sonarr score of a file: every custom format matched by its name, with its points, plus what
	// the changes already made did to it and what the waiting plan intends.
	mux.HandleFunc("GET /api/items/{key}/score", func(w http.ResponseWriter, r *http.Request) {
		it := item(w, r)
		if it == nil {
			return
		}
		out := map[string]any{"key": it.Key, "title": it.Title, "score": it.ArrScore}
		name := strings.TrimSuffix(filepath.Base(it.Path), filepath.Ext(it.Path))
		out["file"] = name
		if p := e.Parse(it.App, name); p != nil {
			fs, _ := e.Arr(it.App).ProfileFormatScores(it.ProfileID)
			type row struct {
				Name   string `json:"name"`
				Points int    `json:"points"`
			}
			var rows []row
			sum := 0
			for _, f := range p.Formats {
				rows = append(rows, row{f, fs[f]})
				sum += fs[f]
			}
			out["formats"], out["sum"] = rows, sum
			if p.Score != nil {
				out["parsed_score"] = *p.Score
			}
			if sm, err := e.ProfileSummary(it.App, it.ProfileID); err == nil && sm != nil {
				out["profile"] = map[string]any{"name": sm.Name, "min": sm.MinScore, "cutoff": sm.CutoffScore}
			}
		}
		out["changes"] = e.DB.ChangesOf(it.Key)
		if it.Plan != "" {
			var plan engine.StoredPlan
			if json.Unmarshal([]byte(it.Plan), &plan) == nil {
				out["plan"] = plan.Explain
			}
		}
		writeJSON(w, 200, out)
	})
	mux.HandleFunc("GET /api/jobs", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, e.Jobs()) })
	mux.HandleFunc("GET /api/worker", func(w http.ResponseWriter, r *http.Request) {
		st := e.Worker.Status()
		st["preflight"] = e.Preflight
		st["resume"] = e.Resume
		writeJSON(w, 200, st)
	})
	mux.HandleFunc("POST /api/worker/pause", func(w http.ResponseWriter, r *http.Request) {
		e.Worker.SetPaused(r.URL.Query().Get("on") != "0")
		writeJSON(w, 200, map[string]any{"ok": true, "paused": e.Worker.Paused()})
	})
	mux.HandleFunc("POST /api/items/{key}/first", func(w http.ResponseWriter, r *http.Request) {
		if it := item(w, r); it != nil {
			pin := []string{it.Key}
			for _, k := range e.Worker.Pinned() {
				if k != it.Key {
					pin = append(pin, k)
				}
			}
			e.Worker.SetPinned(pin)
			writeJSON(w, 200, map[string]any{"ok": true})
		}
	})
	mux.HandleFunc("GET /api/changes", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		lim, _ := strconv.Atoi(q.Get("limit"))
		off, _ := strconv.Atoi(q.Get("offset"))
		if lim <= 0 || lim > 500 {
			lim = 100
		}
		out := q.Get("outcome")
		if out == "" {
			out = "applied"
		}
		total, rows := e.DB.Changes(out, q.Get("q"), lim, off)
		for i := range rows {
			// a failure line often has no text of its own: show what the file itself says now
			if rows[i].Note == "" && out == "failed" {
				if it := e.DB.GetItem(rows[i].Key); it != nil {
					rows[i].Note = it.Note
				}
			}
		}
		writeJSON(w, 200, map[string]any{"total": total, "rows": rows, "counts": e.DB.ChangeCounts()})
	})
	// Everything the Activity page shows in one call: the engine's state, and for each file being worked on what it is
	// doing, how far it is, how long is left, what it is fetching and what that changes in the final file.
	mux.HandleFunc("GET /api/activity", func(w http.ResponseWriter, r *http.Request) {
		type row struct {
			Key      string          `json:"key"`
			Title    string          `json:"title"`
			Status   string          `json:"status"`
			Step     string          `json:"step"`
			Progress float64         `json:"progress"`
			Note     string          `json:"note"`
			Size     int64           `json:"size"`
			Current  json.RawMessage `json:"current,omitempty"`
			Job      *engine.JobView `json:"job,omitempty"`
			Plan     map[string]any  `json:"plan,omitempty"`
			Slot     int             `json:"slot"`
		}
		slots, _ := e.Worker.Status()["slots"].(map[string]int)
		mk := func(it engine.Item, full bool) row {
			x := row{Key: it.Key, Title: it.Title, Status: it.Status, Step: it.Step, Progress: it.Progress, Note: it.Note, Size: it.Size, Slot: slots[it.Key]}
			if !full {
				return x
			}
			if json.Valid([]byte(it.Current)) && it.Current != "" {
				x.Current = json.RawMessage(it.Current)
			}
			jv := e.JobOf(it)
			x.Job = &jv
			if it.Plan != "" {
				var p engine.StoredPlan
				if json.Unmarshal([]byte(it.Plan), &p) == nil {
					x.Plan = map[string]any{"explain": p.Explain, "score_new": p.ScoreNew, "score_cur": p.ScoreCur,
						"arr_score": p.ArrScore, "arr_score_cur": p.ArrScoreCur, "target_size": p.TargetSize, "new_title": p.NewTitle}
				}
			}
			return x
		}
		// files that are really being worked on come first; the ones only waiting in line are counted, not listed
		rows := []row{}
		waiting := 0
		for _, st := range []string{"running", "awaiting_approval", "queued"} {
			for _, it := range e.DB.ItemsWithStatus(st) {
				if st == "queued" {
					waiting++
					continue
				}
				rows = append(rows, mk(it, true))
			}
		}
		next := []row{}
		for _, k := range e.Worker.Status()["next"].([]string) {
			if it := e.DB.GetItem(k); it != nil {
				next = append(next, mk(*it, false))
			}
		}
		st := e.Worker.Status()
		st["preflight"] = e.Preflight
		cfg := s.Cfg.Get()
		writeJSON(w, 200, map[string]any{"worker": st, "jobs": rows, "next": next,
			"mode": config.Str(cfg, "mode"), "auto_search": config.Bool(cfg, "auto_search"),
			"confirmed": config.Bool(cfg, "search_confirmed"), "order": config.Str(cfg, "search_order"), "waiting": waiting})
	})
	// The files that need a hand, grouped by the kind of problem, with the buttons that fit each kind.
	mux.HandleFunc("GET /api/tofix", func(w http.ResponseWriter, r *http.Request) {
		type fx struct {
			Key   string `json:"key"`
			Title string `json:"title"`
			Note  string `json:"note"`
			Tries int    `json:"tries"`
		}
		type group struct {
			Kind    string   `json:"kind"`
			Actions []string `json:"actions"`
			Auto    bool     `json:"auto"`
			Count   int      `json:"count"`
			Items   []fx     `json:"items"`
		}
		by := map[string]*group{}
		order := []string{}
		for _, it := range e.DB.ListItems() {
			f := engine.Classify(it.Status, it.Note)
			if f == nil {
				continue
			}
			g := by[f.Kind]
			if g == nil {
				g = &group{Kind: f.Kind, Actions: f.Actions, Auto: f.Auto, Items: []fx{}}
				by[f.Kind] = g
				order = append(order, f.Kind)
			}
			g.Count++
			if len(g.Items) < 30 {
				g.Items = append(g.Items, fx{it.Key, it.Title, it.Note, it.FailCount})
			}
		}
		out := []*group{}
		for _, k := range order {
			out = append(out, by[k])
		}
		writeJSON(w, 200, out)
	})
	mux.HandleFunc("GET /api/engine/logs", func(w http.ResponseWriter, r *http.Request) {
		after, _ := strconv.Atoi(r.URL.Query().Get("after"))
		writeJSON(w, 200, e.DB.Logs("", after, 300))
	})
}
