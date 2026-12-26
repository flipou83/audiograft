//go:build cgo

package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/langs"
)

// The care of Prowlarr's indexers, once a day. Prowlarr puts aside an indexer that fails, for longer and longer, and never
// does anything else. Audiograft does what a person would:
//
//   - tests it; when a protection against robots stops it, gives it the tag of FlareSolverr/Byparr if there is one;
//   - tries the other addresses its definition knows (these sites move all the time);
//   - one whose definition has changed is added again from the new one, with the same settings;
//   - nothing works for two weeks: a public one is deleted. One with an account is never deleted: it is only said.
//
// It also tries, a few per day, the public indexers that are not there yet, and proposes those that answer.

const (
	careIdxKey  = "indexer_care"
	deadDays    = 14
	triesPerDay = 8
)

// IndexerCare is what was done, for the page and the journal.
type IndexerCare struct {
	Last     float64             `json:"last"`
	Repaired int                 `json:"repaired"`
	Deleted  int                 `json:"deleted"`
	Failing  map[string]*sickIdx `json:"failing"`
	Offers   []IndexerOffer      `json:"offers"`
	Tested   map[string]float64  `json:"tested"` // definitions tried
	Lines    []TidyLine          `json:"lines"`
}

type sickIdx struct {
	Since float64 `json:"since"`
	Days  int     `json:"days"` // days on which every attempt failed
	Why   string  `json:"why"`
	Own   bool    `json:"own"` // it has an account: never deleted
}

// IndexerOffer is an indexer that could be added.
type IndexerOffer struct {
	Name     string `json:"name"`
	Language string `json:"language"`
	Solver   bool   `json:"solver"` // it needs FlareSolverr/Byparr
}

// IndexerCareState reads it.
func (c *Ctx) IndexerCareState() (s IndexerCare) {
	c.DB.KVGet(careIdxKey, &s)
	if s.Failing == nil {
		s.Failing = map[string]*sickIdx{}
	}
	if s.Tested == nil {
		s.Tested = map[string]float64{}
	}
	return s
}

func (c *Ctx) idxSay(s *IndexerCare, format string, a ...any) {
	t := fmt.Sprintf(format, a...)
	c.Logf("", "%s", t)
	s.Lines = append(s.Lines, TidyLine{Now(), t})
	s.Lines = s.Lines[max(0, len(s.Lines)-60):]
}

func fieldOf(x map[string]any, name string) map[string]any {
	l, _ := x["fields"].([]any)
	for _, f := range l {
		if m, ok := f.(map[string]any); ok && m["name"] == name {
			return m
		}
	}
	return nil
}

func deepCopy(m map[string]any) map[string]any {
	b, _ := json.Marshal(m)
	out := map[string]any{}
	_ = json.Unmarshal(b, &out)
	return out
}

