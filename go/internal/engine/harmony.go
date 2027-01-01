//go:build cgo

package engine

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/flipou83/audiograft/internal/arr"
	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
)

// Getting along with the connected programs: the settings of Radarr, Sonarr and Prowlarr that work against Audiograft, or
// that could help it. Each change is proposed and waits for a yes. What was there before is kept, so that it can be put
// back. A change that another program undoes is never forced: an alert says so.

// Accord is one proposal, as the page shows it.
type Accord struct {
	ID    string   `json:"id"`
	State string   `json:"state"` // todo, done, undone (it was done, and another program changed it back)
	Title string   `json:"title"`
	Why   string   `json:"why"`
	Lines []string `json:"lines,omitempty"` // what it is about: the profiles, the lists, the indexers
	No    bool     `json:"no,omitempty"`    // the person does not want it
	Back  bool     `json:"back,omitempty"`  // it can be put back as it was
	Extra bool     `json:"extra,omitempty"` // a present, nothing is wrong without it: nobody is called about it
}

// accordNote is what is kept about one.
type accordNote struct {
	Was    bool           `json:"was"` // it was in place at the last look
	Agreed bool           `json:"agreed"`
	No     bool           `json:"no"`
	Before map[string]int `json:"before,omitempty"` // number of the profile, client or indexer -> what it was
	Old    string         `json:"old,omitempty"`
}

const accordKey = "accord|"

func (c *Ctx) accordNote(id string) (n accordNote) { c.DB.KVGet(accordKey+id, &n); return n }

func (n *accordNote) keep(id, v int) {
	if n.Before == nil {
		n.Before = map[string]int{}
	}
	if k := strconv.Itoa(id); n.Before[k] == 0 {
		n.Before[k] = v
	}
}

var accordMu sync.Mutex // one look or one change at a time

const accordWait = 30 * time.Second

func (c *Ctx) arrOn(app string) bool {
	return config.Bool(c.Config(), app+".enabled") && config.Str(c.Config(), app+".url") != ""
}

// settle works out the state from what is seen now, and remembers it.
func (c *Ctx) settle(a *Accord, there bool) {
	n := c.accordNote(a.ID)
	switch {
	case there:
		a.State = "done"
		if !n.Was || n.No {
			n.Was, n.No = true, false
			c.DB.KVSet(accordKey+a.ID, n)
		}
	case n.Was:
		a.State = "undone"
	default:
		a.State = "todo"
	}
	a.No, a.Back = n.No, there && (len(n.Before) > 0 || n.Agreed)
}

// Harmony looks at the programs. A program that does not answer is left out (the advice already says so).
func (c *Ctx) Harmony() (out []Accord) {
	accordMu.Lock()
	defer accordMu.Unlock()
	return c.harmony()
}

func (c *Ctx) harmony() []Accord {
	out := []Accord{}
	for _, look := range []func(string) *Accord{c.lookUpgrades, c.lookHook, c.lookLists} {
		for _, app := range []string{"radarr", "sonarr"} {
			if c.arrOn(app) {
				if a := look(app); a != nil {
					out = append(out, *a)
				}
			}
		}
	}
	for _, a := range []*Accord{c.lookVPN(), c.lookRSS(), c.lookClassics()} {
		if a != nil {
			out = append(out, *a)
		}
	}
	return out
}

var errAccord = errors.New("unknown proposal")

// SetAccord does what was agreed (on), or puts things back as they were. from: the address the page is open at.
func (c *Ctx) SetAccord(id string, on bool, from string) (err error) {
	accordMu.Lock()
	defer accordMu.Unlock()
	kind, app, _ := strings.Cut(id, "_")
	if app != "" && (app != "radarr" && app != "sonarr" || !c.arrOn(app)) {
		return errAccord
	}
	switch kind {
	case "upgrades":
		err = c.setUpgrades(app, on)
	case "hook":
		err = c.setHook(app, on, from)
	case "lists":
		if on {
			err = c.setLists(app)
		}
	case "classics":
		err = c.setClassics(on)
	case "vpn":
		err = c.setVPN(on)
	case "rss":
		err = c.setRSS(on)
	default:
		return errAccord
	}
	if err == nil {
		c.settledNow(id)
	}
	return err
}

// RefuseAccord: the person does not want it (or, for one that was undone, leaves it so).
func (c *Ctx) RefuseAccord(id string) {
	accordMu.Lock()
	defer accordMu.Unlock()
	n := c.accordNote(id)
	n.No, n.Was, n.Before = true, false, nil
	c.DB.KVSet(accordKey+id, n)
	c.settledNow(id)
}

