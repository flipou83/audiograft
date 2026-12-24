// Package config holds the settings file (settings.json). It reads and writes the very same file as the Python
// version, so switching from one to the other keeps every setting. The defaults are embedded (defaults.json, dumped
// from the Python DEFAULTS by testdata/gen_golden_config.py) and a value you never set keeps its default.
package config

import (
	_ "embed"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

//go:embed defaults.json
var defaultsJSON []byte

// Mask replaces passwords and API keys when settings are sent to the browser.
const Mask = "********"

// Secrets are the (section, key) pairs that are masked.
var Secrets = [][2]string{{"prowlarr", "api_key"}, {"sabnzbd", "api_key"}, {"radarr", "api_key"}, {"sonarr", "api_key"},
	{"qbittorrent", "password"}, {"qbittorrent2", "password"}, {"auth", "password"},
	{"surveillance", "token"}}

// Dir is the folder holding settings, database and tools (/config in Docker).
func Dir() string {
	d := os.Getenv("AUDIOGRAFT_CONFIG_DIR")
	if d == "" {
		d = "/config"
	}
	if tryDir(d) {
		return d
	}
	abs, _ := filepath.Abs("./config")
	_ = os.MkdirAll(abs, 0o755)
	return abs
}

func tryDir(d string) bool {
	if os.MkdirAll(d, 0o755) != nil {
		return false
	}
	f, err := os.CreateTemp(d, ".w")
	if err != nil {
		return false
	}
	f.Close()
	os.Remove(f.Name())
	return true
}

// Map is a settings tree.
type Map = map[string]any

func clone(v any) any {
	switch x := v.(type) {
	case Map:
		o := make(Map, len(x))
		for k, e := range x {
			o[k] = clone(e)
		}
		return o
	case []any:
		o := make([]any, len(x))
		for i, e := range x {
			o[i] = clone(e)
		}
		return o
	}
	return v
}

// merge overlays `over` on `base`: values you saved replace the defaults, anything never set keeps its default.
func merge(base, over Map) Map {
	out := clone(base).(Map)
	for k, v := range over {
		if ov, ok := v.(Map); ok {
			if bv, ok := out[k].(Map); ok {
				out[k] = merge(bv, ov)
				continue
			}
		}
		out[k] = clone(v)
	}
	return out
}

// Defaults returns a fresh copy of the default settings.
func Defaults() Map {
	var m Map
	if err := json.Unmarshal(defaultsJSON, &m); err != nil {
		panic("config: bad embedded defaults: " + err.Error())
	}
	return m
}

// Settings is the settings file: loaded once, saved atomically, upgraded when a new version changes defaults.
type Settings struct {
	Path string
	mu   sync.RWMutex
	data Map
}

// Open loads the settings file (defaults when missing or unreadable).
func Open(path string) *Settings {
	if path == "" {
		path = filepath.Join(Dir(), "settings.json")
	}
	s := &Settings{Path: path, data: Defaults()}
	section(s.data, "after")["protect"] = "auto"               // a new installation protects from the start (see migrate, step 8)
	section(s.data, "search")["_defaults_v"] = defaultsVersion // nothing to upgrade: the first choices are never undone at the next start
	if b, err := os.ReadFile(path); err == nil {
		var saved Map
		if err := json.Unmarshal(b, &saved); err == nil {
			s.data = merge(Defaults(), saved)
			if old, _ := saved["search"].(Map); old["_defaults_v"] == nil {
				delete(section(s.data, "search"), "_defaults_v") // written by a very old version
			}
			migrate(s.data)
		} else { // never lose what was typed: the next save would replace the damaged file with the defaults
			log.Printf("settings file unreadable (%v): kept aside as %s.damaged, starting with the defaults", err, path)
			_ = os.WriteFile(path+".damaged", b, 0o600)
		}
	}
	return s
}

func section(m Map, k string) Map {
	if s, ok := m[k].(Map); ok {
		return s
	}
	s := Map{}
	m[k] = s
	return s
}

func num(v any) float64 {
	// a value just set by the program is a Go int; one read from the file is a float64: both are numbers
	switch x := v.(type) {
	case float64:
		return x
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case int32:
		return float64(x)
	case float32:
		return float64(x)
	case json.Number:
		f, _ := x.Float64()
		return f
	}
	return 0
}

// migrate upgrades settings written by older versions (same steps as the Python version).
func migrate(d Map) {
	search := section(d, "search")
	v := func() float64 { return num(search["_defaults_v"]) }
	if v() < 2 { // release names are the default way to judge versions
		search["probe_mode"], search["_defaults_v"] = "none", 2.0
	}
	if v() < 3 { // searching one file after the other is on by default
		d["auto_search"], search["_defaults_v"] = true, 3.0
	}
	if v() < 4 { // results read per search 150 -> 1000
		if num(search["prowlarr_max_results"]) == 150 {
			search["prowlarr_max_results"] = 1000.0
		}
		search["_defaults_v"] = 4.0
	}
	if v() < 5 { // downloads go straight to the client, own category
		search["grab_via"], search["_defaults_v"] = "direct", 5.0
	}
	if v() < 6 { // the Radarr/Sonarr score is no longer Audiograft's business
		p := section(d, "preferences")
		p["optimize_arr_score"], p["arr_score_weight"] = false, 0.0
		section(d, "after")["require_score_not_lower"] = false
		section(d, "after")["protect"] = "never"
		search["respect_profile_min_score"], search["_defaults_v"] = false, 6.0
	}
	if v() < 7 { // audio = tick boxes per language
		a := section(section(d, "preferences"), "audio")
		kinds := Map{}
		if ls, ok := a["languages"].([]any); ok {
			for _, l := range ls {
				if name, ok := l.(string); ok {
					kinds[name] = []any{"lossless_spatial", "lossless", "lossy_spatial"}
				}
			}
		}
		a["kinds"], a["requirements"], a["pair_lossless"] = kinds, []any{}, false
		search["_defaults_v"] = 7.0
	}
	if v() < 8 { // protect the files Audiograft builds from an automatic replacement by Radarr/Sonarr (only when needed)
		section(d, "after")["protect"], search["_defaults_v"] = "auto", 8.0
	}
	if v() < 9 { // torrents have their own line now: they may be waited for longer (only the old defaults are changed)
		dl := section(d, "download")
		if num(dl["torrent_start_minutes"]) == 5 {
			dl["torrent_start_minutes"] = 15.0
		}
		delete(dl, "torrent_max_minutes") // "must finish within N minutes" is replaced by torrent_max_days
		search["_defaults_v"] = 9.0
	}
	if v() < 10 { // integrity and cleaning arrive: on for those who already use the program
		in, cl := section(d, "integrity"), section(d, "clean")
		in["new"], in["library"], in["known_good"] = true, true, true    // known_good: see careBaseline
		cl["subtitles"], cl["posters"], cl["library"] = true, true, true // not the commentaries: nobody asked for it
		search["_defaults_v"] = 10.0
	}
	if v() < 11 { // the best gain first, and finished files looked at again every 3 months (only the old defaults change)
		if d["search_order"] == "worst_video" {
			d["search_order"] = "worth"
		}
		if num(d["recheck_days"]) == 30 {
			d["recheck_days"] = 90.0
		}
		search["_defaults_v"] = 11.0
	}
}

// defaultsVersion is the last step of migrate.
const defaultsVersion = 11.0

// Get returns a private copy of the settings (changing it does not change the real ones).
func (s *Settings) Get() Map {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return clone(s.data).(Map)
}

// Masked is a copy with passwords and API keys replaced by a placeholder (what the browser receives).
func (s *Settings) Masked() Map {
	d := s.Get()
	for _, sk := range Secrets {
		if sec, ok := d[sk[0]].(Map); ok {
			if v, _ := sec[sk[1]].(string); v != "" {
				sec[sk[1]] = Mask
			}
		}
	}
	return d
}

// Update merges new values into the settings and saves the file. A masked value coming back from the page means "unchanged".
func (s *Settings) Update(nw Map) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	merged := merge(s.data, sameShape(s.data, nw))
	for _, sk := range Secrets {
		if sec, ok := merged[sk[0]].(Map); ok && sec[sk[1]] == Mask {
			old, _ := section(s.data, sk[0])[sk[1]].(string)
			sec[sk[1]] = old
		}
	}
	b, err := json.MarshalIndent(merged, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.Path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.Path); err != nil {
		return err
	}
	s.data = merged
	return nil
}

