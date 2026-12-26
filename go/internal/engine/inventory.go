//go:build cgo

package engine

import (
	"fmt"
	"math"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
)

// How the other programs are set, for the journal: it shows what Audiograft could make use of, and settings that
// contradict each other. Nothing is changed there. What opens a door never leaves: a name that sounds like a secret, an
// address or a person is left out with its value, and so is any value that looks like one.

var (
	reSecretName = regexp.MustCompile(`(?i)key|pass|token|secret|cookie|user|login|auth|credential|salt|cert|session|csrf|host|url|uri|addr|domain|e?mail|webhook|proxy|phone|chat|topic|recipient|sender|client_?id|machine|serial|uuid|guid|hash|signature|announce|tracker|account|avatar|(^|[._])ips?($|[._])|interface|listen_port|network_name|(^|\.)id$|random|publicport|^server_?id|friendly_?name`)
	reSecretText = regexp.MustCompile(`(?i)://|@|\b\d{1,3}(\.\d{1,3}){3}\b|[0-9a-f]{16,}|[a-z0-9_-]{28,}|\b[a-z0-9-]+\.(com|net|org|me|io|ca|fr|tv|cc|to|local|lan|home)\b`)
	reDull       = regexp.MustCompile(`(?i)(^|\.)(infolink|links?|implementationname|configcontract|order|helptext|label|type|advanced|privacy|issimplified|hidden|selectoptions.*|presets|sortname|added|definitionname|capabilities.*|isfloat|message|providermessage.*|images.*|poster.*|unmappedfolders.*|description)$`)
)

type inventory struct {
	lines []string
	left  int // values not written because they could open a door
}

func (v *inventory) put(name string, x any) {
	if reDull.MatchString(name) {
		return
	}
	if reSecretName.MatchString(name) {
		if x != nil && x != "" && x != false {
			v.left++
		}
		return
	}
	switch t := x.(type) {
	case nil:
	case bool:
		v.lines = append(v.lines, fmt.Sprintf("%s = %v", name, t))
	case float64:
		v.lines = append(v.lines, name+" = "+strconv.FormatFloat(t, 'f', -1, 64))
	case string:
		t = strings.Join(strings.Fields(t), " ")
		switch {
		case t == "":
		case len(t) > 160 || reSecretText.MatchString(t):
			v.left++
		default:
			v.lines = append(v.lines, name+" = "+t)
		}
	case map[string]any:
		var ks []string
		for k := range t {
			ks = append(ks, k)
		}
		sort.Strings(ks)
		for _, k := range ks {
			v.put(join(name, k), t[k])
		}
	case []any:
		v.list(name, t)
	}
}

func join(a, b string) string {
	if a == "" {
		return b
	}
	return a + "." + b
}

// list writes a list: on one line when it holds words or numbers, else each thing under its name.
func (v *inventory) list(name string, l []any) {
	var words []string
	for i, x := range l {
		m, ok := x.(map[string]any)
		if !ok {
			if _, deep := x.([]any); !deep {
				if s := fmt.Sprint(x); x != nil && s != "" && len(s) <= 60 && !reSecretText.MatchString(s) {
					words = append(words, s)
				} else if x != nil && s != "" {
					v.left++
				}
			}
			continue
		}
		if n, ok := m["name"].(string); ok && len(m) <= 14 { // the "fields" of Radarr and the like: {name, value, privacy}
			if val, has := m["value"]; has || m["privacy"] != nil {
				if p, _ := m["privacy"].(string); p != "" && p != "normal" {
					v.left++
				} else {
					v.put(join(name, n), val)
				}
				continue
			}
		}
		label := fmt.Sprint(i + 1)
		for _, k := range []string{"name", "Name", "title", "appName", "path"} {
			if s, _ := m[k].(string); s != "" && len(s) < 80 && !reSecretText.MatchString(s) {
				label = s
				break
			}
		}
		v.put(name+"["+label+"]", m)
	}
	if len(words) > 0 {
		v.lines = append(v.lines, name+" = "+short(strings.Join(words, ", "), 1500))
	}
}

