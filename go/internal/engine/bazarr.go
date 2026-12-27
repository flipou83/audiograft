//go:build cgo

package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/langs"
)

// The subtitles, with Bazarr. Bazarr knows some sixty sites of subtitles; Audiograft drives it, so that every film and
// every episode has its subtitles in the languages you keep:
//
//   - the free sites that need no account and hold these languages are switched on; one that Bazarr does not know, or
//     that stays broken, is taken out again. The sites you have chosen, their accounts and their passwords are never touched;
//   - a language profile with your languages is given to what has none;
//   - the subtitles are set in time with the sound;
//   - a file that Audiograft has just made is searched at once.
//
// Nothing of what Bazarr answers about your accounts is kept or written down.

const subsKey = "subs"

// freeSites: no account, no key, and the languages they hold ("" = many).
var freeSites = []struct {
	Name  string
	Langs string
}{
	{"soustitreseu", "fr en"}, {"yifysubtitles", ""}, {"subvault", ""}, {"tvsubtitles", ""}, {"subtitlecat", ""}, {"animetosho", "en"}, {"tsukihime", "en"},
}

// accountSites need a free account or key: only proposed.
var accountSites = []struct{ Name, Label, Field string }{
	{"opensubtitlescom", "OpenSubtitles.com", "username"}, {"subdl", "SubDL", "api_key"}, {"subsource", "SubSource", "apikey"}, {"betaseries", "BetaSeries", "token"},
}

// Subs is what is known, for the page and the journal.
type Subs struct {
	Last    float64            `json:"last"`
	Version string             `json:"version"`
	Sites   []SubSite          `json:"sites"`
	Added   map[string]float64 `json:"added"`  // switched on by Audiograft
	Broken  map[string]float64 `json:"broken"` // since when
	Gone    map[string]float64 `json:"gone"`   // taken out: not tried again for a while
	Offers  []string           `json:"offers"` // sites that only need a free account
	Movies  map[string]int     `json:"movies"` // films without subtitles, by language
	Shows   map[string]int     `json:"shows"`
	Asked   map[string]float64 `json:"asked"` // files searched just after they were made
	Given   map[string]bool    `json:"given"` // films and series that have had a language profile
	Lines   []TidyLine         `json:"lines"`
	Problem string             `json:"problem"`
}

// SubSite is one site and its state.
type SubSite struct {
	Name   string `json:"key"`
	Status string `json:"status"`
	Mine   bool   `json:"mine"` // switched on by Audiograft
}

// SubsState reads it.
func (c *Ctx) SubsState() (s Subs) {
	c.DB.KVGet(subsKey, &s)
	for _, m := range []*map[string]float64{&s.Added, &s.Broken, &s.Gone, &s.Asked} {
		if *m == nil {
			*m = map[string]float64{}
		}
	}
	if s.Given == nil {
		s.Given = map[string]bool{}
	}
	return s
}

func (c *Ctx) bazarr() *clients.Bazarr {
	cfg := c.Config()
	return clients.NewBazarr(config.Str(cfg, "bazarr.url"), config.Str(cfg, "bazarr.api_key"))
}

// subLangs are the languages of the subtitles you keep, in two letters.
func subLangs(cfg config.Map) (out []string) {
	l, _ := config.At(cfg, "clean.subtitle_languages").([]any)
	for _, x := range l {
		if s := langs.Short(fmt.Sprint(x)); len(s) == 2 && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		out = []string{"fr", "en"}
	}
	return out
}

func (s *Subs) say(c *Ctx, format string, a ...any) {
	t := fmt.Sprintf(format, a...)
	c.Logf("", "%s", t)
	s.Lines = append(s.Lines, TidyLine{Now(), t})
	s.Lines = s.Lines[max(0, len(s.Lines)-60):]
}

func setSites(b *clients.Bazarr, l []string) error {
	if len(l) == 0 {
		l = []string{""} // (how Bazarr is told "none")
	}
	return b.Do("POST", "system/settings", nil, url.Values{"settings-general-enabled_providers": l}, 0, nil)
}

