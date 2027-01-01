//go:build cgo

package web

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/engine"
)

// The download programs: as many as one wants, those for torrents and those for Usenet.

// loaderRow is a program as the page shows it.
type loaderRow struct {
	engine.LoaderInfo
	Username string `json:"username"`
	SavePath string `json:"save_path"`
	Key      bool   `json:"key"` // a key or a password is saved (it never leaves the server)
}

func (s *Server) loaderRoutes(mux *http.ServeMux) {
	if s.Engine == nil {
		return
	}
	mux.HandleFunc("GET /api/downloaders", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, s.loaderList()) })
	mux.HandleFunc("GET /api/downloaders/live", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, s.loadersLive()) })
	mux.HandleFunc("GET /api/downloaders/seen", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, s.loadersSeen()) })
	mux.HandleFunc("POST /api/downloaders/trial", func(w http.ResponseWriter, r *http.Request) {
		if err := s.Engine.TryLoaders(); err != nil {
			writeJSON(w, 200, map[string]any{"ok": false, "message": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	})
	mux.HandleFunc("POST /api/downloaders", s.saveLoader)
	mux.HandleFunc("DELETE /api/downloaders/{id}", s.dropLoader)
}

func (s *Server) loaderList() map[string]any {
	cfg := s.Cfg.Get()
	out := map[string]any{"trial": s.Engine.Trial(), "trials": config.Bool(cfg, "download.trials")}
	for group, kinds := range map[string][]string{"torrent": clients.TorrentKinds, "usenet": clients.UsenetKinds} {
		rows := []loaderRow{}
		for _, l := range s.Engine.LoaderInfos(group == "torrent") {
			at := func(k string) string { return config.Str(cfg, l.Section+"."+k) }
			rows = append(rows, loaderRow{l, at("username"), at("save_path"), at("password")+at("api_key") != ""})
		}
		names := []map[string]string{}
		for _, k := range kinds {
			names = append(names, map[string]string{"kind": k, "name": clients.KindNames[k]})
		}
		out[group] = map[string]any{"share": config.Str(cfg, "download."+group+"_share"), "list": rows, "kinds": names}
	}
	return out
}

// loadersLive asks every program how it is, all at the same time.
func (s *Server) loadersLive() map[string]any {
	out := map[string]any{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	cfg := s.Cfg.Get()
	for _, l := range append(engine.TorrentLoaders(cfg), engine.UsenetLoaders(cfg)...) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m, err := s.Engine.LoaderLive(l)
			if err != nil {
				m = map[string]any{"error": friendly(err, l.URL)}
			} else if free, total, ok := diskSpace(s.Engine.DownloadLocal(str(m["folder"]))); ok {
				m["free_gb"], m["total_gb"] = free, total
			}
			mu.Lock()
			defer mu.Unlock()
			out[l.ID] = m
		}()
	}
	wg.Wait()
	return out
}

// loadersSeen are the programs Radarr, Sonarr and Prowlarr use and Audiograft does not. Their category is not taken: the
// cleanup empties Audiograft's own one. Their password is not known: these programs hide it.
func (s *Server) loadersSeen() []map[string]any {
	cfg := s.Cfg.Get()
	out := []map[string]any{}
	done := map[string]int{}
	mine := append(engine.TorrentLoaders(cfg), engine.UsenetLoaders(cfg)...)
	for _, app := range []string{"radarr", "sonarr", "prowlarr"} {
		if !config.Bool(cfg, app+".enabled") || config.Str(cfg, app+".url") == "" {
			continue
		}
		var l []clients.DownloadClient
		var err error
		if app == "prowlarr" {
			l, err = clients.NewProwlarr(config.Str(cfg, app+".url"), config.Str(cfg, app+".api_key")).DownloadClients()
		} else {
			var raw json.RawMessage
			if err = s.NewArr(app, config.Str(cfg, app+".url"), config.Str(cfg, app+".api_key")).Req("GET", "downloadclient", nil, nil, 0, &raw); err == nil {
				l, err = clients.ParseDownloadClients(raw)
			}
		}
		if err != nil {
			continue
		}
		for _, x := range engine.StrangeLoaders(l, mine) {
			if clients.KindNames[x.Kind] == "" || x.Host == "" {
				continue
			}
			at := clients.ClientURL(x)
			if i, had := done[x.Kind+at]; had {
				out[i]["from"] = append(out[i]["from"].([]string), capital(app))
				continue
			}
			done[x.Kind+at] = len(out)
			out = append(out, map[string]any{"kind": x.Kind, "name": x.Name, "url": at, "username": x.Username, "from": []string{capital(app)}})
		}
	}
	return out
}

// sameAddress compares two addresses whatever the way they were typed.
func sameAddress(a, b string) bool {
	norm := func(u string) string {
		if u != "" && !strings.Contains(u, "://") {
			u = "http://" + u
		}
		p, err := url.Parse(u)
		if err != nil {
			return u
		}
		return strings.ToLower(p.Host) + strings.TrimRight(p.Path, "/")
	}
	return a != "" && norm(a) == norm(b)
}

// saveLoader adds a program, or changes one (id). With "test", nothing is saved. A program that does not answer is only
// saved when asked twice ("anyway").
func (s *Server) saveLoader(w http.ResponseWriter, r *http.Request) {
	no := func(m string, more ...string) {
		out := map[string]any{"ok": false, "message": m}
		for _, k := range more {
			out[k] = true
		}
		writeJSON(w, 200, out)
	}
	b, cfg := body(r), s.Cfg.Get()
	id, kind := str(b["id"]), str(b["kind"])
	torrent := containsStr(clients.TorrentKinds, kind)
	if !torrent && !containsStr(clients.UsenetKinds, kind) {
		no("unknown service")
		return
	}
	at := strings.TrimRight(strings.TrimSpace(str(b["url"])), "/")
	if at == "" {
		no("Fill in the address first.")
		return
	}
	group := engine.UsenetLoaders(cfg)
	if torrent {
		group = engine.TorrentLoaders(cfg)
	}
	for _, l := range group {
		if l.ID != id && sameAddress(l.URL, at) {
			no(fmt.Sprintf("This address is already the one of %s", l.Name))
			return
		}
	}
	if id == "" {
		id = freeLoader(cfg, torrent)
	} else if engine.IsTorrentLoader(id) != torrent {
		no("unknown service")
		return
	}
	section := engine.LoaderSection(id)
	was, _ := config.At(cfg, section).(config.Map)
	m := config.Map{"url": at, "kind": kind}
	for _, k := range []string{"name", "username", "category", "save_path"} {
		if v, ok := b[k].(string); ok {
			m[k] = strings.TrimSpace(v)
		}
	}
	for _, k := range []string{"password", "api_key"} { // an empty box: the one saved is used
		if v, _ := b[k].(string); v != "" && v != config.Mask {
			m[k] = v
		}
	}
	if v, ok := b["rest"].(bool); ok {
		m["rest"] = v
	}
	if str(m["category"]) == "" {
		m["category"] = "audiograft"
	}
	if otherMachine(m, was) {
		no("The address changed: type the key or the password again to test it")
		return
	}
	added := strings.HasPrefix(section, "clients.") // (the others have a section of their own, with a switch)
	patch := config.Map{"clients": config.Map{id: m}}
	if !added {
		m["enabled"], patch = true, config.Map{section: m}
	}
	// what it would be, without saving it
	try, would := maps.Clone(was), maps.Clone(cfg)
	if try == nil {
		try = config.Map{}
	}
	maps.Copy(try, m)
	if added {
		old, _ := cfg["clients"].(config.Map)
		more := config.Map{id: try}
		for k, v := range old {
			if k != id {
				more[k] = v
			}
		}
		would["clients"] = more
	} else {
		would[section] = try
	}
	l, ok := engine.LoaderAt(would, id)
	if !ok {
		no("The key is missing")
		return
	}
	said, err := engine.LoaderVersion(would, l)
	if err != nil && b["anyway"] != true {
		no(friendly(err, at), "silent")
		return
	}
	if b["test"] == true {
		writeJSON(w, 200, map[string]any{"ok": true, "message": said})
		return
	}
	if msg := s.categoryTaken(patch); msg != "" {
		no(msg)
		return
	}
	if err := s.Cfg.Update(patch); err != nil {
		no(err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "message": said, "id": id})
}

// freeLoader is the name of a program that is added. The first one of each group goes where the only one always was.
func freeLoader(cfg config.Map, torrent bool) string {
	first, letter, l := "sab", "u_", engine.UsenetLoaders(cfg)
	if torrent {
		first, letter, l = "qbit", "t_", engine.TorrentLoaders(cfg)
	}
	if len(l) == 0 {
		return first
	}
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return letter + hex.EncodeToString(b)
}

// dropLoader takes a program out of Audiograft. Nothing is deleted in the program itself.
func (s *Server) dropLoader(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	section := engine.LoaderSection(id)
	var err error
	if strings.HasPrefix(section, "clients.") {
		err = s.Cfg.Forget(id)
	} else {
		kind := "qbittorrent"
		if !engine.IsTorrentLoader(id) {
			kind = "sabnzbd"
		}
		m := config.Map{"url": "", "name": "", "username": "", "password": "", "rest": false, "kind": kind, "enabled": false}
		if kind == "sabnzbd" {
			m["api_key"] = ""
		} else {
			m["save_path"] = ""
		}
		err = s.Cfg.Update(config.Map{section: m})
	}
	if err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "message": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
