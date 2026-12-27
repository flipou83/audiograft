//go:build cgo

package engine

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
)

// The advice: what is wrong or could be better around Audiograft (a program that is not connected or does not answer, a
// setting of another program that costs downloads). It joins the alerts of the settings. Nothing is changed anywhere.

const (
	counselKey    = "counsel"
	counselHidden = "counsel_hidden"
)

// Advices are those found at the last look, without the ones the person has put away and those that are settled since.
func (c *Ctx) Advices() (out []Finding) {
	var l []Finding
	hidden := map[string]bool{}
	c.DB.KVGet(counselKey, &l)
	c.DB.KVGet(counselHidden, &hidden)
	cfg := c.Config()
	for _, f := range l {
		app, off := strings.CutPrefix(f.ID, "advice_connect_")
		if !hidden[f.ID] && !(off && config.Bool(cfg, app+".enabled")) {
			out = append(out, f)
		}
	}
	return out
}

// HideAdvice puts one away for good.
func (c *Ctx) HideAdvice(id string) {
	hidden := map[string]bool{}
	c.DB.KVGet(counselHidden, &hidden)
	hidden[id] = true
	c.DB.KVSet(counselHidden, hidden)
}

// knock says whether something listens there. unsure: no clear answer (another network, a firewall).
func knock(address string) (open, unsure bool) {
	conn, err := net.DialTimeout("tcp", address, 4*time.Second)
	if err == nil {
		conn.Close()
		return true, false
	}
	return false, !errors.Is(err, syscall.ECONNREFUSED)
}

func hostPort(link string) string {
	if !strings.Contains(link, "://") {
		link = "http://" + link
	}
	u, err := url.Parse(link)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"https": "443"}[u.Scheme]
		if port == "" {
			port = "80"
		}
	}
	return net.JoinHostPort(u.Hostname(), port)
}

var programNames = map[string]string{"radarr": "Radarr", "sonarr": "Sonarr", "prowlarr": "Prowlarr", "sabnzbd": "SABnzbd", "qbittorrent": "qBittorrent", "qbittorrent2": "qBittorrent (backup)",
	"bazarr": "Bazarr", "seerr": "Seerr", "jellyfin": "Jellyfin", "emby": "Emby", "plex": "Plex"}

