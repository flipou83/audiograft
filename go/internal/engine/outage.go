//go:build cgo

package engine

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
)

// A service that stops answering for a while (an update, a restart, a cut network) must cost nothing: no version is set
// aside, no film is written down as "nothing better", and no new work starts until the service is back.

const awayPause = 2 * time.Minute // the pause before the next try

type outage struct {
	service, why string
	since, until time.Time
}

type outageBoard struct {
	mu  sync.Mutex
	now *outage
	tor *outage // the torrent program alone is away: only the torrents wait
	// apps: Radarr or Sonarr alone is away: its files wait, those of the other go on
	apps map[string]*outage
	// again: files whose search left out versions that are only away for now -> when to look again (seconds)
	again map[string]float64
	err   map[string]error // file key -> what stopped its search

	okAt    time.Time // the last time a search or a download start went well, for any file
	strikes map[string]strike
}

type strike struct {
	n  int
	at time.Time
}

// serviceAway notes that a service is away: nothing new starts for two minutes, then one try tells more.
func (c *Ctx) serviceAway(e *Away) {
	torrents := c.kindOfService(e.Service) == "torrent" && usenetOn(c.Config()) && config.Str(c.Config(), "search.protocol_priority") != "torrent_only"
	c.out.mu.Lock()
	defer c.out.mu.Unlock()
	t := time.Now()
	if torrents {
		if o := c.out.tor; o != nil {
			o.why, o.until = e.Why, t.Add(awayPause)
			return
		}
		c.out.tor = &outage{e.Service, e.Why, t, t.Add(awayPause)}
		c.Warn("", "%s does not answer (%s): the torrents wait, the work goes on with Usenet", e.Service, e.Why)
		c.DB.AddHistory("", "service_away", short(e.Error(), 200))
		return
	}
	if other := otherApp(e.Service); other != "" && config.Bool(c.Config(), other+".enabled") {
		if o := c.out.apps[e.Service]; o != nil {
			o.why, o.until = e.Why, t.Add(awayPause)
			return
		}
		if c.out.apps == nil {
			c.out.apps = map[string]*outage{}
		}
		c.out.apps[e.Service] = &outage{e.Service, e.Why, t, t.Add(awayPause)}
		c.Warn("", "%s does not answer (%s): its files wait, the work goes on with %s", e.Service, e.Why, capital(other))
		c.DB.AddHistory("", "service_away", short(e.Error(), 200))
		return
	}
	if o := c.out.now; o != nil && o.service == e.Service && t.Sub(o.until) < 10*time.Minute {
		o.why, o.until = e.Why, t.Add(awayPause)
		return
	}
	c.out.now = &outage{e.Service, e.Why, t, t.Add(awayPause)}
	c.Warn("", "%s does not answer (%s): the work waits, and nothing is written down against the films or the versions", e.Service, e.Why)
	c.DB.AddHistory("", "service_away", short(e.Error(), 200))
}

// searchStopped / takeStopped carry the reason why a search could not be done from the place where it is seen to the
// place where the file is judged.
func (c *Ctx) searchStopped(key string, err error) {
	c.out.mu.Lock()
	defer c.out.mu.Unlock()
	if c.out.err == nil {
		c.out.err = map[string]error{}
	}
	c.out.err[key] = err
}

func (c *Ctx) isStopped(key string) bool {
	c.out.mu.Lock()
	defer c.out.mu.Unlock()
	return c.out.err[key] != nil
}

func (c *Ctx) takeStopped(key string) error {
	c.out.mu.Lock()
	defer c.out.mu.Unlock()
	e := c.out.err[key]
	delete(c.out.err, key)
	return e
}

// ---- indexers that fail

// indexerHealth counts the failures in a row of each indexer: after three, it is left alone for an hour. (Prowlarr does
// the same, but still lets itself be asked, and each question costs up to a minute.)
type indexerHealth struct {
	mu     sync.Mutex
	fails  map[string]int
	until  map[string]time.Time
	yields map[string]*yield
	speeds map[string]*ixSpeed
	usual  float64 // how many indexers answer in an ordinary search
}

const (
	indexerFailsMax = 3
	indexerPause    = time.Hour
)

func (h *indexerHealth) blocked(k string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return time.Now().Before(h.until[k])
}

// saw notes one answer; true = the indexer has just been set aside.
func (h *indexerHealth) saw(k string, ok bool) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.fails == nil {
		h.fails, h.until = map[string]int{}, map[string]time.Time{}
	}
	if ok {
		delete(h.fails, k)
		delete(h.until, k)
		return false
	}
	h.fails[k]++
	if h.fails[k] < indexerFailsMax {
		return false
	}
	h.until[k] = time.Now().Add(indexerPause) // the next failure after the pause sets it aside again at once
	return true
}