// settledNow takes out the alerts about it at once.
func (c *Ctx) settledNow(id string) {
	var l []Finding
	if c.DB.KVGet(counselKey, &l) {
		c.DB.KVSet(counselKey, slices.DeleteFunc(l, func(f Finding) bool { return f.ID == "advice_undone_"+id || f.ID == "advice_"+id }))
	}
}

// ------------------------------------------------------------ the replacements of Radarr and Sonarr

func (c *Ctx) upgradesOpen(app string) (profiles []map[string]any, open []string, propers map[string]any, err error) {
	a := c.Arr(app)
	if err = a.Req("GET", "qualityprofile", nil, nil, accordWait, &profiles); err != nil {
		return
	}
	for _, p := range profiles {
		if p["upgradeAllowed"] != false {
			open = append(open, fmt.Sprint(p["name"]))
		}
	}
	err = a.Req("GET", "config/mediamanagement", nil, nil, accordWait, &propers)
	return
}

// Sealed: Radarr or Sonarr replaces no file by itself any more. The points of Audiograft then have nothing to protect.
func (c *Ctx) Sealed(app string) bool {
	return c.accordNote("upgrades_"+app).Was && c.arrOn(app) && !c.unsealed(app)
}

func (c *Ctx) unsealed(app string) bool {
	var open bool
	c.DB.KVGet("unsealed|"+app, &open)
	return open
}

// stillSealed asks the program itself.
func (c *Ctx) stillSealed(app string) bool {
	if !c.accordNote("upgrades_" + app).Was {
		return false
	}
	accordMu.Lock()
	defer accordMu.Unlock()
	c.lookUpgrades(app)
	return c.Sealed(app)
}

func (c *Ctx) lookUpgrades(app string) *Accord {
	profiles, open, manage, err := c.upgradesOpen(app)
	if err != nil || len(profiles) == 0 {
		return nil
	}
	who := programNames[app]
	a := &Accord{ID: "upgrades_" + app, Title: fmt.Sprintf("%s no longer replaces your files by itself", who), Lines: open,
		Why: "It still fetches what is missing. Audiograft alone looks for better versions: the two no longer fight over the same file, and the points in the names are no longer needed."}
	if manage["downloadPropersAndRepacks"] == "preferAndUpgrade" {
		a.Lines = append(a.Lines, "Propers and Repacks")
	}
	there := len(a.Lines) == 0
	c.settle(a, there)
	c.DB.KVSet("unsealed|"+app, !there)
	return a
}

func (c *Ctx) setUpgrades(app string, on bool) error {
	id := "upgrades_" + app
	profiles, _, manage, err := c.upgradesOpen(app)
	if err != nil {
		return err
	}
	a, n := c.Arr(app), c.accordNote(id)
	for _, p := range profiles {
		pid := jint(p, "id")
		if on == (p["upgradeAllowed"] == false) || !on && n.Before[strconv.Itoa(pid)] == 0 {
			continue
		}
		p["upgradeAllowed"] = !on
		if err := a.Req("PUT", "qualityprofile/"+strconv.Itoa(pid), nil, p, accordWait, nil); err != nil {
			return err
		}
		if on {
			n.keep(pid, 1)
			c.DB.KVSet(accordKey+id, n) // (stopped in the middle: what was changed is known)
		}
	}
	const k = "downloadPropersAndRepacks"
	if v, _ := manage[k].(string); on && v == "preferAndUpgrade" || !on && n.Old != "" {
		manage[k] = "doNotPrefer"
		if !on {
			manage[k] = n.Old
		} else {
			n.Old = v
		}
		if err := a.Req("PUT", "config/mediamanagement/"+strconv.Itoa(jint(manage, "id")), nil, manage, accordWait, nil); err != nil {
			return err
		}
	}
	if !on {
		n = accordNote{No: true}
	} else {
		n.Was, n.Agreed, n.No = true, true, false
	}
	c.DB.KVSet(accordKey+id, n)
	c.DB.KVSet("unsealed|"+app, !on)
	c.mu.Lock()
	clear(c.profiles)
	c.mu.Unlock()
	if on {
		c.Logf("", "%s no longer replaces your files by itself", programNames[app])
	} else {
		c.Logf("", "%s may replace your files again, as before", programNames[app])
	}
	return nil
}

// ------------------------------------------------------------ told at once

func (c *Ctx) hookToken() string {
	var t string
	if !c.DB.KVGet("hook_token", &t) || len(t) < 32 {
		b := make([]byte, 20)
		_, _ = rand.Read(b)
		t = hex.EncodeToString(b)
		c.DB.KVSet("hook_token", t)
	}
	return t
}