// subSites switches on the free sites, and takes out those of its own that do not work.
func (c *Ctx) subSites(b *clients.Bazarr, s *Subs, on []string, want []string) error {
	cfg := c.Config()
	list := slices.Clone(on)
	for name := range s.Added {
		if !slices.Contains(on, name) { // the person took it out: that is respected for good
			delete(s.Added, name)
			s.Gone[name] = Now() + 3650*86400
		}
	}
	if config.At(cfg, "bazarr.free_sites") != false {
		for _, f := range freeSites {
			if slices.Contains(list, f.Name) || Now()-s.Gone[f.Name] < 30*86400 {
				continue
			}
			if f.Langs != "" && !slices.ContainsFunc(want, func(l string) bool { return strings.Contains(f.Langs, l) }) {
				continue
			}
			list = append(list, f.Name)
		}
	}
	save := func() error { return setSites(b, list) }
	fresh := []string{}
	if len(list) > len(on) {
		if err := save(); err != nil {
			return err
		}
		fresh = slices.Clone(list[len(on):]) // (the list itself is changed below)
	}
	var st struct {
		Data []struct{ Name, Status, Retry string } `json:"data"`
	}
	if err := b.Do("GET", "providers", nil, nil, 0, &st); err != nil {
		return err
	}
	status := map[string]string{}
	for _, x := range st.Data {
		status[x.Name] = x.Status
	}
	n := len(list)
	for _, name := range fresh {
		if _, known := status[name]; !known { // this Bazarr does not have it
			list = slices.DeleteFunc(list, func(x string) bool { return x == name })
			s.Gone[name] = Now()
			continue
		}
		s.Added[name] = Now()
		s.say(c, "Bazarr: %s switched on (free, no account)", name)
	}
	for name := range s.Added {
		v, there := status[name]
		switch {
		case !there:
			delete(s.Added, name)
		case v == "" || strings.EqualFold(v, "good"):
			delete(s.Broken, name)
		case s.Broken[name] == 0:
			s.Broken[name] = Now()
		case Now()-s.Broken[name] > 5*86400:
			list = slices.DeleteFunc(list, func(x string) bool { return x == name })
			delete(s.Broken, name)
			delete(s.Added, name)
			s.Gone[name] = Now()
			s.say(c, "Bazarr: %s has not worked for five days (%s): switched off", name, short(v, 80))
		}
	}
	if len(list) != n {
		if err := save(); err != nil {
			return err
		}
	}
	s.Sites = s.Sites[:0]
	for _, name := range list {
		_, mine := s.Added[name]
		s.Sites = append(s.Sites, SubSite{name, or(status[name], "Good"), mine})
	}
	return nil
}

// subProfile finds the language profile that asks for all these languages, or creates it.
func (c *Ctx) subProfile(b *clients.Bazarr, s *Subs, want []string) (int, error) {
	var l []map[string]any
	if err := b.Do("GET", "system/languages/profiles", nil, nil, 0, &l); err != nil {
		return 0, err
	}
	if len(l) == 0 { // none at all, or an answer that is not one? A film that already has one tells
		var m struct {
			Data []map[string]any `json:"data"`
		}
		if err := b.Do("GET", "movies", nil, nil, 300*time.Second, &m); err != nil {
			return 0, err
		}
		if slices.ContainsFunc(m.Data, func(x map[string]any) bool { return x["profileId"] != nil }) {
			return 0, errors.New("Bazarr did not give its language profiles")
		}
	}
	top := 0
	for _, p := range l {
		top = max(top, jint(p, "profileId"))
		all, _ := p["items"].([]any)
		asks := func(w string) bool { // the forced ones only (the signs, a foreign sentence) are not the subtitles of a language
			return slices.ContainsFunc(all, func(x any) bool { i, _ := x.(map[string]any); return i["language"] == w && i["forced"] != "True" })
		}
		if !slices.ContainsFunc(want, func(w string) bool { return !asks(w) }) {
			if !c.signsOn() || !strings.HasPrefix(jstr(p, "name"), "Audiograft ") || slices.ContainsFunc(all, func(x any) bool { i, _ := x.(map[string]any); return i["forced"] == "True" }) {
				return jint(p, "profileId"), nil // (the profiles of the person are never changed)
			}
			p["items"] = append(all, signsItems(want, len(all))...)
			if err := saveProfiles(b, l, nil); err != nil {
				return 0, err
			}
			s.say(c, "Bazarr: the lines in another language are now looked for too")
			return jint(p, "profileId"), nil
		}
	}
	if slices.ContainsFunc(l, func(p map[string]any) bool { return p["groups"] != nil }) {
		return 0, errors.New("no language profile of Bazarr asks for all your languages: add one there") // sending them back would simplify the others
	}
	var known []map[string]any
	if err := b.Do("GET", "system/languages", nil, nil, 0, &known); err != nil {
		return 0, err
	}
	on := slices.Clone(want)
	for _, x := range known {
		if x["enabled"] == true && !slices.Contains(on, jstr(x, "code2")) {
			on = append(on, jstr(x, "code2"))
		}
	}
	items := []any{}
	for i, w := range want {
		items = append(items, map[string]any{"id": i + 1, "language": w, "forced": "False", "hi": "False", "audio_exclude": "False", "audio_only_include": "False"})
	}
	if c.signsOn() {
		items = append(items, signsItems(want, len(items))...)
	}
	name := "Audiograft " + strings.ToUpper(strings.Join(want, "+"))
	l = append(l, map[string]any{"profileId": top + 1, "name": name, "cutoff": nil, "items": items, "mustContain": []any{}, "mustNotContain": []any{}, "originalFormat": nil, "tag": nil})
	if err := saveProfiles(b, l, on); err != nil {
		return 0, err
	}
	s.say(c, "Bazarr: a language profile was created: %s", name)
	return top + 1, nil
}