// enough says whether an ordinary number of indexers answered, and learns from it.
func (h *indexerHealth) enough(answered int) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	was := h.usual
	if was == 0 {
		h.usual = float64(answered)
	} else {
		h.usual = 0.8*was + 0.2*float64(answered)
	}
	return answered > 0 && float64(answered) >= was/3
}

// ---- indexers that never have anything (a Linux site asked for films...)

// yield is what an indexer gave for one kind of search.
type yield struct {
	Asked int     `json:"asked"` // searches in a row without any result
	Rest  float64 `json:"rest"`  // not asked before this time
}

const (
	uselessAfter = 60              // ordinary searches without one single result
	uselessRest  = 7 * 86400.0     // then it is asked once a week, in case it wakes up
	yieldKey     = "indexer_yield" // kept across restarts
)

func (c *Ctx) yields() map[string]*yield {
	if c.health.yields == nil {
		c.health.yields = map[string]*yield{}
		c.DB.KVGet(yieldKey, &c.health.yields)
		if c.health.yields == nil {
			c.health.yields = map[string]*yield{}
		}
	}
	return c.health.yields
}

func yieldName(ix clients.Indexer, tv bool) string {
	if tv {
		return fmt.Sprintf("tv%d %s", ix.ID, ix.Name)
	}
	return fmt.Sprintf("film%d %s", ix.ID, ix.Name)
}

// offTopic leaves out the indexers that say they have no films (or no series), and those that never gave anything.
// An indexer at home is never judged on its results: asking it costs nothing.
func (c *Ctx) offTopic(key string, all []clients.Indexer, tv bool) (out []clients.Indexer, left int) {
	c.health.mu.Lock()
	defer c.health.mu.Unlock()
	y, now := c.yields(), Now()
	var names []string
	for _, ix := range all {
		if x := y[yieldName(ix, tv)]; (tv && !ix.TV) || (!tv && !ix.Movies) || (x != nil && x.Rest > now && !ix.Local) {
			names = append(names, ix.Name)
			continue
		}
		out = append(out, ix)
	}
	if len(out) == 0 {
		return all, 0
	}
	if len(names) > 0 {
		c.logOnce(key, "aside", "  %d indexers are left out (nothing for films or series there): %s", len(names), short(joinSorted(names), 200))
	}
	return out, len(names)
}

// oneProtocol leaves out the torrent sites when no torrent may be downloaded (or the Usenet ones the other way round):
// their answers would be thrown away. Those at home stay: they are quick, and tell the size of the Remux.
func (c *Ctx) oneProtocol(key string, all []clients.Indexer) (out []clients.Indexer, left int) {
	it := c.DB.GetItem(key)
	if it == nil {
		return all, 0
	}
	can := map[string]bool{}
	for _, p := range c.protocols(*it) {
		can[p] = true
	}
	if len(can) == 0 {
		return all, 0
	}
	useful := 0
	for _, ix := range all {
		if ix.Proto != "" && !can[ix.Proto] && !ix.Local {
			left++
			continue
		}
		if ix.Proto == "" || can[ix.Proto] {
			useful++
		}
		out = append(out, ix)
	}
	if useful == 0 {
		return all, 0
	}
	if left > 0 {
		c.logOnce(key, "proto", "  %d indexers are left out: they only have what you do not download (torrent or Usenet)", left)
	}
	return out, left
}

// logOnce writes a line that would come back, word for word, at each of the twenty questions of one search.
func (c *Ctx) logOnce(key, kind, format string, a ...any) {
	text := fmt.Sprintf(format, a...)
	if last, ok := c.told.Get(kind + key); ok && last.text == text && Now()-last.at < 600 {
		return
	}
	c.told.Set(kind+key, toldLine{text, Now()})
	c.Log(key, text)
}

type toldLine struct {
	text string
	at   float64
}

// yielded notes what the ordinary searches gave. Only when the search found something somewhere: a film nobody has
// says nothing about the indexers.
func (c *Ctx) yielded(got map[string]int) {
	total := 0
	for _, n := range got {
		total += n
	}
	if total == 0 {
		return
	}
	c.health.mu.Lock()
	defer c.health.mu.Unlock()
	y := c.yields()
	for k, n := range got {
		x := y[k]
		if x == nil {
			x = &yield{}
			y[k] = x
		}
		if n > 0 {
			*x = yield{}
			continue
		}
		if x.Asked++; x.Asked >= uselessAfter {
			x.Rest = Now() + uselessRest
		}
	}
	c.DB.KVSet(yieldKey, y)
}