// HookCalled is a call of Radarr or Sonarr: something has changed in the library.
func (c *Ctx) HookCalled(token string, body []byte) bool {
	if token != c.hookToken() {
		return false
	}
	c.hookSeen.Add(1)
	var e struct {
		Type string `json:"eventType"`
	}
	if json.Unmarshal(body, &e) == nil && e.Type != "" && e.Type != "Test" && c.Worker != nil {
		c.Worker.scanSoon.CompareAndSwap(0, time.Now().Add(45*time.Second).UnixNano()) // several files often arrive together
	}
	return true
}

func fieldValue(x map[string]any, name string) any {
	if f := fieldOf(x, name); f != nil {
		return f["value"]
	}
	return nil
}

// hookOf is the notification of Radarr/Sonarr that calls Audiograft (nil = none).
func (c *Ctx) hookOf(app string) (hook map[string]any, err error) {
	var l []map[string]any
	if err = c.Arr(app).Req("GET", "notification", nil, nil, accordWait, &l); err != nil {
		return nil, err
	}
	for _, n := range l {
		if u, _ := fieldValue(n, "url").(string); n["implementation"] == "Webhook" && strings.HasSuffix(u, "/api/hook/"+c.hookToken()) {
			return n, nil
		}
	}
	return nil, nil
}

func (c *Ctx) lookHook(app string) *Accord {
	h, err := c.hookOf(app)
	if err != nil {
		return nil
	}
	a := &Accord{ID: "hook_" + app, Title: fmt.Sprintf("%s warns Audiograft at once", programNames[app]),
		Why: "A file that arrives, changes its name or disappears is known within minutes, instead of at the next reading of the library."}
	c.settle(a, h != nil && h["onDownload"] != false)
	return a
}

// ownAddresses are those Radarr could reach Audiograft at, the most likely first.
func (c *Ctx) ownAddresses(app, from string) (out []string) {
	port := or(os.Getenv("AUDIOGRAFT_PORT"), "8201")
	add := func(u string) {
		if u != "" && !slices.Contains(out, u) {
			out = append(out, u)
		}
	}
	if u, err := url.Parse(from); err == nil && u.Host != "" && net.ParseIP(u.Hostname()) != nil {
		add("http://" + u.Host) // opened by its number: this is what the others see too
	}
	if u, err := url.Parse(config.Str(c.Config(), app+".url")); err == nil && u.Hostname() != "" {
		add("http://" + net.JoinHostPort(u.Hostname(), port))
	}
	if h, err := os.Hostname(); err == nil {
		add("http://" + net.JoinHostPort(h, port))
	}
	l, _ := net.InterfaceAddrs()
	for _, x := range l {
		if n, ok := x.(*net.IPNet); ok && n.IP.To4() != nil && !n.IP.IsLoopback() && !n.IP.IsLinkLocalUnicast() && len(out) < 6 {
			add("http://" + net.JoinHostPort(n.IP.String(), port))
		}
	}
	add(strings.TrimRight(from, "/"))
	return out
}

func (c *Ctx) setHook(app string, on bool, from string) error {
	id, a := "hook_"+app, c.Arr(app)
	h, err := c.hookOf(app)
	if err != nil {
		return err
	}
	if h != nil { // the old one is made again: its address may have changed
		if err := a.Req("DELETE", "notification/"+strconv.Itoa(jint(h, "id")), nil, nil, accordWait, nil); err != nil {
			return err
		}
	}
	if !on {
		c.DB.KVSet(accordKey+id, accordNote{No: true})
		return nil
	}
	var all []map[string]any
	if err := a.Req("GET", "notification", nil, nil, accordWait, &all); err != nil {
		return err
	}
	name := "Audiograft"
	for i := 2; slices.ContainsFunc(all, func(n map[string]any) bool { s, _ := n["name"].(string); return strings.EqualFold(s, name) }); i++ {
		name = fmt.Sprintf("Audiograft %d", i)
	}
	for _, at := range c.ownAddresses(app, from) {
		body := map[string]any{"name": name, "implementation": "Webhook", "implementationName": "Webhook", "configContract": "WebhookSettings", "tags": []any{},
			"onGrab": false, "onDownload": true, "onUpgrade": true, "onRename": true, "onHealthIssue": false,
			"fields": []any{map[string]any{"name": "url", "value": at + "/api/hook/" + c.hookToken()}, map[string]any{"name": "method", "value": 1}}}
		for _, k := range map[string][]string{"radarr": {"onMovieAdded", "onMovieDelete", "onMovieFileDelete"}, "sonarr": {"onSeriesAdd", "onSeriesDelete", "onEpisodeFileDelete"}}[app] {
			body[k] = true
		}
		seen := c.hookSeen.Load()
		var made map[string]any
		if err = a.Req("POST", "notification", nil, body, accordWait, &made); err != nil { // (it tries the address before accepting it)
			continue
		}
		if c.hookSeen.Load() == seen { // another program answered at this address
			_ = a.Req("DELETE", "notification/"+strconv.Itoa(jint(made, "id")), nil, nil, accordWait, nil)
			continue
		}
		c.DB.KVSet(accordKey+id, accordNote{Was: true, Agreed: true})
		c.Logf("", "%s warns Audiograft at once", programNames[app])
		return nil
	}
	return fmt.Errorf("%s cannot reach Audiograft: open this page by the number of your server (http://192.168...) and try again", programNames[app])
}

