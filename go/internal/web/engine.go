package web

import (
	"net/http"
	"strconv"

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
		writeJSON(w, 200, map[string]any{"total": total, "rows": rows, "counts": e.DB.ChangeCounts()})
	})
	mux.HandleFunc("GET /api/engine/logs", func(w http.ResponseWriter, r *http.Request) {
		after, _ := strconv.Atoi(r.URL.Query().Get("after"))
		writeJSON(w, 200, e.DB.Logs("", after, 300))
	})
}