// usableIndexers leaves out those Prowlarr has switched off for now and those that keep failing. All of them out = all
// are asked anyway.
func (c *Ctx) usableIndexers(key, kind string, all []clients.Indexer) []clients.Indexer {
	off := c.prowlarrDisabled()
	var out []clients.Indexer
	var left []string
	for _, ix := range all {
		if t, ok := off[ix.ID]; (ok && t.After(time.Now())) || c.health.blocked(kind+fmt.Sprint(ix.ID)) {
			left = append(left, ix.Name)
			continue
		}
		out = append(out, ix)
	}
	if len(out) == 0 {
		return all
	}
	if len(left) > 0 {
		c.logOnce(key, "off", "  %d indexers are not asked (they keep failing, or Prowlarr has switched them off for now): %s", len(left), short(joinSorted(left), 200))
	}
	return out
}

// ---- is it back?

// kindOfService tells which download a program that is away was for ("" = it is not a download program).
func (c *Ctx) kindOfService(name string) string {
	for _, torrents := range []bool{true, false} {
		for _, l := range loaders(c.Config(), torrents) {
			if l.Name == name {
				return map[bool]string{false: "usenet", true: "torrent"}[torrents]
			}
		}
	}
	return map[string]string{"SABnzbd": "usenet", "NZBGet": "usenet", "qBittorrent": "torrent"}[name]
}

// ping asks a service the lightest question there is.
func (c *Ctx) ping(service string) bool {
	var err error
	if kind := c.kindOfService(service); kind != "" {
		service = kind
	}
	switch service {
	case "usenet": // (one that answers is enough)
		id, e := c.pickUsenet()
		if err = e; err == nil {
			_, err = c.usenetFor(id).Speed() // (SABnzbd gives its version to anybody, even with a wrong key)
		}
	case "torrent":
		_, err = c.pickTorrentClient()
		if err == nil {
			client, _ := c.pickTorrentClient()
			_, err = c.torrentFor(client).Version()
		}
	case "Prowlarr":
		if own := DirectIndexers(c.Config()); !hasProwlarr(c.Config()) && len(own) > 0 { // one of them is enough
			for _, d := range own {
				if _, err = d.Test(); err == nil {
					break
				}
			}
			break
		}
		_, err = c.Prowlarr().Status()
	case "Radarr", "Sonarr":
		_, err = c.Arr(strings.ToLower(service)).Status()
	}
	return err == nil
}

// TorrentsAway: no torrent program does not answer, and the work goes on without it. It is asked again every two minutes.
func (c *Ctx) TorrentsAway() bool {
	c.out.mu.Lock()
	o := c.out.tor
	if o == nil || time.Now().Before(o.until) {
		c.out.mu.Unlock()
		return o != nil
	}
	o.until = time.Now().Add(awayPause) // one question at a time
	c.out.mu.Unlock()
	if !c.ping(o.service) {
		return true
	}
	c.out.mu.Lock()
	defer c.out.mu.Unlock()
	if c.out.tor == o {
		c.out.tor = nil
		c.Logf("", "%s answers again after %d min: the work goes on", o.service, int(time.Since(o.since).Minutes()))
	}
	return false
}

func otherApp(service string) string {
	return map[string]string{"Radarr": "sonarr", "Sonarr": "radarr"}[service]
}

// AppsAway says which of Radarr and Sonarr do not answer ("radarr", "sonarr"). Each is asked again every two minutes.
func (c *Ctx) AppsAway() map[string]bool {
	out := map[string]bool{}
	for _, service := range []string{"Radarr", "Sonarr"} {
		app := strings.ToLower(service)
		c.out.mu.Lock()
		o := c.out.apps[service]
		if o != nil && !config.Bool(c.Config(), app+".enabled") {
			delete(c.out.apps, service)
			o = nil
		}
		ask := o != nil && !time.Now().Before(o.until)
		if ask {
			o.until = time.Now().Add(awayPause) // one question at a time
		}
		c.out.mu.Unlock()
		if o == nil {
			continue
		}
		if !ask || !c.ping(service) {
			out[app] = true
			continue
		}
		c.out.mu.Lock()
		back := c.out.apps[service] == o
		if back {
			delete(c.out.apps, service)
		}
		c.out.mu.Unlock()
		if back {
			c.Logf("", "%s answers again after %d min: the work goes on", o.service, int(time.Since(o.since).Minutes()))
			if c.Worker != nil {
				c.Worker.Submit("scan", "") // what changed there meanwhile
			}
		}
	}
	return out
}

// withoutAwayApps leaves out the files of Radarr (or Sonarr) while it does not answer.
func (c *Ctx) withoutAwayApps(l []Item) []Item {
	away := c.AppsAway()
	if len(l) == 0 || len(away) == 0 {
		return l
	}
	return slices.DeleteFunc(l, func(i Item) bool { return away[i.App] })
}