// ------------------------------------------------------------ the lists

// listTwins are living copies of the lists whose source is gone, in the form "Custom Lists" of Radarr reads. (The service
// that read IMDb for Radarr stopped in December 2026.)
var listTwins = map[string]string{
	"top250":  "https://mdblist.com/lists/snoak/imdb-top-250-movies/json",
	"popular": "https://mdblist.com/lists/linaspurinis/imdb-moviemeter-top-100/json",
}

type listCheck struct {
	At    float64        `json:"at"`
	N     int            `json:"n"`     // lists tried
	Fails map[string]int `json:"fails"` // number of the list -> looks in a row without an answer
	Empty []string       `json:"empty"`
}

func livingCopy(x map[string]any) string {
	if x["implementation"] != "IMDbListImport" {
		return ""
	}
	id, _ := fieldValue(x, "listId").(string)
	return listTwins[strings.ToLower(strings.TrimSpace(id))]
}

// tryLists asks the program to try all its lists, once a day (again after half an hour when one has just failed). It can
// take minutes: only the loop does it, the page reads the result.
func (c *Ctx) tryLists(app string) {
	var chk listCheck
	var lists []map[string]any
	c.DB.KVGet("listcheck|"+app, &chk)
	a := c.Arr(app)
	if a.Req("GET", "importlist", nil, nil, accordWait, &lists) != nil {
		return
	}
	pause := 86400.0
	for _, n := range chk.Fails {
		if n == 1 {
			pause = 1500
		}
	}
	if d := Now() - chk.At; len(lists) == 0 || d >= 0 && d < pause {
		return
	}
	var res []struct {
		ID    int `json:"id"`
		Fails []struct {
			Message string `json:"errorMessage"`
			Warning bool   `json:"isWarning"`
		} `json:"validationFailures"`
	}
	if err := a.Req("POST", "importlist/testall", nil, nil, 4*time.Minute, &res); err != nil {
		var e *arr.Error // one list that fails makes the whole answer an error, with the details inside
		if !errors.As(err, &e) || json.Unmarshal(e.Body, &res) != nil {
			return
		}
	}
	was := chk.Fails
	chk = listCheck{At: Now(), N: len(res), Fails: map[string]int{}}
	for _, r := range res {
		if len(r.Fails) == 0 {
			continue
		}
		k := strconv.Itoa(r.ID)
		if r.Fails[0].Warning || strings.Contains(r.Fails[0].Message, "No results") {
			for _, x := range lists {
				if jint(x, "id") == r.ID {
					chk.Empty = append(chk.Empty, fmt.Sprint(x["name"]))
				}
			}
			continue
		}
		chk.Fails[k] = was[k] + 1
	}
	c.DB.KVSet("listcheck|"+app, chk)
}

func (c *Ctx) deadLists(app string) (dead []map[string]any, chk listCheck, err error) {
	var lists []map[string]any
	c.DB.KVGet("listcheck|"+app, &chk)
	if chk.N == 0 {
		return nil, chk, nil
	}
	if err = c.Arr(app).Req("GET", "importlist", nil, nil, accordWait, &lists); err != nil {
		return nil, chk, err
	}
	var health []struct {
		Source  string `json:"source"`
		Message string `json:"message"`
	}
	_ = c.Arr(app).Req("GET", "health", nil, nil, accordWait, &health)
	said := ""
	for _, h := range health {
		if strings.HasPrefix(h.Source, "ImportListStatus") {
			_, said, _ = strings.Cut(h.Message, ": ")
		}
	}
	for _, x := range lists {
		n := chk.Fails[strconv.Itoa(jint(x, "id"))]
		if n >= 2 || n == 1 && slices.Contains(strings.Split(said, ", "), fmt.Sprint(x["name"])) {
			dead = append(dead, x)
		}
	}
	return dead, chk, nil
}