// signsItems ask for the lines a dub does not translate, in the languages the film speaks.
func signsItems(want []string, after int) (out []any) {
	for i, w := range want {
		out = append(out, map[string]any{"id": after + i + 1, "language": w, "forced": "True", "hi": "False", "audio_exclude": "False", "audio_only_include": "True"})
	}
	return out
}

func saveProfiles(b *clients.Bazarr, l []map[string]any, enabled []string) error {
	for _, p := range l { // the others are sent back as they are: Bazarr forgets those that are not in the list
		for k, v := range map[string]any{"mustContain": []any{}, "mustNotContain": []any{}, "originalFormat": nil, "tag": nil} {
			if _, ok := p[k]; !ok {
				p[k] = v
			}
		}
	}
	js, _ := json.Marshal(l)
	v := url.Values{"languages-profiles": {string(js)}}
	if enabled != nil {
		v["languages-enabled"] = enabled
	}
	return b.Do("POST", "system/settings", nil, v, 300*time.Second, nil)
}

// subAssign gives the profile to the films and series that have none, and counts what is missing.
func (c *Ctx) subAssign(b *clients.Bazarr, s *Subs, profile int) error {
	for _, kind := range [][3]string{{"movies", "radarrId", "radarrid"}, {"series", "sonarrSeriesId", "seriesid"}} {
		var l struct {
			Data []map[string]any `json:"data"`
		}
		if err := b.Do("GET", kind[0], nil, nil, 300*time.Second, &l); err != nil {
			return err
		}
		var ids, prof, keys []string
		for _, x := range l.Data {
			id := kind[0] + strconv.Itoa(jint(x, kind[1]))
			if at := jstr(x, "created_at_timestamp"); at != "" { // Bazarr forgets a film while its file is replaced, and takes it back without its profile
				delete(s.Given, id)
				id += "@" + at
			}
			if x["profileId"] != nil || s.Given[id] { // given once: one taken away since then was taken away on purpose
				s.Given[id] = true
				continue
			}
			if jint(x, kind[1]) != 0 {
				ids, prof, keys = append(ids, strconv.Itoa(jint(x, kind[1]))), append(prof, strconv.Itoa(profile)), append(keys, id)
			}
		}
		for i := 0; i < len(ids); i += 50 {
			j := min(i+50, len(ids))
			if err := b.Do("POST", kind[0], nil, url.Values{kind[2]: ids[i:j], "profileid": prof[i:j]}, 300*time.Second, nil); err != nil {
				return err
			}
			for _, id := range keys[i:j] {
				s.Given[id] = true
			}
		}
		if len(ids) > 0 {
			s.say(c, "Bazarr: %d %s had no language profile: they have one now", len(ids), kind[0])
		}
	}
	return nil
}

func (c *Ctx) subMissing(b *clients.Bazarr, kind string) (map[string]int, error) {
	var l struct {
		Data []struct {
			Missing []struct {
				Code   string `json:"code2"`
				Forced bool   `json:"forced"` // (most films have none: that is nothing missing)
			} `json:"missing_subtitles"`
		} `json:"data"`
	}
	if err := b.Do("GET", kind+"/wanted", nil, nil, 300*time.Second, &l); err != nil {
		return nil, err
	}
	out := map[string]int{}
	for _, x := range l.Data {
		seen := map[string]bool{}
		for _, m := range x.Missing {
			if !seen[m.Code] && !m.Forced {
				seen[m.Code] = true
				out[m.Code]++
			}
		}
	}
	return out, nil
}

