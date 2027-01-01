// Package config holds the settings file (settings.json). It reads and writes the very same file as the Python
// version, so switching from one to the other keeps every setting. The defaults are embedded (defaults.json, dumped
// from the Python DEFAULTS by testdata/gen_golden_config.py) and a value you never set keeps its default.
package config

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
)

//go:embed defaults.json
var defaultsJSON []byte

// Mask replaces passwords and API keys when settings are sent to the browser.
const Mask = "********"

// Secrets are the (section, key) pairs that are masked.
var Secrets = [][2]string{{"prowlarr", "api_key"}, {"sabnzbd", "api_key"}, {"sabnzbd", "password"}, {"radarr", "api_key"}, {"sonarr", "api_key"},
	{"qbittorrent", "password"}, {"qbittorrent2", "password"}, {"auth", "password"}, {"usenet", "password"}, {"bazarr", "api_key"}, {"player", "api_key"}, {"jellyfin", "api_key"}, {"emby", "api_key"}, {"plex", "api_key"}, {"seerr", "api_key"},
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

	unreadable error // the file is there but could not be read: it must never be replaced
}

// Open loads the settings file (defaults when missing or unreadable).
func Open(path string) *Settings {
	if path == "" {
		path = filepath.Join(Dir(), "settings.json")
	}
	s := &Settings{Path: path, data: Defaults()}
	section(s.data, "after")["protect"] = "auto"               // a new installation protects from the start (see migrate, step 8)
	section(s.data, "search")["_defaults_v"] = defaultsVersion // nothing to upgrade: the first choices are never undone at the next start
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) { // there, but unreadable (a disk error, wrong rights): saving would erase it
		s.unreadable = err
		log.Printf("the settings file exists but cannot be read (%v): nothing is started and nothing is saved over it", err)
	}
	if err == nil {
		var saved Map
		if err := json.Unmarshal(b, &saved); err != nil { // never lose what was typed: the next save would replace the damaged file
			_ = os.WriteFile(path+".damaged", b, 0o600)
			var from string
			if from, saved = latestCopy(filepath.Dir(path)); saved == nil {
				log.Printf("settings file unreadable (%v): kept aside as %s.damaged, starting with the defaults", err, path)
				return s
			}
			log.Printf("settings file unreadable (%v): kept aside as %s.damaged, starting with the latest copy, %s", err, path, from)
		}
		keepOn(saved)
		s.data = merge(Defaults(), saved)
		if old, _ := saved["search"].(Map); old["_defaults_v"] == nil {
			delete(section(s.data, "search"), "_defaults_v") // written by a very old version
		}
		migrate(s.data)
	}
	return s
}

// Automations are what Audiograft does by itself besides improving films, in the other programs or to the downloads. A new
// installation starts with all of them off: the person says which ones are wanted. They were on for everybody until 2.27.
var Automations = []string{"queue.on", "queue.too_heavy", "seek.on", "search.news", "download.pause_torrents", "prowlarr.care", "prowlarr.offers", "prowlarr.add", "prowlarr.delete_dead",
	"after.tag_manage", "after.track_points", "bazarr.sync", "bazarr.free_sites", "seerr.reports", "compare.on", "atlas.on",
	"clean.join", "update.auto", "chapters.library", "seek.own", "signs.library"}

// since says with which step of the defaults an automation came, when it came after the others: installations older than
// that get it switched on, a new one starts without.
var since = map[string]float64{"chapters.library": 15, "seek.own": 16, "signs.library": 17, "prowlarr.add": 18}

// keepOn writes down, for an installation older than the choice, what was on without being said.
func keepOn(saved Map) {
	search, _ := saved["search"].(Map)
	v := num(search["_defaults_v"])
	if v >= defaultsVersion {
		return
	}
	// the care of the indexers was kept under the name of the list of indexers asked without Prowlarr: with such a list, it
	// could not be changed at all
	if m, ok := saved["indexers"].(Map); ok && v < 14 {
		for _, k := range []string{"care", "offers", "delete_dead"} {
			if v, ok := m[k].(bool); ok {
				section(saved, "prowlarr")[k] = v
			}
		}
		delete(saved, "indexers")
	}
	for _, p := range Automations {
		from := 14.0
		if s, ok := since[p]; ok {
			from = s
		}
		if v < from && at(saved, p) == nil {
			sec, k, _ := strings.Cut(p, ".")
			section(saved, sec)[k] = true
		}
	}
}

// AllOn is every automation switched on.
func AllOn() Map {
	m := Map{}
	for _, p := range Automations {
		sec, k, _ := strings.Cut(p, ".")
		section(m, sec)[k] = true
	}
	return m
}