func (c *Ctx) lookLists(app string) *Accord {
	dead, chk, err := c.deadLists(app)
	if err != nil || chk.N == 0 {
		return nil
	}
	a := &Accord{ID: "lists_" + app, State: "done", Title: fmt.Sprintf("The lists of %s that no longer answer", programNames[app]), No: c.accordNote("lists_" + app).No}
	can := 0
	for _, x := range dead {
		if livingCopy(x) != "" {
			can++
			a.Lines = append(a.Lines, fmt.Sprintf("'%s' can be replaced by a living copy", x["name"]))
		} else {
			a.Lines = append(a.Lines, fmt.Sprintf("'%s' does not answer and no copy is known: take it out in Settings > Import Lists", x["name"]))
		}
	}
	for _, x := range chk.Empty {
		a.Lines = append(a.Lines, fmt.Sprintf("'%s' answers, but it is empty", x))
	}
	a.Why = fmt.Sprintf("%d lists are tried once a day.", chk.N)
	if can > 0 {
		a.State = "todo"
		a.Why = fmt.Sprintf("%d lists are tried once a day. Each copy follows the same ranking with the same choices (folder, profile, tags). It is tried first, then the dead list is taken out. No film is deleted.", chk.N)
		var m map[string]any
		if c.Arr(app).Req("GET", "config/importlist", nil, nil, accordWait, &m) == nil && m["listSyncLevel"] != nil && m["listSyncLevel"] != "disabled" && m["listSyncLevel"] != "logOnly" {
			a.Lines = append(a.Lines, fmt.Sprintf("In %s, 'Clean Library Level' acts on the films that are in none of your lists. It rests while a list is dead, and starts again after this", programNames[app]))
		}
	}
	return a
}

func (c *Ctx) setLists(app string) error {
	dead, chk, err := c.deadLists(app)
	if err != nil {
		return err
	}
	a, done := c.Arr(app), 0
	for _, x := range dead {
		twin := livingCopy(x)
		if twin == "" {
			continue
		}
		y := map[string]any{"name": fmt.Sprintf("%s (MDBList)", x["name"]), "implementation": "RadarrListImport", "configContract": "RadarrListSettings",
			"fields": []any{map[string]any{"name": "url", "value": twin}}}
		for _, k := range []string{"enabled", "enableAuto", "monitor", "rootFolderPath", "qualityProfileId", "searchOnAdd", "minimumAvailability", "tags"} {
			if v, ok := x[k]; ok {
				y[k] = v
			}
		}
		if err := a.Req("POST", "importlist", nil, y, 2*time.Minute, nil); err != nil {
			return fmt.Errorf("the copy of '%s' was refused by %s, nothing was taken out: %w", x["name"], programNames[app], err)
		}
		if err := a.Req("DELETE", "importlist/"+strconv.Itoa(jint(x, "id")), nil, nil, accordWait, nil); err != nil {
			return err
		}
		done++
		delete(chk.Fails, strconv.Itoa(jint(x, "id")))
		chk.At = 0 // all of them are tried again at the next round
		c.DB.KVSet("listcheck|"+app, chk)
		c.Logf("", "The dead list '%s' of %s was replaced by a living copy", x["name"], programNames[app])
	}
	if done == 0 {
		return errors.New("no dead list can be replaced")
	}
	c.DB.KVSet(accordKey+"lists_"+app, accordNote{Agreed: true})
	return nil
}

// ------------------------------------------------------------ the classics

// classicLists are public lists kept up to date by their author, in the form "Custom Lists" of Radarr reads.
var classicLists = []struct{ name, url string }{
	{"Classics 1960s", "https://mdblist.com/lists/snoak/popular-1960s-movies/json"},
	{"Classics 1970s", "https://mdblist.com/lists/snoak/popular-1970s-movies/json"},
	{"Classics 1980s", "https://mdblist.com/lists/snoak/top-1980s-movies/json"},
	{"Classics 1990s", "https://mdblist.com/lists/snoak/top-1990s-movies/json"},
}

const classicsID = "classics_radarr"

// readClassics: the lists of Radarr, and where each of the four is among them (nil = it is not there).
func (c *Ctx) readClassics() (all []map[string]any, there []map[string]any, err error) {
	if err = c.Arr("radarr").Req("GET", "importlist", nil, nil, accordWait, &all); err != nil {
		return
	}
	for _, w := range classicLists {
		var hit map[string]any
		for _, x := range all {
			if u, _ := fieldValue(x, "url").(string); strings.EqualFold(strings.TrimRight(u, "/"), w.url) {
				hit = x
			}
		}
		there = append(there, hit)
	}
	return
}

// usualList is the list whose folder, profile and other choices are those of most lists in use (nil = there is none).
func usualList(all []map[string]any) (best map[string]any) {
	count, most := map[string]int{}, 0
	for _, x := range all {
		if x["enabled"] == false || x["rootFolderPath"] == nil || jint(x, "qualityProfileId") == 0 {
			continue
		}
		k := fmt.Sprint(x["rootFolderPath"], x["qualityProfileId"], x["monitor"], x["minimumAvailability"], x["enableAuto"], x["searchOnAdd"])
		if count[k]++; count[k] > most {
			most, best = count[k], x
		}
	}
	return best
}