// subsRound is the daily part.
func (w *Worker) subsRound(s *Subs) error {
	c := w.c
	b := c.bazarr()
	v, err := b.Version()
	if err != nil {
		return err
	}
	s.Version = v
	var set struct {
		General struct {
			Providers []string `json:"enabled_providers"`
		} `json:"general"`
		Sync struct {
			On bool `json:"use_subsync"`
		} `json:"subsync"`
	}
	var raw map[string]map[string]any // read, never kept: it holds the accounts
	if err := b.Do("GET", "system/settings", nil, nil, 0, &raw); err != nil {
		return err
	}
	for _, k := range []string{"general", "subsync"} {
		x, _ := json.Marshal(map[string]any{k: raw[k]})
		_ = json.Unmarshal(x, &set)
	}
	if _, there := raw["general"]["enabled_providers"].([]any); !there { // never write a list that could not be read
		return errors.New("Bazarr did not give its list of sites")
	}
	want := subLangs(c.Config())
	s.Offers = nil
	for _, a := range accountSites {
		if f, _ := raw[a.Name][a.Field].(string); f == "" && !slices.Contains(set.General.Providers, a.Name) {
			s.Offers = append(s.Offers, a.Label)
		}
	}
	if set.General.Providers, err = c.noWhisper(b, s, set.General.Providers); err != nil {
		return err
	}
	if err := c.subSites(b, s, set.General.Providers, want); err != nil {
		return err
	}
	if !set.Sync.On && config.At(c.Config(), "bazarr.sync") != false {
		if err := b.Do("POST", "system/settings", nil, url.Values{"settings-subsync-use_subsync": {"true"}}, 0, nil); err != nil {
			return err
		}
		s.say(c, "Bazarr: the subtitles are now set in time with the sound")
	}
	id, err := c.subProfile(b, s, want)
	if err != nil {
		return err
	}
	if err := c.subAssign(b, s, id); err != nil {
		return err
	}
	if s.Movies, err = c.subMissing(b, "movies"); err != nil {
		return err
	}
	s.Shows, err = c.subMissing(b, "episodes")
	return err
}

// subsAfter searches the subtitles of the files Audiograft has just made.
func (w *Worker) subsAfter(s *Subs) {
	c := w.c
	b := c.bazarr()
	n := 0
	for _, it := range c.DB.ListItems() {
		if it.Status != "done" || Now()-it.LastModified > 2*86400 || Now()-it.LastModified < 600 || s.Asked[it.Key] >= it.LastModified || n >= 10 || w.stopped() {
			continue
		}
		kind, field, id := "movies", "radarrid", it.ArrID
		if it.App == "sonarr" {
			kind, field, id = "series", "seriesid", it.SeriesID
		}
		// first the new name of the file, which Bazarr reads by itself every hour only (before the 1.5 it refuses: too bad)
		for _, action := range []string{"sync", "scan-disk", "search-missing"} {
			q := url.Values{field: {strconv.Itoa(id)}, "action": {action}}
			if err := b.Do("PATCH", kind, q, nil, 600*time.Second, nil); errors.Is(err, clients.ErrAway) && action != "search-missing" { // (a long search goes on over there)
				return
			}
		}
		s.Asked[it.Key] = Now()
		n++
	}
	for k, at := range s.Asked {
		if Now()-at > 10*86400 {
			delete(s.Asked, k)
		}
	}
}

func (w *Worker) subsLoop() {
	c := w.c
	for wait := 18 * time.Minute; ; wait = 30 * time.Minute {
		select {
		case <-w.stop:
			return
		case <-time.After(wait):
		}
		cfg := c.Config()
		if !config.Bool(cfg, "bazarr.enabled") || config.Str(cfg, "bazarr.url") == "" || w.Draining() {
			continue
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					c.Warn("", "subtitles: %v", r)
				}
			}()
			s := c.SubsState()
			if Now()-s.Last > 22*3600 {
				s.Problem = ""
				if err := w.subsRound(&s); err != nil {
					s.Problem = short(err.Error(), 200)
				} else {
					s.Last = Now()
				}
			}
			w.subsAfter(&s)
			c.DB.KVSet(subsKey, s)
		}()
	}
}

// noWhisper takes Whisper out of Bazarr if it is Audiograft that switched it on there (the 2.15 could): writing subtitles
// from the sound is too heavy for a server that already works on films. One the person set up stays.
func (c *Ctx) noWhisper(b *clients.Bazarr, s *Subs, on []string) ([]string, error) {
	const name = "whisperai"
	if s.Gone[name] == 0 {
		return on, nil
	}
	if slices.Contains(on, name) {
		on = slices.DeleteFunc(slices.Clone(on), func(x string) bool { return x == name })
		if err := setSites(b, on); err != nil {
			return nil, err
		}
	}
	delete(s.Gone, name)
	return on, nil
}

// SubsText is its part of the journal.
func (c *Ctx) SubsText() string {
	s := c.SubsState()
	if s.Last == 0 {
		return "SUBTITLES (Bazarr): " + or(s.Problem, "not connected, or not looked at yet") + "\n"
	}
	count := func(m map[string]int) string {
		var l []string
		for _, k := range slices.Sorted(maps.Keys(m)) {
			l = append(l, fmt.Sprintf("%s %d", k, m[k]))
		}
		return or(strings.Join(l, ", "), "none")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "SUBTITLES (Bazarr %s): films without: %s; episodes without: %s. %s\n", s.Version, count(s.Movies), count(s.Shows), s.Problem)
	for _, x := range s.Sites {
		fmt.Fprintf(&b, "  site %s: %s\n", x.Name, x.Status)
	}
	for _, l := range s.Lines[max(0, len(s.Lines)-12):] {
		b.WriteString("  " + l.Text + "\n")
	}
	return b.String()
}