func strs(v any) (out []string) {
	l, _ := v.([]any)
	for _, x := range l {
		if s, ok := x.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}

// prowlTest is "" when the indexer works, or what Prowlarr says.
func (c *Ctx) prowlTest(x map[string]any) string {
	err := c.Prowlarr().Raw("POST", "indexer/test", url.Values{"forceTest": {"true"}}, x, 90*time.Second, nil)
	if err != nil {
		return err.Error()
	}
	return ""
}

func withTags(x map[string]any, tags []any) map[string]any {
	y := deepCopy(x)
	have, _ := y["tags"].([]any)
	for _, t := range tags {
		if !slices.Contains(have, t) {
			have = append(have, t)
		}
	}
	y["tags"] = have
	return y
}

func blockedByRobots(why string) bool {
	return saysAny(why, "cloudflare", "ddos-guard", "captcha", "flaresolverr")
}

// solverTags are the tags that send an indexer through FlareSolverr or Byparr.
func (c *Ctx) solverTags() (out []any) {
	var l []map[string]any
	if c.Prowlarr().Raw("GET", "indexerproxy", nil, nil, 0, &l) != nil {
		return nil
	}
	for _, p := range l {
		if strings.EqualFold(jstr(p, "implementation"), "FlareSolverr") {
			t, _ := p["tags"].([]any)
			out = append(out, t...)
			if len(t) > 0 {
				return out[:1]
			}
		}
	}
	return out
}

// repair tries what a person would try; the indexer as it must be saved, and what helped (nil = nothing did).
func (c *Ctx) repair(x map[string]any, why string, solver []any) (map[string]any, string) {
	tries := []map[string]any{x}
	if blockedByRobots(why) && len(solver) > 0 {
		y := withTags(x, solver)
		if c.prowlTest(y) == "" {
			return y, "it goes through FlareSolverr/Byparr now"
		}
		tries = append(tries, y)
	}
	f := fieldOf(x, "baseUrl")
	if f == nil {
		return nil, ""
	}
	cur, _ := f["value"].(string)
	n := 0
	for _, u := range strs(x["indexerUrls"]) {
		if strings.TrimRight(u, "/") == strings.TrimRight(cur, "/") || n >= 6 {
			continue
		}
		n++
		for _, base := range tries {
			y := deepCopy(base)
			fieldOf(y, "baseUrl")["value"] = u
			if c.prowlTest(y) == "" {
				return y, "its address is now " + u
			}
		}
	}
	return nil, ""
}

// addAgain replaces an indexer whose definition has changed by a new one with the same settings.
func (c *Ctx) addIndexerAgain(x map[string]any, schema []map[string]any, solver []any) bool {
	var def map[string]any
	for _, s := range schema {
		if strings.EqualFold(jstr(s, "definitionName"), jstr(x, "definitionName")) || strings.EqualFold(jstr(s, "name"), jstr(x, "definitionName")) {
			def = s
		}
	}
	if def == nil {
		return false
	}
	y := deepCopy(def)
	for _, k := range []string{"priority", "appProfileId", "tags", "downloadClientId", "redirect"} {
		if v, ok := x[k]; ok {
			y[k] = v
		}
	}
	was, _ := x["fields"].([]any)
	for _, f := range was { // an account that cannot be copied would be lost
		m, _ := f.(map[string]any)
		v, name := fmt.Sprint(m["value"]), jstr(m, "name")
		if m["value"] == nil || v == "" || name == "baseUrl" || name == "definitionFile" || jstr(m, "type") == "info" {
			continue
		}
		if v == "********" || fieldOf(y, name) == nil && saysAny(name, "user", "pass", "cookie", "key", "token", "pid", "rss", "mail", "login", "2fa") {
			return false
		}
	}
	l, _ := y["fields"].([]any)
	for _, f := range l {
		m, _ := f.(map[string]any)
		old := fieldOf(x, jstr(m, "name"))
		if v, ok := old["value"]; ok && v != nil && !slices.Contains([]string{"baseUrl", "definitionFile"}, jstr(m, "name")) && fmt.Sprint(v) != "********" {
			m["value"] = v
		}
	}
	y["enable"] = true
	name := jstr(x, "name")
	y["name"] = name + " (new)"
	if why := c.prowlTest(y); why != "" {
		z, _ := c.repair(y, why, solver)
		if z == nil {
			return false
		}
		y = z
	}
	p := c.Prowlarr()
	var made map[string]any
	if p.Raw("POST", "indexer", url.Values{"forceSave": {"true"}}, y, 90*time.Second, &made) != nil || jint(made, "id") == 0 {
		return false
	}
	if p.Raw("DELETE", "indexer/"+strconv.Itoa(jint(x, "id")), nil, nil, 0, nil) == nil {
		made["name"] = name
		_ = p.Raw("PUT", "indexer/"+strconv.Itoa(jint(made, "id")), url.Values{"forceSave": {"true"}}, made, 90*time.Second, nil)
	}
	return true
}

// namedIn: the message of Prowlarr lists the names after ": ", between commas, up to a full stop.
func namedIn(message, name string) bool {
	return message != "" && regexp.MustCompile(`(?:^|: |, )`+regexp.QuoteMeta(name)+`(?:, |\. |\.?$|\.?\s*\n)`).MatchString(message)
}

// indexerRound looks after them; an error = Prowlarr did not answer.
func (w *Worker) indexerRound(s *IndexerCare) error {
	c := w.c
	p := c.Prowlarr()
	var all, status, health []map[string]any
	if err := p.Raw("GET", "indexer", nil, nil, 0, &all); err != nil {
		return err
	}
	if err := p.Raw("GET", "indexerstatus", nil, nil, 0, &status); err != nil {
		return err
	}
	_ = p.Raw("GET", "health", nil, nil, 0, &health)
	obsolete := ""
	for _, h := range health {
		if strings.Contains(jstr(h, "source"), "OutdatedDefinition") || saysAny(jstr(h, "message"), "obsolete") {
			obsolete += jstr(h, "message") + "\n"
		}
	}
	sick := map[int]bool{}
	for _, x := range status {
		if t := arrTime(x, "disabledTill"); t > Now() || Now()-arrTime(x, "mostRecentFailure") < 86400 {
			sick[jint(x, "indexerId")] = true
		}
	}
	var schema []map[string]any
	load := func() []map[string]any {
		if schema == nil {
			if p.Raw("GET", "indexer/schema", nil, nil, 120*time.Second, &schema) != nil {
				schema = []map[string]any{}
			}
		}
		return schema
	}
	solver := c.solverTags()
	online := 0 // at least one works: the internet and Prowlarr are fine
	type bad struct {
		x   map[string]any
		why string
	}
	var bads []bad
	present := map[string]bool{}
	for _, x := range all {
		if w.stopped() {
			return errors.New("stopped")
		}
		name := jstr(x, "name")
		if x["enable"] != true {
			continue
		}
		present[name] = true
		old := namedIn(obsolete, name)
		base, _ := fieldOf(x, "baseUrl")["value"].(string)
		if !old && !sick[jint(x, "id")] && s.Failing[name] == nil {
			if !clients.AtHome(base) { // one that runs at home proves nothing about the internet
				online++
			}
			continue
		}
		why := c.prowlTest(x)
		if why == "" && !old {
			delete(s.Failing, name)
			if !clients.AtHome(base) {
				online++
			}
			continue
		}
		if old {
			if c.addIndexerAgain(x, load(), solver) {
				s.Repaired++
				delete(s.Failing, name)
				c.idxSay(s, "Prowlarr: %s was out of date: added again from its new definition", name)
				continue
			}
			why = or(why, "its definition no longer exists")
		}
		bads = append(bads, bad{x, why})
	}
	for _, b := range bads {
		if online == 0 && len(all) > 1 {
			break // none answers (or only those at home): the internet of Prowlarr, or its VPN, is cut
		}
		name := jstr(b.x, "name")
		if y, what := c.repair(b.x, b.why, solver); y != nil {
			if err := p.Raw("PUT", "indexer/"+strconv.Itoa(jint(y, "id")), url.Values{"forceSave": {"true"}}, y, 90*time.Second, nil); err == nil {
				s.Repaired++
				delete(s.Failing, name)
				c.idxSay(s, "Prowlarr: %s works again: %s", name, what)
				continue
			}
		}
		f := s.Failing[name]
		if f == nil {
			f = &sickIdx{Since: Now()}
			s.Failing[name] = f
		}
		f.Days, f.Why, f.Own = f.Days+1, short(b.why, 200), jstr(b.x, "privacy") != "public"
		if f.Own || f.Days < deadDays || len(bads) > online || config.At(c.Config(), "prowlarr.delete_dead") == false {
			continue
		}
		if p.Raw("DELETE", "indexer/"+strconv.Itoa(jint(b.x, "id")), nil, nil, 0, nil) == nil {
			s.Deleted++
			delete(s.Failing, name)
			s.Tested[jstr(b.x, "definitionName")] = Now()
			c.idxSay(s, "Prowlarr: %s has not worked for %d days, whatever was tried: deleted", name, f.Days)
		}
	}
	for n := range s.Failing {
		if !present[n] {
			delete(s.Failing, n)
		}
	}
	if config.At(c.Config(), "prowlarr.offers") != false && online > 0 {
		w.offerIndexers(s, all, load(), solver)
	}
	return nil
}

func (w *Worker) stopped() bool {
	select {
	case <-w.stop:
		return true
	default:
		return w.Draining()
	}
}

// offerIndexers tries a few public indexers that are not in Prowlarr yet.
func (w *Worker) offerIndexers(s *IndexerCare, all, schema []map[string]any, solver []any) {
	c := w.c
	have := map[string]bool{}
	for _, x := range all {
		have[strings.ToLower(jstr(x, "definitionName"))] = true
	}
	s.Offers = slices.DeleteFunc(s.Offers, func(o IndexerOffer) bool { return have[strings.ToLower(o.Name)] })
	wanted := []string{"en", "fr"}
	for _, l := range c.EffectivePrefs(Item{}).Audio.Languages {
		wanted = append(wanted, langs.Short(l))
	}
	var can []map[string]any
	for _, x := range schema {
		n := jstr(x, "definitionName")
		lang, _, _ := strings.Cut(jstr(x, "language"), "-")
		if jstr(x, "privacy") != "public" || jstr(x, "protocol") != "torrent" || n == "" || have[strings.ToLower(n)] || !slices.Contains(wanted, lang) || !filmsOrSeries(x) {
			continue
		}
		if Now()-s.Tested[n] < 30*86400 {
			continue
		}
		can = append(can, x)
	}
	sort.SliceStable(can, func(i, j int) bool {
		return s.Tested[jstr(can[i], "definitionName")] < s.Tested[jstr(can[j], "definitionName")]
	})
	for i, x := range can {
		if i >= triesPerDay || w.stopped() {
			break
		}
		n := jstr(x, "definitionName")
		s.Tested[n] = Now()
		s.Offers = slices.DeleteFunc(s.Offers, func(o IndexerOffer) bool { return o.Name == n })
		if _, needs, ok := c.readyIndexer(x, solver); ok {
			s.Offers = append(s.Offers, IndexerOffer{n, jstr(x, "language"), needs})
		}
	}
}

func filmsOrSeries(x map[string]any) bool {
	caps, _ := x["capabilities"].(map[string]any)
	l, _ := caps["categories"].([]any)
	for _, k := range l {
		if m, ok := k.(map[string]any); ok && (jint(m, "id")/1000 == 2 || jint(m, "id")/1000 == 5) {
			return true
		}
	}
	return false
}

// readyIndexer prepares a definition to be added, and tests it.
func (c *Ctx) readyIndexer(def map[string]any, solver []any) (x map[string]any, needsSolver, ok bool) {
	x = deepCopy(def)
	x["enable"], x["priority"], x["appProfileId"] = true, 35, c.rssProfile()
	x["name"] = jstr(def, "definitionName")
	why := c.prowlTest(x)
	if why == "" {
		return x, false, true
	}
	if blockedByRobots(why) && len(solver) > 0 {
		if y := withTags(x, solver); c.prowlTest(y) == "" {
			return y, true, true
		}
	}
	return nil, false, false
}

// rssProfile is the first profile of Prowlarr that lets an indexer be read all the time and searched.
func (c *Ctx) rssProfile() int {
	var l []map[string]any
	if c.Prowlarr().Raw("GET", "appprofile", nil, nil, 0, &l) != nil || len(l) == 0 {
		return 1
	}
	for _, p := range l {
		if p["enableRss"] != false && p["enableAutomaticSearch"] != false && p["enableInteractiveSearch"] != false {
			return jint(p, "id")
		}
	}
	return jint(l[0], "id")
}

// AddIndexer adds one of the proposals to Prowlarr (asked by the person).
func (c *Ctx) AddIndexer(name string) error {
	s := c.IndexerCareState()
	if !slices.ContainsFunc(s.Offers, func(o IndexerOffer) bool { return o.Name == name }) {
		return errors.New("this indexer is not proposed")
	}
	p := c.Prowlarr()
	var schema []map[string]any
	if err := p.Raw("GET", "indexer/schema", nil, nil, 120*time.Second, &schema); err != nil {
		return err
	}
	for _, d := range schema {
		if jstr(d, "definitionName") != name {
			continue
		}
		x, _, ok := c.readyIndexer(d, c.solverTags())
		if !ok {
			return errors.New("it no longer answers")
		}
		if err := p.Raw("POST", "indexer", url.Values{"forceSave": {"true"}}, x, 90*time.Second, nil); err != nil {
			return err
		}
		s.Offers = slices.DeleteFunc(s.Offers, func(o IndexerOffer) bool { return o.Name == name })
		c.idxSay(&s, "Prowlarr: %s added", name)
		c.DB.KVSet(careIdxKey, s)
		return nil
	}
	return errors.New("this indexer is not proposed")
}

func (w *Worker) indexerLoop() {
	c := w.c
	for wait := 25 * time.Minute; ; wait = time.Hour {
		select {
		case <-w.stop:
			return
		case <-time.After(wait):
		}
		cfg := c.Config()
		s := c.IndexerCareState()
		if config.At(cfg, "prowlarr.care") == false || !config.Bool(cfg, "prowlarr.enabled") || config.Str(cfg, "prowlarr.url") == "" || w.Draining() || Now()-s.Last < 22*3600 {
			continue
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					c.Warn("", "care of the indexers: %v", r)
				}
			}()
			if w.indexerRound(&s) == nil {
				s.Last = Now()
			}
			c.DB.KVSet(careIdxKey, s)
		}()
	}
}

// IndexerCareText is its part of the journal.
func (c *Ctx) IndexerCareText() string {
	s := c.IndexerCareState()
	if s.Last == 0 {
		return "CARE OF THE INDEXERS: nothing done yet\n"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "CARE OF THE INDEXERS: %d repaired, %d deleted since the beginning; %d failing now; %d proposed out of %d tried\n", s.Repaired, s.Deleted, len(s.Failing), len(s.Offers), len(s.Tested))
	for _, n := range slices.Sorted(maps.Keys(s.Failing)) {
		fmt.Fprintf(&b, "  %s: failing for %d days: %s\n", n, s.Failing[n].Days, s.Failing[n].Why)
	}
	for _, o := range s.Offers {
		fmt.Fprintf(&b, "  proposed: %s (%s)\n", o.Name, o.Language)
	}
	for _, l := range s.Lines[max(0, len(s.Lines)-20):] {
		b.WriteString("  " + l.Text + "\n")
	}
	return b.String()
}