func (c *Ctx) lookClassics() *Accord {
	if !c.arrOn("radarr") {
		return nil
	}
	all, there, err := c.readClassics()
	like := usualList(all)
	if err != nil || like == nil {
		return nil
	}
	n := c.accordNote(classicsID)
	a := &Accord{ID: classicsID, State: "done", Extra: true, No: n.No, Back: len(n.Before) > 0, Title: "Lists of classic films, from the 1960s to the 1990s",
		Why: "The most popular films of each decade, about 800 in all: those you lack are added to Radarr. The lists follow the choices of most of your lists (folder, profile, search)."}
	for i, x := range there {
		if x == nil {
			a.State = "todo"
			a.Lines = append(a.Lines, classicLists[i].name)
		}
	}
	if a.State == "todo" {
		a.Lines = append(a.Lines, fmt.Sprintf("Folder: %s", like["rootFolderPath"]))
	}
	return a
}

func (c *Ctx) setClassics(on bool) error {
	all, there, err := c.readClassics()
	if err != nil {
		return err
	}
	a, n := c.Arr("radarr"), c.accordNote(classicsID)
	if !on { // only those that were added here
		for i, x := range there {
			if x != nil && n.Before[classicLists[i].url] == jint(x, "id") {
				if err := a.Req("DELETE", "importlist/"+strconv.Itoa(jint(x, "id")), nil, nil, accordWait, nil); err != nil {
					return err
				}
			}
		}
		c.DB.KVSet(accordKey+classicsID, accordNote{No: true})
		return nil
	}
	like := usualList(all)
	if like == nil {
		return errors.New("Radarr has no list whose choices could be followed")
	}
	if n.Before == nil {
		n.Before = map[string]int{}
	}
	for i, w := range classicLists {
		if there[i] != nil {
			continue
		}
		tag, _, err := c.ownTag("radarr", w.name, 0)
		if err != nil {
			return err
		}
		y := map[string]any{"name": w.name, "implementation": "RadarrListImport", "configContract": "RadarrListSettings", "tags": []any{tag},
			"fields": []any{map[string]any{"name": "url", "value": w.url}}}
		for _, k := range []string{"enabled", "enableAuto", "monitor", "rootFolderPath", "qualityProfileId", "searchOnAdd", "minimumAvailability"} {
			if v, ok := like[k]; ok {
				y[k] = v
			}
		}
		var made map[string]any
		if err := a.Req("POST", "importlist", nil, y, 2*time.Minute, &made); err != nil { // (it tries the list before accepting it)
			return fmt.Errorf("the list '%s' was refused by Radarr: %w", w.name, err)
		}
		n.Before[w.url], n.Agreed, n.No = jint(made, "id"), true, false
		c.DB.KVSet(accordKey+classicsID, n)
		c.Logf("", "The list '%s' was added to Radarr", w.name)
	}
	return nil
}

// ------------------------------------------------------------ a torrent program without its VPN

func (c *Ctx) lookVPN() *Accord {
	if len(TorrentClients(c.Config())) == 0 || !c.arrOn("radarr") && !c.arrOn("sonarr") {
		return nil
	}
	n := c.accordNote("vpn")
	a := &Accord{ID: "vpn", Title: "Set aside a torrent program that has lost its VPN", State: "todo", No: n.No, Back: n.Agreed,
		Why: "Radarr and Sonarr no longer send it downloads that would never start. It is put back by itself as soon as its connection returns."}
	if n.Agreed {
		a.State = "done"
	}
	for k := range n.Before {
		app, name := heldName(k)
		a.Lines = append(a.Lines, fmt.Sprintf("%s: '%s' is set aside", programNames[app], name))
	}
	slices.Sort(a.Lines)
	return a
}

func heldName(k string) (app, name string) {
	p := strings.SplitN(k, "|", 3)
	if len(p) < 3 {
		return "", k
	}
	return p[0], p[2]
}

// clientOf finds, among the download clients of Radarr/Sonarr, the torrent program Audiograft knows at this address.
func clientOf(l []map[string]any, kind, at string, only bool) map[string]any {
	host, port, _ := net.SplitHostPort(at)
	var byPort, all []map[string]any
	for _, x := range l {
		if !strings.EqualFold(fmt.Sprint(x["implementation"]), kind) {
			continue
		}
		all = append(all, x)
		if fmt.Sprint(fieldValue(x, "port")) != port {
			continue
		}
		if h, _ := fieldValue(x, "host").(string); strings.EqualFold(h, host) {
			return x
		}
		byPort = append(byPort, x)
	}
	if len(byPort) == 1 {
		return byPort[0]
	}
	if len(all) == 1 && only {
		return all[0]
	}
	return nil // not sure which one it is: nothing is touched
}

