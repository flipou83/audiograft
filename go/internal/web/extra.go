package web

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/inflight"
	"github.com/flipou83/audiograft/internal/selfupdate"
	"github.com/flipou83/audiograft/internal/tools"
)

// ConfigDir is where the program keeps its files (set by main; used by the in-app update and the tools).
var ConfigDir string

// BuiltIn is the version baked in the image (what the update compares to, even when an updated copy is running).
var BuiltIn = ""

// testOther checks the services that are not Radarr/Sonarr.
func (s *Server) testOther(svc string, sec config.Map) map[string]any {
	ok := func(m string) map[string]any { return map[string]any{"ok": true, "message": m} }
	no := func(m string) map[string]any { return map[string]any{"ok": false, "message": m} }
	u := strings.TrimRight(str(sec["url"]), "/")
	if svc == "usenet" {
		if s.Engine == nil {
			return no("not available")
		}
		m, err := s.Engine.TestUsenet(u, str(sec["username"]), str(sec["password"]))
		if err != nil {
			return no(err.Error())
		}
		return ok(m)
	}
	if u == "" {
		return no("Fill in the address first.")
	}
	switch svc {
	case "prowlarr":
		m, err := clients.NewProwlarr(u, str(sec["api_key"])).Status()
		if err != nil {
			return no(friendly(err, u))
		}
		return ok(m)
	case "jellyfin", "emby", "plex":
		v, err := clients.NewPlayer(u, str(sec["api_key"])).Version()
		if err != nil {
			return no(friendly(err, u))
		}
		if is := clients.PlayerKind(v); is != svc && (is != "emby" || svc == "plex") { // (Emby does not always say its name)
			return no("This address is the one of " + v + ".")
		}
		return ok(v)
	case "seerr":
		v, err := clients.NewSeerr(u, str(sec["api_key"])).Version()
		if err != nil {
			return no(friendly(err, u))
		}
		return ok("Seerr " + v)
	case "bazarr":
		v, err := clients.NewBazarr(u, str(sec["api_key"])).Version()
		if err != nil {
			return no(friendly(err, u))
		}
		return ok("Bazarr " + v)
	case "sabnzbd":
		sab := clients.NewSAB(u, str(sec["api_key"]))
		v, err := sab.Version()
		if err == nil { // (it gives its version to anybody: only another question says whether the key is right)
			_, err = sab.Speed()
		}
		if err != nil {
			return no(friendly(err, u))
		}
		return ok("SABnzbd " + v)
	case "qbittorrent", "qbittorrent2":
		v, err := clients.NewQBit(u, str(sec["username"]), str(sec["password"])).Version()
		if err != nil {
			return no(friendly(err, u))
		}
		return ok("qBittorrent " + v)
	case "tdarr":
		c := http.Client{Timeout: 10 * time.Second}
		resp, err := c.Get(u + "/api/v2/status")
		if err != nil {
			return no(friendly(err, u))
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return no(fmt.Sprintf("Tdarr answered %d: wrong address?", resp.StatusCode))
		}
		var st struct {
			Version string `json:"version"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&st)
		return ok("Tdarr " + st.Version)
	}
	return no("unknown service")
}

var updMu sync.Mutex

// restartWhenQuiet restarts at once, unless an assembly has begun in the meantime (the download of the update can take
// minutes): nothing new starts any more, and the restart waits for the end of what is being assembled.
func (s *Server) restartWhenQuiet() {
	if s.Engine != nil && s.Engine.Worker != nil {
		s.Engine.Worker.SetDraining(true)
		for end := time.Now().Add(3 * time.Hour); s.Engine.FinalizeRunning() && time.Now().Before(end); {
			time.Sleep(5 * time.Second)
		}
	}
	selfupdate.Restart(1500 * time.Millisecond)
}

// extraRoutes are the routes of the update, the tools, the advice and the import.
func (s *Server) extraRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/update-check", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, struct {
			selfupdate.Info
			Auto      bool   `json:"auto"`
			AutoState string `json:"auto_state,omitempty"`
			Refused   string `json:"refused,omitempty"`
		}{selfupdate.Check(Version, ConfigDir), AutoUpdateOn(s.Cfg.Get()), AutoState(), selfupdate.Refused(ConfigDir)})
	})
	mux.HandleFunc("POST /api/update/install", func(w http.ResponseWriter, r *http.Request) {
		if s.Engine != nil && s.Engine.FinalizeRunning() {
			writeJSON(w, 409, map[string]any{"ok": false, "message": "A file is being assembled right now: wait until it is done, then update."})
			return
		}
		if !updMu.TryLock() {
			writeJSON(w, 409, map[string]any{"ok": false, "message": "An update is already running."})
			return
		}
		defer updMu.Unlock()
		v, err := selfupdate.Install(ConfigDir, BuiltIn)
		if err != nil {
			writeJSON(w, 200, map[string]any{"ok": false, "message": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "version": v, "message": "Updated to " + v + ". Restarting..."})
		go s.restartWhenQuiet()
	})
	mux.HandleFunc("POST /api/update/reset", func(w http.ResponseWriter, r *http.Request) {
		if s.Engine != nil && s.Engine.FinalizeRunning() {
			writeJSON(w, 409, map[string]any{"ok": false, "message": "A file is being assembled right now: wait until it is done, then update."})
			return
		}
		selfupdate.Reset(ConfigDir)
		writeJSON(w, 200, map[string]any{"ok": true, "message": "Back to the version of the image. Restarting..."})
		go s.restartWhenQuiet()
	})
	mux.HandleFunc("GET /api/tools", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"versions": tools.Versions(), "check": tools.Last(ConfigDir)})
	})
	mux.HandleFunc("POST /api/tools/update", func(w http.ResponseWriter, r *http.Request) {
		go tools.UpdateAll(ConfigDir)
		writeJSON(w, 200, map[string]any{"ok": true, "message": "Updating ffmpeg and the other tools in the background."})
	})
	mux.HandleFunc("GET /api/diagnostics", func(w http.ResponseWriter, r *http.Request) {
		out := map[string]any{"waiting": inflight.WaitingCalls(5), "memory": inflight.Memory(), "version": Version}
		if r.URL.Query().Get("stacks") == "1" {
			out["stacks"] = inflight.Stacks()
		}
		if s.Engine != nil {
			out["jobs"] = s.Engine.Jobs()
		}
		writeJSON(w, 200, out)
	})
	if s.Engine == nil {
		return
	}
	e := s.Engine
	mux.HandleFunc("POST /api/import/{app}", func(w http.ResponseWriter, r *http.Request) {
		app := r.PathValue("app")
		if app != "radarr" && app != "sonarr" {
			writeJSON(w, 404, map[string]any{"ok": false, "message": "unknown app"})
			return
		}
		writeJSON(w, 200, e.ImportProfile(app, toInt(r.URL.Query().Get("profile")), r.URL.Query().Get("apply") != "0"))
	})
	var advMu sync.Mutex
	var advRes any
	advBusy := false
	mux.HandleFunc("GET /api/advice", func(w http.ResponseWriter, r *http.Request) {
		refresh := r.URL.Query().Get("refresh") == "1"
		advMu.Lock()
		defer advMu.Unlock()
		if advRes == nil || refresh {
			if !advBusy {
				advBusy = true
				go func() {
					res := e.AdviceAll(refresh)
					advMu.Lock()
					advRes, advBusy = res, false
					advMu.Unlock()
				}()
			}
			if advRes == nil {
				writeJSON(w, 200, map[string]any{"pending": true})
				return
			}
		}
		writeJSON(w, 200, map[string]any{"pending": advBusy, "profiles": advRes})
	})
	mux.HandleFunc("POST /api/import-clients", s.importClients)
}