// latestCopy reads the newest settings kept with the copies of the database ("" = none).
func latestCopy(dir string) (string, Map) {
	l, _ := filepath.Glob(filepath.Join(dir, "backups", "audiograft-*.settings.json"))
	slices.Sort(l) // the date is in the name
	for _, f := range slices.Backward(l) {
		var m Map
		if b, err := os.ReadFile(f); err == nil && json.Unmarshal(b, &m) == nil && m != nil {
			return f, m
		}
	}
	return "", nil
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
	if v() < 12 { // the commentary tracks go too, as Tdarr did (asked by the owner)
		if cl := section(d, "clean"); cl["library"] == true {
			cl["commentary"] = true
		}
		if su, _ := d["surveillance"].(Map); su["enabled"] == true { // the owner's own server: he asked for it
			section(d, "after")["zero_formats"] = []any{"No Audio"}
		}
		search["_defaults_v"] = 12.0
	}
	if v() < 13 { // two formats of Sonarr punish what the owner wants (small modern pictures, French beside the original): he asked for it
		if su, _ := d["surveillance"].(Map); su["enabled"] == true {
			after := section(d, "after")
			l, _ := after["zero_formats"].([]any)
			for _, name := range []any{"x265", "Not Original Language"} {
				if !slices.Contains(l, name) {
					l = append(slices.Clone(l), name)
				}
			}
			after["zero_formats"] = l
		}
		search["_defaults_v"] = 13.0
	}
	if v() < 14 { // the automations are chosen, and off for a new installation: keepOn has written down those that were on
		search["_defaults_v"] = 14.0
	}
	if v() < 15 { // the chapters of the films that are already there
		search["_defaults_v"] = 15.0
	}
	if v() < 16 { // what Radarr and Sonarr cannot find
		search["_defaults_v"] = 16.0
	}
	if v() < 17 { // the lines a dub does not translate
		search["_defaults_v"] = 17.0
	}
	if v() < 18 { // the indexers that answer are added to Prowlarr, no longer only proposed (asked by the owner)
		search["_defaults_v"] = 18.0
	}
}

// defaultsVersion is the last step of migrate.
const defaultsVersion = 18.0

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
	for _, x := range direct(d) {
		if v, _ := x["api_key"].(string); v != "" {
			x["api_key"] = Mask
		}
	}
	for _, x := range section(d, "clients") {
		for _, k := range clientSecrets {
			if m, _ := x.(Map); str(m[k]) != "" {
				m[k] = Mask
			}
		}
	}
	return d
}

// AllSecrets are the passwords and keys of the settings.
func AllSecrets(m Map) (out []string) {
	for _, sk := range Secrets {
		out = append(out, Str(m, sk[0]+"."+sk[1]))
	}
	for _, x := range direct(m) {
		out = append(out, str(x["api_key"]))
	}
	more, _ := m["clients"].(Map)
	for _, x := range more {
		for _, k := range clientSecrets {
			c, _ := x.(Map)
			out = append(out, str(c[k]))
		}
	}
	return out
}

// clientSecrets are what is hidden in the download programs that were added ("clients").
var clientSecrets = []string{"password", "api_key"}

// clientShape is what is known of each of them.
var clientShape = Map{"kind": "", "name": "", "url": "", "username": "", "password": "", "api_key": "", "category": "", "save_path": "", "rest": false}

// keepClients leaves, of the download programs sent, only what one may have; a secret hidden on the page is the saved one.
func keepClients(nw, old Map) {
	l, _ := nw["clients"].(Map)
	was, _ := old["clients"].(Map)
	for id, v := range l {
		m, ok := v.(Map)
		if !ok || !strings.HasPrefix(id, "t_") && !strings.HasPrefix(id, "u_") || strings.Contains(id, ".") {
			delete(l, id)
			continue
		}
		before, _ := was[id].(Map)
		for k, x := range m {
			if def, known := clientShape[k]; !known || !sameKind(def, x) {
				delete(m, k)
			}
		}
		for _, k := range clientSecrets {
			if m[k] == Mask {
				m[k] = str(before[k])
			}
		}
	}
}

// Forget takes a download program out of the settings.
func (s *Settings) Forget(client string) error {
	s.mu.Lock()
	had := section(s.data, "clients")[client] != nil
	if had {
		l := clone(s.data["clients"]).(Map)
		delete(l, client)
		s.data["clients"] = l
	}
	s.mu.Unlock()
	if !had {
		return nil
	}
	return s.Update(Map{})
}