// guardVPN sets aside, or puts back. cut remembers those that had no connection at the last look: one look is not enough.
func (c *Ctx) guardVPN(cut map[string]bool) {
	accordMu.Lock()
	defer accordMu.Unlock()
	n := c.accordNote("vpn")
	if !n.Agreed {
		return
	}
	mine := TorrentLoaders(c.Config())
	for k, id := range n.Before { // set aside there, and taken out of Audiograft since: nobody would put it back
		app, _ := heldName(k)
		if _, key, _ := strings.Cut(k, "|"); slices.ContainsFunc(mine, func(l Loader) bool { return strings.HasPrefix(key, l.Section+"|") }) || !c.arrOn(app) {
			continue
		}
		var x map[string]any
		if a := c.Arr(app); a.Req("GET", "downloadclient/"+strconv.Itoa(id), nil, nil, accordWait, &x) == nil && c.enableClient(a, x, true) == nil {
			delete(n.Before, k)
			c.DB.KVSet(accordKey+"vpn", n)
		}
	}
	for _, l := range mine {
		q, key, at := l.ID, l.Section, hostPort(l.URL)
		same := 0
		for _, x := range mine {
			if x.Kind == l.Kind {
				same++
			}
		}
		if open, _ := knock(at); at == "" || !open {
			continue // stopped altogether: Radarr and Sonarr see it themselves
		}
		off := !c.torrentFor(q).Connected()
		if off && !cut[key] {
			cut[key] = true
			continue
		}
		if !off {
			delete(cut, key)
		}
		for _, app := range []string{"radarr", "sonarr"} {
			if c.arrOn(app) {
				c.holdClient(&n, app, key, l.Kind, at, off, same == 1)
			}
		}
	}
}

func (c *Ctx) holdClient(n *accordNote, app, key, kind, at string, off, only bool) {
	var l []map[string]any
	a := c.Arr(app)
	if a.Req("GET", "downloadclient", nil, nil, accordWait, &l) != nil {
		return
	}
	x := clientOf(l, kind, at, only)
	if x == nil {
		return
	}
	name := fmt.Sprint(x["name"])
	k := app + "|" + key + "|" + name
	_, held := n.Before[k]
	switch {
	case off && !held && x["enable"] != false:
		if n.Before == nil {
			n.Before = map[string]int{}
		}
		n.Before[k] = jint(x, "id") // (written first: a stop in the middle must not leave it off for good)
		c.DB.KVSet(accordKey+"vpn", *n)
		if err := c.enableClient(a, x, false); err != nil {
			delete(n.Before, k)
			c.DB.KVSet(accordKey+"vpn", *n)
			return
		}
		c.Logf("", "%s: '%s' has lost its connection (VPN?), it is set aside until it returns", programNames[app], name)
	case !off && held:
		if x["enable"] != true && c.enableClient(a, x, true) != nil {
			return
		}
		delete(n.Before, k)
		c.DB.KVSet(accordKey+"vpn", *n)
		c.Logf("", "%s: '%s' has its connection again, it is put back", programNames[app], name)
	}
}

func (c *Ctx) enableClient(a *arr.Client, x map[string]any, on bool) error {
	x["enable"] = on
	return a.Req("PUT", "downloadclient/"+strconv.Itoa(jint(x, "id")), url.Values{"forceSave": {"true"}}, x, accordWait, nil)
}

func (c *Ctx) setVPN(on bool) error {
	n := c.accordNote("vpn")
	if on {
		n.Agreed, n.No = true, false
		c.DB.KVSet(accordKey+"vpn", n)
		return nil
	}
	for k, id := range n.Before { // what is set aside comes back first
		app, _ := heldName(k)
		if !c.arrOn(app) {
			continue
		}
		var x map[string]any
		a := c.Arr(app)
		err := a.Req("GET", "downloadclient/"+strconv.Itoa(id), nil, nil, accordWait, &x)
		var e *arr.Error
		if errors.As(err, &e) && e.Code == 404 {
			continue // deleted since
		}
		if err == nil {
			err = c.enableClient(a, x, true)
		}
		if err != nil {
			return err
		}
	}
	c.DB.KVSet(accordKey+"vpn", accordNote{No: true})
	return nil
}

// ------------------------------------------------------------ the news of the best indexers

