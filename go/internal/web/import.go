//go:build cgo

package web

// Importing the download programs: their address and user name are read from Radarr, Sonarr and Prowlarr, which already
// talk to them. Two things are never imported:
//   - a category: Audiograft cleans up its own category by deleting the files, it must not take one another program uses;
//   - an empty password: these programs hide their passwords, so the one already saved here is kept.

import (
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
)

// sameAddress compares two client addresses whatever the way they were typed.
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

// mergeClients removes the duplicates (the same program declared in Radarr and in Sonarr), keeping the first one's place
// and any user name or secret another declaration gives.
func mergeClients(list []clients.DownloadClient) []clients.DownloadClient {
	var out []clients.DownloadClient
next:
	for _, c := range list {
		if !c.Enabled || (c.Kind != "qbittorrent" && c.Kind != "sabnzbd") {
			continue
		}
		for i := range out {
			if out[i].Kind == c.Kind && sameAddress(clients.ClientURL(out[i]), clients.ClientURL(c)) {
				if out[i].Username == "" {
					out[i].Username = c.Username
				}
				if out[i].Password == "" {
					out[i].Password = c.Password
				}
				if out[i].APIKey == "" {
					out[i].APIKey = c.APIKey
				}
				continue next
			}
		}
		out = append(out, c)
	}
	return out
}

// clientPatch turns the clients found into settings: the first SABnzbd, and up to two qBittorrent (the main one and the
// backup). A qBittorrent already set up as main stays the main one.
func clientPatch(found []clients.DownloadClient, cur config.Map) (patch config.Map, lines []string) {
	patch = config.Map{}
	set := func(section string, c clients.DownloadClient, extra config.Map) {
		m := config.Map{"url": clients.ClientURL(c)}
		for k, v := range extra {
			if v != "" {
				m[k] = v
			}
		}
		patch[section] = m
	}
	var torrents []clients.DownloadClient
	for _, c := range found {
		if c.Kind == "qbittorrent" {
			torrents = append(torrents, c)
		} else if patch["sabnzbd"] == nil {
			set("sabnzbd", c, config.Map{"api_key": c.APIKey})
			lines = append(lines, "SABnzbd: "+clients.ClientURL(c))
		}
	}
	main := config.Str(cur, "qbittorrent.url")
	sort.SliceStable(torrents, func(i, j int) bool {
		return sameAddress(clients.ClientURL(torrents[i]), main) && !sameAddress(clients.ClientURL(torrents[j]), main)
	})
	for i, c := range torrents[:min(2, len(torrents))] {
		section, name := "qbittorrent", "qBittorrent (main)"
		if i == 1 {
			section, name = "qbittorrent2", "qBittorrent (backup)"
		}
		set(section, c, config.Map{"username": c.Username, "password": c.Password})
		lines = append(lines, name+": "+clients.ClientURL(c))
	}
	return patch, lines
}

func (s *Server) importClients(w http.ResponseWriter, r *http.Request) {
	cfg := s.Cfg.Get()
	var all []clients.DownloadClient
	var errs []string
	// Radarr and Sonarr first, each in its own order of priority; then Prowlarr
	for _, app := range []string{"radarr", "sonarr"} {
		if !config.Bool(cfg, app+".enabled") {
			continue
		}
		var raw json.RawMessage
		err := s.NewArr(app, config.Str(cfg, app+".url"), config.Str(cfg, app+".api_key")).Req("GET", "downloadclient", nil, nil, 0, &raw)
		var l []clients.DownloadClient
		if err == nil {
			l, err = clients.ParseDownloadClients(raw)
		}
		if err != nil {
			errs = append(errs, friendly(err, config.Str(cfg, app+".url")))
			continue
		}
		sort.SliceStable(l, func(i, j int) bool { return l[i].Priority < l[j].Priority })
		all = append(all, l...)
	}
	if config.Bool(cfg, "prowlarr.enabled") && config.Str(cfg, "prowlarr.url") != "" {
		l, err := clients.NewProwlarr(config.Str(cfg, "prowlarr.url"), config.Str(cfg, "prowlarr.api_key")).DownloadClients()
		if err != nil {
			errs = append(errs, friendly(err, config.Str(cfg, "prowlarr.url")))
		}
		all = append(all, l...)
	}
	patch, lines := clientPatch(mergeClients(all), cfg)
	if len(patch) == 0 {
		msg := "No downloader found in Radarr, Sonarr or Prowlarr."
		if len(errs) > 0 {
			msg = strings.Join(errs, " ")
		}
		writeJSON(w, 200, map[string]any{"ok": false, "message": msg})
		return
	}
	if err := s.Cfg.Update(patch); err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "message": err.Error()})
		return
	}
	msg := "Imported - " + strings.Join(lines, " | ") + ". Passwords are never given by these programs: type each one once in Settings, then press Test."
	writeJSON(w, 200, map[string]any{"ok": true, "message": msg, "found": lines})
}