// direct are the indexers asked without Prowlarr: a list, each with its own key.
func direct(m Map) (out []Map) {
	l, _ := m["indexers"].([]any)
	for _, v := range l {
		if x, ok := v.(Map); ok {
			out = append(out, x)
		}
	}
	return out
}

// Update merges new values into the settings and saves the file. A masked value coming back from the page means "unchanged".
func (s *Settings) Update(nw Map) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unreadable != nil {
		return fmt.Errorf("the settings file cannot be read (%v): repair it, then restart Audiograft", s.unreadable)
	}
	nw = sameShape(Defaults(), s.data, nw)
	withinLimits(nw, "", s.data)
	keepClients(nw, s.data)
	merged := merge(s.data, nw)
	for _, sk := range Secrets {
		if sec, ok := merged[sk[0]].(Map); ok && sec[sk[1]] == Mask {
			old, _ := section(s.data, sk[0])[sk[1]].(string)
			sec[sk[1]] = old
		}
	}
	for _, x := range direct(merged) { // a key hidden on the page is the one saved for the same address, never for another
		if x["api_key"] == Mask {
			x["api_key"] = ""
			for _, o := range direct(s.data) {
				if o["url"] == x["url"] && x["api_key"] == "" {
					x["api_key"], _ = o["api_key"].(string)
				}
			}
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

// Or reads a number setting that may never have been set.
func Or(m Map, path string, usual float64) float64 {
	if v := at(m, path); v != nil && v != "" {
		return num(v)
	}
	return usual
}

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
				if to != from && strings.HasPrefix(to, from+"/") && (path == to || strings.HasPrefix(path, to+"/")) {
					bestLen, best = len(from), path // "/data" -> "/data/media": already translated, it must not be done twice
					continue
				}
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

// sameShape drops the values that are not of the kind of the setting they would replace (a text for a list, nothing for a
// switch), or that would turn a whole group of settings into something else: a wrong request must never erase the Radarr
// connection. known are the defaults: they say of what kind each setting is.
func sameShape(known, base, over Map) Map {
	out := Map{}
	for k, v := range over {
		def, listed := known[k]
		if listed && !sameKind(def, v) {
			continue
		}
		bv, isMap := base[k].(Map)
		if dv, ok := def.(Map); ok || (!listed && isMap) {
			if ov, ok := v.(Map); ok {
				out[k] = sameShape(dv, bv, ov)
			}
			continue
		}
		out[k] = v
	}
	return out
}

func sameKind(def, v any) bool {
	switch def.(type) {
	case Map:
		_, ok := v.(Map)
		return ok
	case string:
		_, ok := v.(string)
		return ok
	case bool:
		_, ok := v.(bool)
		return ok
	case float64: // (a number may be typed as a text, "12,5": see withinLimits)
		switch v.(type) {
		case string, float64, float32, int, int32, int64, json.Number:
			return true
		}
		return false
	case []any:
		return v != nil && reflect.TypeOf(v).Kind() == reflect.Slice
	}
	return true
}

type limits struct{ min, max float64 }

// ranges: what a number may be. A box emptied on the page, or a value that makes no sense (a copy kept 0 days is a copy
// deleted within the hour), leaves the setting as it was; a value too small or too big is brought back to the limit.
var ranges = map[string]limits{
	"chapters.looks": {0, 500}, "chapters.minutes": {1, 60},
	"after.retry_days": {0, 3650}, "after.frozen_hours": {0, 240}, "queue.searches": {0, 100}, "seek.minutes": {5, 1440}, "seek.own_after": {0, 20},
	"after.backup_days": {1, 3650}, "after.points_truehd_atmos": {0, 20000}, "after.points_dts_x": {0, 20000}, "after.points_ddp_atmos": {0, 20000}, "after.points_truehd": {0, 20000}, "after.points_dtshd_ma": {0, 20000}, "after.points_flac": {0, 20000}, "after.points_pcm": {0, 20000},
	"after.points_dtshd_hra": {0, 20000}, "after.points_ddp": {0, 20000}, "after.points_dts": {0, 20000}, "after.points_aac": {0, 20000}, "after.points_ac3": {0, 20000}, "after.points_mp3": {0, 20000}, "after.points_opus": {0, 20000}, "after.points_other_languages": {0, 100}, "queue.stalled_hours": {0.5, 240}, "queue.slow_hours": {0, 2000}, "orphans.delete_days": {0, 3650}, "recheck_days": {7, 3650}, "concurrency": {1, 8}, "prepare_workers": {1, 6}, "finalize_workers": {0, 50},
	"download.max_hours": {1, 720}, "download.stall_minutes": {10, 10080}, "download.parallel": {1, 20}, "download.torrent_start_minutes": {0, 100000},
	"download.torrent_stall_hours": {0, 8760}, "download.torrent_max_days": {0, 365}, "download.torrent_keep_free_gb": {0, 1e6}, "download.keep_free_gb": {0, 1e6}, "download.torrent_slots": {0, 500},
	"download.fetch_wait_minutes": {1, 1440}, "download.indexer_cooldown_minutes": {1, 10080}, "download.cache_max_gb": {0, 1e6},
	"checks.sync_tolerance_ms": {20, 500}, "checks.max_shift_s": {1, 600}, "checks.sync_every_min": {1, 60}, "checks.duration_tolerance_s": {2, 600},
	"search.indexer_timeout": {5, 300}, "search.news_minutes": {15, 1440}, "search.min_seeders": {0, 1000}, "search.ready_ahead": {1, 500}, "search.reuse_hours": {1, 720},
	"search.probe_top_n": {0, 50}, "search.probe_mb": {1, 500}, "search.full_scan_max": {1, 50}, "search.max_candidates": {1, 50}, "retry_days": {1, 3650}, "max_items_per_run": {0, 1e6}, "preferences.video.max_gb": {0, 10000},
	"search.prowlarr_max_results": {0, 100000}, "backup.every_hours": {0, 720}, "update.check_minutes": {10, 100000}, "surveillance.every_hours": {1, 720},
	"search.penalty_block_at": {-1e6, 1e6}, "preferences.arr_score_weight": {0, 1000}, "scan_interval_minutes": {0, 100000}, "scoring.refresh_hours": {0, 8760},
	"preferences.video.min_mbps": {0, 1000}, "preferences.video.max_mbps": {0, 1000}, "preferences.video.remux_cap.percent": {5, 100},
	"preferences.video.remux_cap.shares.2160p.hevc.min": {0, 95}, "preferences.video.remux_cap.shares.2160p.hevc.max": {5, 100}, "preferences.video.remux_cap.shares.2160p.av1.min": {0, 95}, "preferences.video.remux_cap.shares.2160p.av1.max": {5, 100}, "preferences.video.remux_cap.shares.1080p.h264.min": {0, 95}, "preferences.video.remux_cap.shares.1080p.h264.max": {5, 100}, "preferences.video.remux_cap.shares.1080p.hevc.min": {0, 95}, "preferences.video.remux_cap.shares.1080p.hevc.max": {5, 100}, "preferences.video.remux_cap.shares.1080p.av1.min": {0, 95}, "preferences.video.remux_cap.shares.1080p.av1.max": {5, 100},
}

// choices: what a setting written in words may be; another word would silently mean "none of them".
var choices = map[string][]string{
	"download.torrent_share": {"auto", "order", "share"}, "download.usenet_share": {"auto", "order", "share"},
	"mode": {"semi", "auto"}, "search.protocol_priority": {"arr", "usenet", "torrent", "usenet_only", "torrent_only"},
	"search.source": {"auto", "prowlarr", "arr"}, "search.grab_via": {"direct", "auto", "prowlarr"}, "search.probe_mode": {"none", "header", "full"},
	"preferences.video.kbps_pick": {"highest", "lowest", "middle"}, "preferences.audio.first": {"codec", "channels"}, "preferences.video.damaged_min": {"2160p", "1080p", "720p", "480p"},
	"seek.own_min": {"1080p", "720p", "480p"}, "seek.own_languages": {"original", "wanted", "one"},
}

func withinLimits(nw Map, at string, old Map) {
	for k, v := range nw {
		p := at + k
		l, ok := ranges[p]
		if m, isMap := v.(Map); isMap && !ok {
			o, _ := old[k].(Map)
			withinLimits(m, p+".", o)
			continue
		}
		if words := choices[p]; words != nil && !slices.Contains(words, str(v)) {
			delete(nw, k)
			continue
		}
		if !ok {
			continue
		}
		if str, isText := v.(string); isText {
			f, err := strconv.ParseFloat(strings.Replace(strings.TrimSpace(str), ",", ".", 1), 64)
			if err != nil || math.IsNaN(f) {
				delete(nw, k)
				continue
			}
			v = f
		}
		if !sameKind(0.0, v) {
			delete(nw, k)
			continue
		}
		x := num(v)
		if x == 0 && l.min > 0 { // 0, or an emptied box
			delete(nw, k)
			continue
		}
		nw[k] = min(max(x, l.min), l.max)
	}
}
