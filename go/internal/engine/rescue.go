//go:build cgo

package engine

import (
	"fmt"
	"slices"
	"time"

	"github.com/flipou83/audiograft/internal/config"
)

// Torrents as a rescue ("Usenet, then torrents"). A file is first searched on Usenet alone. Only when Usenet has nothing
// better, or when all that it promised failed, is the file searched again, among the torrents alone: the Usenet indexers
// are not asked twice, and a torrent never takes the place of a Usenet version that would do.
//
// Torrents are slow and hold their room for days, so what they may take follows the drive:
//   - how many are downloaded at once: one per 100 GB really free (ten at most, one at least);
//   - how long a silent or slow one is waited for: what the torrents of this server have taught (learn.go), shortened
//     as the drive fills up, and lengthened when the drive is roomy and nobody waits for the place.

const (
	rescueKey  = "rescue|" // files that Usenet could not improve: they are searched among the torrents
	ownLearned = "own_torrents"
)

func rescues(cfg config.Map) bool {
	return config.Str(cfg, "search.protocol_priority") == "usenet" && usenetOn(cfg) && len(TorrentClients(cfg)) > 0
}

func (c *Ctx) onRescue(key string) bool {
	var at float64
	return key != "" && c.DB.KVGet(rescueKey+key, &at)
}

// torrentHeld: a torrent of this file is under way.
func (c *Ctx) torrentHeld(key string) bool {
	return slices.ContainsFunc(c.DB.DlRows(), func(d Dl) bool { return !d.IsReleased && d.ItemKey == key && isTorrent(d.Client) })
}

// searchFile is processItem, with the torrents as a rescue when the person wants it.
func (c *Ctx) searchFile(key string, prepareOnly bool) error {
	cfg := c.Config()
	if !rescues(cfg) || c.hasSeed(key) { // (a version just announced on Usenet: judged as such)
		c.DB.KVDel(rescueKey + key)
		return c.processItem(key, prepareOnly)
	}
	if c.onRescue(key) {
		it := c.DB.GetItem(key)
		if it == nil {
			return nil
		}
		if it.LastNames > 0 && Now()-it.LastNames <= reuseHours(cfg)*3600 || c.torrentHeld(key) {
			return c.afterRescue(key, c.processItem(key, prepareOnly))
		}
		c.DB.KVDel(rescueKey + key) // that was long ago: Usenet first, again
	}
	err := c.processItem(key, prepareOnly)
	if !usenetHasNothing(err) || c.onlyForNow(key) { // (a version of Usenet that only has to wait an hour is still one)
		return err
	}
	if c.TorrentsAway() {
		c.lookAgainIn(key, 86400)
		return err
	}
	c.Logf(key, "Usenet has nothing better (%v): the torrents are looked at", err)
	c.DB.KVSet(rescueKey+key, Now())
	c.DB.UpdateItem(key, F{"last_names": 0}) // what is written down comes from the Usenet search
	return c.afterRescue(key, c.processItem(key, prepareOnly))
}

// onlyForNow: versions were left out of this search for a moment only.
func (c *Ctx) onlyForNow(key string) bool {
	c.out.mu.Lock()
	defer c.out.mu.Unlock()
	return c.out.again[key] > 0
}

// afterRescue: the file stays among the torrents while there is something to wait for there.
func (c *Ctx) afterRescue(key string, err error) error {
	switch err.(type) {
	case *UpToDate, *Skip:
		c.DB.KVDel(rescueKey + key)
	}
	return err
}

func usenetHasNothing(err error) bool {
	switch e := err.(type) {
	case *UpToDate:
		return true
	case *Skip:
		return e.None
	}
	return false
}

func reuseHours(cfg config.Map) float64 {
	if h := config.Float(cfg, "search.reuse_hours"); h != 0 {
		return h
	}
	return 48
}

// rescueOrder is where a file is searched now.
func (c *Ctx) rescueOrder(item Item) []string {
	if c.onRescue(item.Key) {
		return []string{"torrent"}
	}
	return []string{"usenet"}
}

// room is the free space of the download drive above what must stay free, and its share of what makes it roomy (0 to 1).
func (c *Ctx) room() (gb, share float64, known bool) {
	d := c.Disk()
	if d == nil || d.TotalGB <= 0 {
		return 0, 0, false
	}
	keep := max(d.KeepGB, config.Float(c.Config(), "download.torrent_keep_free_gb"))
	gb = max(0, d.FreeGB-keep)
	return gb, min(1, gb/max(1, d.TotalGB*0.3)), true
}

// torrentPlaces is how many torrents are downloaded at the same time (0 = as many as wanted).
func (c *Ctx) torrentPlaces() int {
	cfg := c.Config()
	n := torrentSlots(cfg)
	if n > 0 || !rescues(cfg) {
		return n
	}
	gb, _, known := c.room()
	if !known {
		return 3
	}
	return max(1, min(10, int(gb/100)))
}

func (c *Ctx) torrentsFull() bool {
	n := c.torrentPlaces()
	c.torrents.mu.Lock()
	defer c.torrents.mu.Unlock()
	return n > 0 && c.torrents.used >= n
}

