//go:build cgo

package web

import (
	"crypto/subtle"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"runtime"

	"github.com/flipou83/audiograft/internal/engine"
	"github.com/flipou83/audiograft/internal/media"
)

// The other computers that help: what the page shows of them, and what they ask themselves (/api/node/, with the code).

func (s *Server) farmRoutes(mux *http.ServeMux) {
	e := s.Engine
	if e == nil {
		return
	}
	mux.HandleFunc("GET /api/farm", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, e.FarmView()) })
	mux.HandleFunc("GET /api/farm/recipe", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"code": e.FarmCode(), "url": "http://" + r.Host, "mounts": e.FarmMounts(), "user": []int{os.Getuid(), os.Getgid()}})
	})
	mux.HandleFunc("POST /api/farm", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Name string           `json:"name"`
			Pref *engine.FarmPref `json:"pref"`
			Pool *int             `json:"pool"`
		}
		if json.NewDecoder(r.Body).Decode(&b) != nil {
			http.Error(w, "bad request", 400)
			return
		}
		e.FarmSet(b.Name, b.Pref, b.Pool)
		writeJSON(w, 200, e.FarmView())
	})
	mux.HandleFunc("DELETE /api/farm/{name}", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"ok": e.FarmForget(r.PathValue("name"))})
	})
	node := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Audiograft-Code")), []byte(e.FarmCode())) != 1 {
				http.Error(w, "wrong code", http.StatusForbidden)
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("POST /api/node/beat", node(func(w http.ResponseWriter, r *http.Request) {
		var b engine.FarmBeat
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			http.Error(w, "bad request", 400)
			return
		}
		from, _, _ := net.SplitHostPort(r.RemoteAddr)
		writeJSON(w, 200, e.FarmHear(b, from))
	}))
	give := func(w http.ResponseWriter, r *http.Request, path string) {
		if r.URL.Query().Get("arch") != runtime.GOARCH {
			http.Error(w, "another kind of processor", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeFile(w, r, path)
	}
	mux.HandleFunc("GET /api/node/program", node(func(w http.ResponseWriter, r *http.Request) {
		p, err := os.Executable()
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		give(w, r, p)
	}))
	mux.HandleFunc("GET /api/node/tool/{name}", node(func(w http.ResponseWriter, r *http.Request) {
		n := r.PathValue("name")
		if n != "ffmpeg" && n != "ffprobe" {
			http.NotFound(w, r)
			return
		}
		give(w, r, media.Exe(n))
	}))
}