// ---------------------------------------------------------------- typed reading of "a.b.c" paths
func at(m Map, path string) any {
	var cur any = m
	for _, k := range strings.Split(path, ".") {
		mm, ok := cur.(Map)
		if !ok {
			return nil
		}
		cur = mm[k]
	}
	return cur
}

// At reads any setting ("a.b.c"), or nil.
func At(m Map, path string) any { return at(m, path) }

// Bool reads a boolean setting ("search.avoid_fake_4k").
func Bool(m Map, path string) bool { b, _ := at(m, path).(bool); return b }

// Int reads a number setting as an int.
func Int(m Map, path string) int { return int(num(at(m, path))) }

// Float reads a number setting.
func Float(m Map, path string) float64 { return num(at(m, path)) }

// Str reads a text setting.
func Str(m Map, path string) string { s, _ := at(m, path).(string); return s }

// Itoa is a small helper for building keys.
func Itoa(n int) string { return strconv.Itoa(n) }

// MapPath translates a path using rules [{"from","to"}] (the longest prefix wins).
func MapPath(path string, maps []any) string {
	if path == "" {
		return path
	}
	bestLen, best := -1, ""
	for _, r := range maps {
		rm, _ := r.(Map)
		from := strings.TrimRight(str(rm["from"]), `/\`)
		to := strings.TrimRight(str(rm["to"]), "/")
		if from == "" {
			continue
		}
		if path == from || strings.HasPrefix(path, from+"/") || strings.HasPrefix(path, from+`\`) {
			if len(from) > bestLen {
				bestLen = len(from)
				best = to + strings.ReplaceAll(path[len(from):], `\`, "/")
			}
		}
	}
	if bestLen >= 0 {
		return best
	}
	return path
}

func str(v any) string { s, _ := v.(string); return s }

// sameShape drops the values that would turn a whole group of settings (a map) into something else: a wrong request
// must never erase a section, for example the Radarr connection.
func sameShape(base, over Map) Map {
	out := Map{}
	for k, v := range over {
		if bv, isMap := base[k].(Map); isMap {
			ov, ok := v.(Map)
			if !ok {
				continue
			}
			out[k] = sameShape(bv, ov)
			continue
		}
		out[k] = v
	}
	return out
}