// protocols is UsableProtocols, without the torrents while qBittorrent is away.
func (c *Ctx) protocols(item Item) []string {
	cfg := c.Config()
	if rescues(cfg) {
		return c.rescueOrder(item)
	}
	all := UsableProtocols(cfg, c.Arr(item.App), item)
	if len(all) < 2 || !c.TorrentsAway() {
		return all
	}
	return slices.DeleteFunc(all, func(p string) bool { return p == "torrent" })
}

// protoKey tells the answers kept for the torrents from those kept for Usenet.
func (c *Ctx) protoKey(item Item) string { return "|" + strings.Join(c.protocols(item), "+") }

// withoutTorrentWaits leaves out the files whose torrent is in the qBittorrent that is away: they go on when it is back.
func (c *Ctx) withoutTorrentWaits(l []Item) []Item {
	if len(l) == 0 || !c.TorrentsAway() {
		return l
	}
	held := map[string]bool{}
	for _, d := range c.DB.DlRows() {
		if !d.IsReleased && isTorrent(d.Client) {
			held[d.ItemKey] = true
		}
	}
	return slices.DeleteFunc(l, func(i Item) bool { return held[i.Key] || c.onRescue(i.Key) })
}

// WaitingFor says which service the work waits for ("" = none). After each pause the service is asked once.
func (c *Ctx) WaitingFor() string {
	c.out.mu.Lock()
	o := c.out.now
	var service string
	var until time.Time
	if o != nil { // copied under the lock: another job may be noting the same outage
		service, until = o.service, o.until
	}
	c.out.mu.Unlock()
	if o == nil {
		if away := c.AppsAway(); len(away) == 2 { // (each one alone only holds its own files)
			return "Radarr"
		}
		return ""
	}
	if time.Now().Before(until) {
		return service
	}
	ok := c.ping(service)
	c.out.mu.Lock()
	defer c.out.mu.Unlock()
	if c.out.now != o {
		return ""
	}
	if !ok {
		o.until = time.Now().Add(awayPause)
		return o.service
	}
	c.out.now = nil
	c.Logf("", "%s answers again after %d min: the work goes on", o.service, int(time.Since(o.since).Minutes()))
	return ""
}

// wentWell notes that a search or the start of a download succeeded for some file.
func (c *Ctx) wentWell(key string) {
	c.out.mu.Lock()
	defer c.out.mu.Unlock()
	c.out.okAt = time.Now()
	delete(c.out.strikes, key)
}

// wentWellSince says whether anything went well lately.
func (c *Ctx) wentWellSince(d time.Duration) bool {
	c.out.mu.Lock()
	defer c.out.mu.Unlock()
	return time.Since(c.out.okAt) < d
}

// tooManyAways: this file met "does not answer" three times although other files went well in between: then the trouble
// is with this file, not with the service.
func (c *Ctx) tooManyAways(key string) bool {
	c.out.mu.Lock()
	defer c.out.mu.Unlock()
	if c.out.strikes == nil {
		c.out.strikes = map[string]strike{}
	}
	s := c.out.strikes[key]
	if s.n == 0 || c.out.okAt.After(s.at) {
		s.n++
	}
	s.at = time.Now()
	c.out.strikes[key] = s
	if s.n >= 3 {
		delete(c.out.strikes, key)
		return true
	}
	return false
}

// onAway puts a file back exactly where it was: nothing is lost, nothing is judged.
func (c *Ctx) onAway(key string, e *Away) {
	if c.tooManyAways(key) {
		c.onFailure(key, e)
		return
	}
	c.serviceAway(e)
	f := F{"status": "wanted", "note": short(e.Error(), 200), "step": "", "progress": 0}
	it := c.DB.GetItem(key)
	if it != nil {
		f["checked"] = stillDue(it.Checked)
	}
	if it != nil && (c.DB.DlHeld(key) > 0 || it.LastNames > 0 && Now()-it.LastNames < 48*3600) && len(c.DB.ListReleases(key)) > 0 {
		f["status"] = "ready" // its search is done: only its download waits
	}
	c.DB.UpdateItem(key, f)
	c.Logf(key, "%s: this file goes on as soon as it is back", short(e.Error(), 200))
}

func joinSorted(l []string) string {
	l = append([]string(nil), l...)
	sort.Strings(l)
	return strings.Join(l, ", ")
}

// prowlarrAway: the link of this release goes through Prowlarr, and Prowlarr is stopped.
func (c *Ctx) prowlarrAway(r Rel) error {
	cfg := c.Config()
	if r.Prowlarr && UsesProwlarr(cfg) && !c.ping("Prowlarr") {
		return &Away{"Prowlarr", "it could not give the NZB"}
	}
	return nil
}