// counsel looks around.
func (c *Ctx) counsel() (out []Finding) {
	cfg := c.Config()
	add := func(id, severity, title string, examples []string, try ...string) {
		out = append(out, Finding{ID: "advice_" + id, Severity: severity, Title: title, Count: 1, Recent: 1, Advice: true, Examples: examples, TryFirst: try})
	}
	on := func(app string) bool { return config.Bool(cfg, app+".enabled") && config.Str(cfg, app+".url") != "" }

	silent := map[string]bool{}
	for _, app := range []string{"radarr", "sonarr", "prowlarr", "sabnzbd", "qbittorrent", "qbittorrent2", "bazarr", "seerr", "jellyfin", "emby", "plex"} {
		at := hostPort(config.Str(cfg, app+".url"))
		if !on(app) || at == "" {
			continue
		}
		if open, _ := knock(at); !open {
			silent[app] = true
			add("silent_"+app, "high", fmt.Sprintf("%s does not answer", programNames[app]), nil,
				"Start it again on your server, or correct its address below.")
		}
	}
	if !on("bazarr") {
		add("connect_bazarr", "medium", "Bazarr is not connected: nobody looks for subtitles on the Internet", nil,
			"Bazarr must run on your server. Type its address and its key below: Audiograft takes care of the rest.")
	} else if p := c.SubsState().Problem; p != "" && !silent["bazarr"] {
		add("bazarr_problem", "high", "Bazarr is connected but something is wrong", []string{p}, "Check its key below, then press Test.")
	}

	if torrentsOn := TorrentClients(cfg); len(torrentsOn) > 0 {
		for _, q := range torrentsOn {
			if silent[q] || c.qbitFor(q).Connected() {
				continue
			}
			add("vpn_"+q, "high", fmt.Sprintf("%s has no way out to the Internet", programNames[q]), nil,
				"Its VPN is probably down: start qBittorrent and its VPN again.",
				"Until then, switch it off in Radarr and Sonarr (Settings > Download Clients): they still send it downloads that will never start.")
		}
	}

	if on("sabnzbd") && !silent["sabnzbd"] {
		if m, err := c.sab().Settings(); err == nil {
			var used, off []string
			l, _ := m["servers"].([]any)
			for _, x := range l {
				s, _ := x.(map[string]any)
				if s == nil {
					continue
				}
				name := or(fmt.Sprint(s["displayname"]), fmt.Sprint(s["host"]))
				if fmt.Sprint(s["enable"]) == "1" || s["enable"] == true {
					used = append(used, name)
				} else {
					off = append(off, name)
				}
			}
			if len(used) == 1 && len(off) > 0 {
				add("one_server", "low", "Only one news server is switched on in SABnzbd", []string{strings.Join(off, ", ")},
					"Another one, used last (a higher priority number), gives the pieces that are missing. Switch it on if you still have credit there.")
			}
		}
	}

	dead, plexSeen := map[string][]string{}, false
	for _, app := range []string{"radarr", "sonarr"} {
		if !on(app) || silent[app] {
			continue
		}
		a, wait := c.Arr(app), 30*time.Second
		var notes []struct {
			Name   string `json:"name"`
			Impl   string `json:"implementation"`
			Fields []struct {
				Name  string `json:"name"`
				Value any    `json:"value"`
			} `json:"fields"`
		}
		if a.Req("GET", "notification", nil, nil, wait, &notes) == nil {
			for _, n := range notes {
				if n.Impl != "PlexServer" && n.Impl != "MediaBrowser" {
					continue
				}
				var host, port string
				for _, f := range n.Fields {
					switch f.Name {
					case "host":
						host, _ = f.Value.(string)
					case "port":
						port = strconv.Itoa(int(toF(f.Value)))
					}
				}
				if host == "" || port == "" {
					continue
				}
				open, unsure := knock(net.JoinHostPort(host, port))
				if open && n.Impl == "PlexServer" {
					plexSeen = true
				}
				if !open && !unsure && !slices.Contains(dead[n.Name], programNames[app]) {
					dead[n.Name] = append(dead[n.Name], programNames[app])
				}
			}
		}
		var health []struct {
			Source  string `json:"source"`
			Message string `json:"message"`
		}
		if a.Req("GET", "health", nil, nil, wait, &health) == nil {
			for _, h := range health {
				if strings.HasPrefix(h.Source, "ImportListStatus") {
					_, which, _ := strings.Cut(h.Message, ": ")
					add("lists_"+app, "low", fmt.Sprintf("Lists of %s no longer answer", programNames[app]), []string{which}, "Take them out in Settings > Lists, or replace them.")
				}
			}
		}
		if app == "radarr" {
			var lists []map[string]any
			if a.Req("GET", "importlist", nil, nil, wait, &lists) == nil {
				var early []string
				for _, l := range lists {
					if m := l["minimumAvailability"]; l["enabled"] == true && l["enableAuto"] == true && l["searchOnAdd"] == true && (m == "inCinemas" || m == "announced") {
						early = append(early, fmt.Sprint(l["name"]))
					}
				}
				if len(early) > 0 {
					add("early_lists", "low", "Some lists of Radarr look for films that are still in theatres", []string{strings.Join(early, ", ")},
						"Choose 'Released' as Minimum Availability in these lists: before that, there is nothing good to download.")
				}
			}
		}
	}
	if plexSeen && !on("plex") {
		add("connect_plex", "medium", "Plex runs but is not connected to Audiograft", nil, "Type its address and its key below: a film somebody is watching there is then never replaced.")
	}
	for name, apps := range dead {
		add("dead_"+strings.ToLower(name), "medium", fmt.Sprintf("%s call '%s', which does not answer", strings.Join(apps, ", "), short(name, 60)), nil,
			"Start this player again, or take it out in Settings > Connect if you no longer use it.")
	}

	for _, app := range []string{"jellyfin", "emby"} {
		if !on(app) || silent[app] {
			continue
		}
		var l []struct{ Name, Status string }
		if clients.NewPlayer(config.Str(cfg, app+".url"), config.Str(cfg, app+".api_key")).Read("/Plugins", &l) != nil {
			continue
		}
		var wait []string
		for _, p := range l {
			if p.Status == "Restart" && !slices.Contains(wait, p.Name) {
				wait = append(wait, p.Name)
			}
		}
		if len(wait) > 0 {
			add("restart_"+app, "low", fmt.Sprintf("%s must be started again to finish its updates", programNames[app]), []string{strings.Join(wait, ", ")})
		}
	}

	if MarkTag(cfg) != "off" {
		lost := 0
		for _, it := range c.DB.ListItems() {
			if c.lostTag(it) {
				lost++
			}
		}
		if lost >= 20 {
			add("renamed", "high", fmt.Sprintf("Another program has renamed %d files made here", lost), nil,
				"Their points are put back by themselves, but it happens again each time. Look for a task that renames the files (Profilarr, a script) and switch it off.")
		}
	}
	return out
}

func (w *Worker) counselLoop() {
	c := w.c
	for wait := 5 * time.Minute; ; wait = 30 * time.Minute {
		select {
		case <-w.stop:
			return
		case <-time.After(wait):
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					c.Warn("", "advice: %v", r)
				}
			}()
			c.DB.KVSet(counselKey, c.counsel())
		}()
	}
}