// withoutFullLine leaves out the files that would only wait for a place among the torrents: they stay prepared, and the
// download places go to those that Usenet can serve. One that is already downloading goes on.
func (c *Ctx) withoutFullLine(l []Item) []Item {
	if len(l) == 0 || !rescues(c.Config()) {
		return l
	}
	on := c.DB.KVPrefix(rescueKey)
	if len(on) == 0 {
		return l
	}
	held := map[string]bool{}
	for _, d := range c.DB.DlRows() {
		if !d.IsReleased && isTorrent(d.Client) {
			held[d.ItemKey] = true
		}
	}
	n := c.torrentPlaces()
	c.torrents.mu.Lock()
	free := n - c.torrents.used
	c.torrents.mu.Unlock()
	return slices.DeleteFunc(l, func(i Item) bool {
		if _, ok := on[rescueKey+i.Key]; !ok || held[i.Key] {
			return false
		}
		free--
		return n > 0 && free < 0
	})
}

// ---- how long a torrent of ours is waited for

// learnedAll joins what the torrents of Radarr/Sonarr and those of Audiograft have taught.
func (c *Ctx) learnedAll() Learned {
	var own Learned
	c.torrents.mu.Lock()
	c.DB.KVGet(ownLearned, &own)
	c.torrents.mu.Unlock()
	all := c.QueueState().Learned
	sum := Learned{Silences: map[string][]silence{}, Again: all.Again, Swapped: all.Swapped, Took: append(slices.Clone(all.Took), own.Took...)}
	for _, l := range []Learned{all, own} {
		for k, v := range l.Silences {
			sum.Silences[k] = append(slices.Clone(sum.Silences[k]), v...)
		}
	}
	return sum
}

func (c *Ctx) teach(f func(l *Learned)) {
	c.torrents.mu.Lock()
	defer c.torrents.mu.Unlock()
	var l Learned
	c.DB.KVGet(ownLearned, &l)
	f(&l)
	c.DB.KVSet(ownLearned, l)
}

// torrentRules are the limits of a torrent at this moment: those of the settings, or the learned ones. hours is how much
// longer it would take at its speed: beyond slow, another version is worth it.
func (c *Ctx) torrentRules(progress float64) (r torrentRules, slow float64) {
	cfg := c.Config()
	r = torrentRulesFrom(cfg)
	if !rescues(cfg) || !adapts(cfg) {
		return r, 0
	}
	l := c.learnedAll()
	k := 1.0
	if _, share, known := c.room(); known {
		k = max(0.25, min(1, 2*share)) // half roomy is enough for the whole patience
		if share >= 0.5 && !c.torrentsFull() {
			k = 1.5 // nobody needs the place
		}
	}
	stage := "start"
	if progress >= 0.9 {
		stage = "end"
	}
	list, _ := l.patience("list")
	still, _ := l.patience(stage)
	hours := func(h float64) time.Duration { return time.Duration(h * float64(time.Hour)) }
	r.start = max(r.start, hours(list*k))
	r.stall = hours(max(0.5, still*k))
	if r.max > 0 {
		r.max = max(24*time.Hour, time.Duration(float64(r.max)*min(1, k)))
	}
	slow, _ = l.slowLimit()
	return r, max(6, slow*k)
}

// pace follows the speed of a torrent over the last hours: how many hours are left at that speed (0 = not known yet).
type torrentPace struct {
	at       time.Time
	progress float64
	left     float64
}

func (p *torrentPace) see(now time.Time, progress float64, waiting bool) float64 {
	if waiting || p.at.IsZero() || progress < p.progress {
		p.at, p.progress = now, progress
		return 0
	}
	if h := now.Sub(p.at).Hours(); h >= 2 {
		if got := progress - p.progress; got > 0 {
			p.left = (1 - progress) / (got / h)
		} else {
			p.left = 0 // silent: that is judged by the silence
		}
		p.at, p.progress = now, progress
		return p.left
	}
	return 0
}

// RescueText is the line of the journal.
func (c *Ctx) RescueText() string {
	cfg := c.Config()
	mode := config.Str(cfg, "search.protocol_priority")
	if !rescues(cfg) {
		return fmt.Sprintf("USENET OR TORRENT: '%s' (Usenet set up: %v, qBittorrent set up: %d)\n", mode, usenetOn(cfg), len(TorrentClients(cfg)))
	}
	gb, _, _ := c.room()
	r, slow := c.torrentRules(0.5)
	c.torrents.mu.Lock()
	used := c.torrents.used
	c.torrents.mu.Unlock()
	return fmt.Sprintf("USENET, THEN TORRENTS: %d files are searched among the torrents because Usenet had nothing better; %d torrents under way, %d allowed (%.0f GB really free); silence accepted %.1f h, time left accepted %.0f h\n",
		len(c.DB.KVPrefix(rescueKey)), used, c.torrentPlaces(), gb, r.stall.Hours(), slow)
}

// rescueStarts: when the torrents have just been allowed, the files that Usenet could not improve are looked at again.
func (c *Ctx) rescueStarts(cfg config.Map) {
	var was bool
	c.DB.KVGet("rescue_on", &was)
	on := rescues(cfg)
	if on == was {
		return
	}
	c.DB.KVSet("rescue_on", on)
	if !on {
		return
	}
	n := 0
	for _, st := range []string{"up_to_date", "no_source"} {
		for _, it := range c.DB.ItemsWithStatus(st) {
			if it.Checked > 0 {
				c.DB.UpdateItem(it.Key, F{"checked": 0})
				n++
			}
		}
	}
	c.Logf("", "The torrents may now be used when Usenet has nothing better: %d files are looked at again", n)
}
