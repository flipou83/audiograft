//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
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
	return config.Str(cfg, "search.protocol_priority") == "usenet" && usenetOn(cfg) && torrentsOn(cfg)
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

// torrentPlaces is how many torrents are downloaded at the same time (0 = as many as wanted: only the space counts).
func (c *Ctx) torrentPlaces() int { return torrentSlots(c.Config()) }

// torrentsFull: some files wait for others to finish.
func (c *Ctx) torrentsFull() bool {
	n := c.torrentPlaces()
	c.torrents.mu.Lock()
	defer c.torrents.mu.Unlock()
	return n > 0 && c.torrents.used >= n || len(c.torrents.wait) > 0
}

// torrentSpace is the room left for new torrents, in GB, once those under way have received all they still have to: a
// drive full of halves would never finish any. known = false: the drive cannot be read, nothing is held back.
func (c *Ctx) torrentSpace() (gb float64, known bool) {
	gb, _, known = c.room()
	if !known {
		return 0, false
	}
	gb *= 0.9 // Usenet goes on meanwhile
	begun, clocks := map[string]float64{}, c.DB.KVPrefix(clockKey)
	for _, d := range c.DB.DlRows() {
		if d.IsReleased || !isTorrent(d.Client) || d.ItemKey == "" {
			continue
		}
		begun[d.ItemKey] = max(begun[d.ItemKey], d.Started)
		if d.Root != "" { // it is all here
			continue
		}
		var k torrentClock
		_ = json.Unmarshal([]byte(clocks[clockKey+d.ID]), &k)
		gb -= d.SizeGB * (1 - min(1, k.Progress))
	}
	c.torrents.mu.Lock()
	defer c.torrents.mu.Unlock()
	for _, t := range c.torrents.taken { // allowed a moment ago, not begun yet
		if begun[t.key] < t.at {
			gb -= t.gb
		}
	}
	return gb, true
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
	var line []string
	for _, w := range c.torrents.wait {
		line = append(line, w.key)
	}
	c.torrents.mu.Unlock()
	if n == 0 {
		return l
	}
	// the first ones of the line, those that already wait for a place included; when others wait although none is free,
	// the first ones come and wait before them
	let := max(0, free)
	if len(line) > 0 {
		let = n
	}
	only := func(i Item) bool {
		_, ok := on[rescueKey+i.Key]
		return ok && !held[i.Key]
	}
	for _, i := range l {
		if only(i) {
			line = append(line, i.Key)
		}
	}
	first := map[string]bool{}
	if let > 0 {
		line = c.inOrder(line)
		for _, k := range line[:min(let, len(line))] {
			first[k] = true
		}
	}
	return slices.DeleteFunc(l, func(i Item) bool { return only(i) && !first[i.Key] })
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

// torrentPace follows the speed of a torrent over the last hours: how many hours are left at that speed (0 = not known
// yet). Only the hours in which it was its turn count; the others stop the clock, they do not set it back to zero.
type torrentPace struct {
	begun    bool
	progress float64       // at the beginning of the measure
	run      time.Duration // how long it has been measured
	last     time.Time     // previous look (zero = none yet)
}

func (p *torrentPace) see(now time.Time, progress float64, waiting bool) (left float64) {
	if !p.begun || progress < p.progress {
		*p = torrentPace{begun: true, progress: progress, last: now}
		return 0
	}
	if !waiting && !p.last.IsZero() {
		p.run += now.Sub(p.last)
	}
	p.last = now
	if h := p.run.Hours(); h >= 2 {
		if got := progress - p.progress; got > 0 { // (silent: that is judged by the silence)
			left = (1 - progress) / (got / h)
		}
		p.progress, p.run = progress, 0
	}
	return left
}

// clockKey: how long each torrent has been silent or slow, kept on the disk. Without it every update of Audiograft gave
// all of them a new start, and torrents that did not advance held the places for days.
const clockKey = "torrent_clock:"

type torrentClock struct {
	Progress float64 `json:"progress"`
	Bytes    int64   `json:"bytes"`
	Idle     float64 `json:"idle_s"`
	Begun    bool    `json:"begun"`
	From     float64 `json:"from"`
	Run      float64 `json:"run_s"`
	Cut      float64 `json:"cut_s"`
	At       float64 `json:"at"`
}

// torrentClock is what was known of this torrent. The time while Audiograft was stopped is not counted.
func (c *Ctx) torrentClock(h Handle) (torrentWatch, torrentPace) {
	var k torrentClock
	if !c.DB.KVGet(clockKey+h.ID, &k) {
		for key, v := range c.DB.KVPrefix(clockKey) { // a good moment to forget those that are gone
			var old torrentClock
			if json.Unmarshal([]byte(v), &old) == nil && Now()-old.At > 30*86400 {
				c.DB.KVDel(key)
			}
		}
		return torrentWatch{}, torrentPace{}
	}
	s := func(x float64) time.Duration { return time.Duration(x * float64(time.Second)) }
	return torrentWatch{progress: k.Progress, bytes: k.Bytes, idle: s(k.Idle), cut: s(k.Cut)}, torrentPace{begun: k.Begun, progress: k.From, run: s(k.Run)}
}

func (c *Ctx) keepTorrentClock(h Handle, w torrentWatch, p torrentPace) {
	c.DB.KVSet(clockKey+h.ID, torrentClock{w.progress, w.bytes, w.idle.Seconds(), p.begun, p.progress, p.run.Seconds(), w.cut.Seconds(), Now()})
}

// torrentLines says for the journal where each torrent under way stands.
func (c *Ctx) torrentLines() string {
	var b strings.Builder
	clocks := c.DB.KVPrefix(clockKey)
	for _, client := range TorrentClients(c.Config()) {
		var h health
		if c.DB.KVGet(clientHealth+client, &h) {
			fmt.Fprintf(&b, "  %s: without Internet %.0f %% of the last hours\n", c.LoaderName(client), 100*h.Off)
		}
		q, first := c.torrentFor(client), true
		for _, d := range c.DB.DlRows() {
			if d.IsReleased || d.Client != client {
				continue
			}
			if first {
				first = false
				if !q.Connected() {
					fmt.Fprintf(&b, "  %s has no way out to the Internet: the clocks of its torrents are stopped\n", c.LoaderName(client))
				}
			}
			t, err := q.One(d.ID)
			if err != nil {
				fmt.Fprintf(&b, "  %s does not answer\n", c.LoaderName(client))
				break
			}
			if t == nil || t.Progress >= 1 {
				continue
			}
			var k torrentClock
			_ = json.Unmarshal([]byte(clocks[clockKey+d.ID]), &k)
			fmt.Fprintf(&b, "  %s · %s · %s · %.1f %% · added %.0f h ago · silent for %.1f h, cut off for %.1f h · seeds %d of %d, copies %.2f\n",
				c.LoaderName(client), short(t.Name, 60), t.State, t.Progress*100, (Now()-t.AddedOn)/3600, k.Idle/3600, k.Cut/3600, t.Seeds, t.Swarm, t.Available)
		}
	}
	return b.String()
}

// RescueText is the part of the journal on the download programs and on what is asked of each kind.
func (c *Ctx) RescueText() string { return c.loaderLines() + c.rescueText() }

func (c *Ctx) rescueText() string {
	cfg := c.Config()
	mode := config.Str(cfg, "search.protocol_priority")
	if !rescues(cfg) {
		return fmt.Sprintf("USENET OR TORRENT: '%s' (Usenet set up: %v, torrent programs set up: %d)\n", mode, usenetOn(cfg), len(TorrentClients(cfg)))
	}
	gb, _, _ := c.room()
	left, _ := c.torrentSpace()
	r, slow := c.torrentRules(0.5)
	c.torrents.mu.Lock()
	used, waiting := c.torrents.used, len(c.torrents.wait)
	c.torrents.mu.Unlock()
	return fmt.Sprintf("USENET, THEN TORRENTS: %d files are searched among the torrents because Usenet had nothing better; %d torrents under way (%d at most, 0 = no limit), %d wait for room (%.0f GB really free, %.0f once those under way are complete); silence accepted %.1f h, time left accepted %.0f h\n",
		len(c.DB.KVPrefix(rescueKey)), used, c.torrentPlaces(), waiting, gb, left, r.stall.Hours(), slow) + c.torrentLines()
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