// quietBest are the indexers that gave the most and whose news nobody reads.
func (c *Ctx) quietBest() (l []map[string]any, err error) {
	best := c.Indexers().Best
	if len(best) == 0 {
		return nil, nil
	}
	p := c.Prowlarr()
	off, err := p.NoRSS()
	if err != nil {
		return nil, err
	}
	var all []map[string]any
	if err = p.Raw("GET", "indexer", nil, nil, accordWait, &all); err != nil {
		return nil, err
	}
	for _, x := range all {
		if x["enable"] != false && x["supportsRss"] != false && off[jint(x, "id")] && slices.Contains(best, fmt.Sprint(x["name"])) {
			l = append(l, x)
		}
	}
	return l, nil
}

func (c *Ctx) lookRSS() *Accord {
	if !hasProwlarr(c.Config()) {
		return nil
	}
	l, err := c.quietBest()
	if err != nil || len(l) == 0 && !c.accordNote("rss").Was {
		return nil
	}
	a := &Accord{ID: "rss", Title: "Read the news of your best indexers",
		Why: "These indexers gave the most to your files, but nobody reads what they announce (RSS is off in Prowlarr). A better version would be noticed within the hour. It costs a few more requests per day."}
	for _, x := range l {
		a.Lines = append(a.Lines, fmt.Sprint(x["name"]))
	}
	c.settle(a, len(l) == 0)
	return a
}

func (c *Ctx) setRSS(on bool) error {
	p, n := c.Prowlarr(), c.accordNote("rss")
	put := func(x map[string]any, profile int) error {
		x["appProfileId"] = profile
		return p.Raw("PUT", "indexer/"+strconv.Itoa(jint(x, "id")), url.Values{"forceSave": {"true"}}, x, accordWait, nil)
	}
	if on {
		l, err := c.quietBest()
		if err != nil {
			return err
		}
		to := c.rssProfile()
		for _, x := range l {
			n.keep(jint(x, "id"), jint(x, "appProfileId"))
			if err := put(x, to); err != nil {
				return err
			}
			c.DB.KVSet(accordKey+"rss", n)
			c.Logf("", "Prowlarr: the news of '%s' are now read", x["name"])
		}
		n.Was, n.Agreed, n.No = true, true, false
		c.DB.KVSet(accordKey+"rss", n)
		return nil
	}
	for id, was := range n.Before {
		var x map[string]any
		if err := p.Raw("GET", "indexer/"+id, nil, nil, accordWait, &x); err != nil {
			if errors.Is(err, clients.ErrProwlarr) && strings.Contains(err.Error(), "404") {
				continue
			}
			return err
		}
		if err := put(x, was); err != nil {
			return err
		}
	}
	c.DB.KVSet(accordKey+"rss", accordNote{No: true})
	return nil
}

// ------------------------------------------------------------ all along

// harmonyAdvice are the alerts: what was undone, and what is still proposed.
func (c *Ctx) harmonyAdvice() (out []Finding) {
	for _, app := range []string{"radarr", "sonarr"} {
		if c.arrOn(app) {
			c.tryLists(app)
		}
	}
	todo := 0
	for _, a := range c.Harmony() {
		if a.State == "undone" {
			out = append(out, Finding{ID: "advice_undone_" + a.ID, Severity: "high", Title: fmt.Sprintf("Undone by another program: %s", a.Title), Count: 1, Recent: 1, Advice: true, Examples: a.Lines,
				TryFirst: []string{"It is not put back by force. Do it again in the list below, or leave it so."}})
		} else if a.State == "todo" && !a.No && !a.Extra {
			todo++
		}
	}
	if todo > 0 {
		out = append(out, Finding{ID: "advice_harmony", Severity: "low", Title: "Your programs could get along better with Audiograft", Count: 1, Recent: 1, Advice: true, Examples: []string{fmt.Sprintf("%d proposals are waiting", todo)},
			TryFirst: []string{"They are in the list below. Nothing changes without your yes."}})
	}
	return out
}

func (w *Worker) harmonyLoop() {
	n := 0
	cut := map[string]bool{}
	for {
		select {
		case <-w.stop:
			return
		case <-time.After(5 * time.Minute):
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					w.c.Warn("", "harmony: %v", r)
				}
			}()
			w.c.guardVPN(cut)
			if n++; n%36 == 1 { // three hours
				w.c.followRules()
			}
		}()
	}
}

// HarmonyText is its part of the journal.
func (c *Ctx) HarmonyText() string {
	var b strings.Builder
	b.WriteString("GETTING ALONG WITH THE PROGRAMS:\n")
	for _, a := range c.Harmony() {
		no := ""
		if a.No {
			no = " (not wanted)"
		}
		fmt.Fprintf(&b, "  %s: %s%s", a.ID, a.State, no)
		if len(a.Lines) > 0 {
			fmt.Fprintf(&b, " — %s", strings.Join(a.Lines, " | "))
		}
		b.WriteString("\n")
	}
	return b.String()
}