// InventoryText asks each program how it is set.
func (c *Ctx) InventoryText(clean func(string) string) string {
	cfg := c.Config()
	const wait = 20 * time.Second
	type program struct {
		name  string
		pages []string
		get   func(page string) (any, error)
	}
	var all []program
	servarr := func(ask func(p string, out any) error) func(string) (any, error) {
		return func(p string) (any, error) {
			var x any
			err := ask(p, &x)
			return x, err
		}
	}
	common := []string{"config/mediamanagement", "config/naming", "config/indexer", "config/downloadclient", "config/importlist", "notification", "downloadclient", "remotepathmapping", "rootfolder",
		"qualityprofile", "qualitydefinition", "customformat", "delayprofile", "releaseprofile", "importlist", "indexer", "autotagging", "tag", "metadata", "diskspace"}
	for _, app := range []string{"radarr", "sonarr"} {
		if config.Bool(cfg, app+".enabled") && config.Str(cfg, app+".url") != "" {
			a := c.Arr(app)
			all = append(all, program{capital(app), common, servarr(func(p string, out any) error { return a.Req("GET", p, url.Values{}, nil, wait, out) })})
		}
	}
	if hasProwlarr(cfg) {
		p := c.Prowlarr()
		all = append(all, program{"Prowlarr", []string{"applications", "appprofile", "indexerproxy", "indexer", "notification", "downloadclient", "tag"},
			servarr(func(path string, out any) error { return p.Raw("GET", path, nil, nil, wait, out) })})
	}
	if usenetOn(cfg) {
		all = append(all, program{"SABnzbd", []string{"settings"}, func(string) (any, error) { m, err := c.sab().Settings(); return any(m), err }})
	}
	for _, q := range TorrentClients(cfg) {
		name := "qBittorrent"
		if q == torrentBackup {
			name += " (backup)"
		}
		all = append(all, program{name, []string{"settings"}, func(string) (any, error) { m, err := c.qbitFor(q).Settings(); return any(m), err }})
	}
	if config.Bool(cfg, "bazarr.enabled") && config.Str(cfg, "bazarr.url") != "" {
		all = append(all, program{"Bazarr", []string{"system/settings", "system/languages/profiles", "providers", "badges"}, func(p string) (any, error) {
			var x any
			err := c.bazarr().Do("GET", p, nil, nil, wait, &x)
			return x, err
		}})
	}
	if s := c.seerr(); s != nil {
		all = append(all, program{"Seerr", []string{"settings/main", "settings/radarr", "settings/sonarr", "settings/jobs", "request/count", "issue/count"}, func(p string) (any, error) {
			var x any
			err := s.Read(p, &x)
			return x, err
		}})
	}
	for _, k := range []string{"jellyfin", "emby", "plex"} {
		if u := config.Str(cfg, k+".url"); u != "" && config.Bool(cfg, k+".enabled") {
			pages := []string{"/System/Configuration", "/Library/VirtualFolders", "/ScheduledTasks", "/Plugins", "/System/Configuration/encoding"}
			if k == "plex" {
				pages = []string{"/:/prefs", "/library/sections"}
			}
			p := clients.NewPlayer(u, config.Str(cfg, k+".api_key"))
			all = append(all, program{capital(k), pages, func(page string) (any, error) {
				var x any
				err := p.Read(page, &x)
				return x, err
			}})
		}
	}
	out := make([]string, len(all))
	var wg sync.WaitGroup
	for i, p := range all {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					out[i] = fmt.Sprintf("== %s: could not be read (%v)\n", p.name, r)
				}
			}()
			var b strings.Builder
			fmt.Fprintf(&b, "== %s\n", p.name)
			for _, page := range p.pages {
				x, err := p.get(page)
				if err != nil {
					fmt.Fprintf(&b, "%s: cannot be read: %s\n", page, short(clean(err.Error()), 120))
					continue
				}
				v := &inventory{}
				v.put("", trimPage(page, x))
				fmt.Fprintf(&b, "-- %s (%d values, %d left out)\n", page, len(v.lines), v.left)
				for n, l := range v.lines {
					if n == 1200 {
						fmt.Fprintf(&b, "  (and %d more)\n", len(v.lines)-n)
						break
					}
					b.WriteString("  " + l + "\n")
				}
			}
			out[i] = b.String()
		}()
	}
	wg.Wait()
	return "HOW THE PROGRAMS ARE SET (what could open a door is left out)\n\n" + hideAddresses(clean(strings.Join(out, "\n")))
}

// trimPage keeps what says something: a profile names hundreds of formats that count for nothing, and the free room changes at each look.
func trimPage(page string, x any) any {
	l, ok := x.([]any)
	if !ok {
		if page == "/:/prefs" { // {MediaContainer:{Setting:[{id,value,default}]}}: only what was changed
			m, _ := x.(map[string]any)
			mc, _ := m["MediaContainer"].(map[string]any)
			set, _ := mc["Setting"].([]any)
			out := map[string]any{}
			for _, s := range set {
				if e, _ := s.(map[string]any); e != nil && fmt.Sprint(e["value"]) != fmt.Sprint(e["default"]) {
					out[fmt.Sprint(e["id"])] = e["value"]
				}
			}
			return out
		}
		return x
	}
	switch page {
	case "customformat":
		var names []any
		for _, f := range l {
			if m, _ := f.(map[string]any); m != nil {
				names = append(names, m["name"])
			}
		}
		return map[string]any{"names": names}
	case "qualityprofile":
		for _, p := range l {
			m, _ := p.(map[string]any)
			points := map[string]any{}
			f, _ := m["formatItems"].([]any)
			for _, i := range f {
				if e, _ := i.(map[string]any); e != nil && e["score"] != 0.0 {
					points[fmt.Sprint(e["name"])] = e["score"]
				}
			}
			delete(m, "formatItems")
			m["points"] = points
			var kept []any
			items, _ := m["items"].([]any)
			for _, i := range items {
				if e, _ := i.(map[string]any); e != nil && e["allowed"] == true {
					n := e["name"]
					if q, _ := e["quality"].(map[string]any); q != nil {
						n = q["name"]
					}
					kept = append(kept, n)
				}
			}
			delete(m, "items")
			m["allowed"] = kept
		}
	case "rootfolder", "diskspace":
		for _, p := range l {
			if m, _ := p.(map[string]any); m != nil {
				for _, k := range []string{"freeSpace", "totalSpace"} {
					if f, ok := m[k].(float64); ok {
						m[k+"TB"] = math.Round(f/1e12*2) / 2
						delete(m, k)
					}
				}
			}
		}
	case "/ScheduledTasks":
		for _, p := range l {
			if m, _ := p.(map[string]any); m != nil {
				for k := range m {
					if !slices.Contains([]string{"Name", "Triggers", "IsHidden"}, k) {
						delete(m, k)
					}
				}
			}
		}
	}
	return x
}
