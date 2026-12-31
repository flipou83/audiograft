//go:build cgo

package engine

// Torrents are much slower than Usenet, so they are handled on their own:
//   - two qBittorrent can be set up: the main one, and a backup used when the main one does not answer;
//   - they have their own line (download.torrent_slots at once, 0 = no limit), and a file that only waits for torrents
//     does not take one of the Usenet download places: the other films and series go on;
//   - they can take days: a torrent is only dropped (with its files) when it has received nothing for a long time, or is
//     older than the limit (see torrentWatch). The time while SABnzbd downloads does not count as "nothing received";
//   - they must leave room on the drive for Usenet (download.torrent_keep_free_gb).

import (
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"maps"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
)

// Handle.Client of the two torrent clients.
const (
	torrentMain   = "qbit"
	torrentBackup = "qbit2"
)

// errNoTorrentClient: no qBittorrent answers. It says nothing about the release, which must not be set aside for it.
var errNoTorrentClient = errors.New("no qBittorrent answers (neither the main one nor the backup)")

func isTorrent(client string) bool { return client == torrentMain || client == torrentBackup }

// qbitSection is the settings section of a torrent client.
func qbitSection(client string) string {
	if client == torrentBackup {
		return "qbittorrent2"
	}
	return "qbittorrent"
}

func qbitFrom(cfg config.Map, section string) *clients.QBit {
	return clients.NewQBit(config.Str(cfg, section+".url"), config.Str(cfg, section+".username"), config.Str(cfg, section+".password"))
}

// qbitFor is the client a download lives in.
func (c *Ctx) qbitFor(client string) *clients.QBit { return qbitFrom(c.Config(), qbitSection(client)) }

// TorrentClients lists the torrent clients that are set up (the backup only when it is a different one).
func TorrentClients(cfg config.Map) []string {
	var out []string
	if config.Str(cfg, "qbittorrent.url") != "" {
		out = append(out, torrentMain)
	}
	if config.Str(cfg, "qbittorrent2.url") != "" && (len(out) == 0 || qbitFrom(cfg, "qbittorrent").Base != qbitFrom(cfg, "qbittorrent2").Base) {
		out = append(out, torrentBackup)
	}
	return out
}

// pickTorrentClient is the client a new torrent goes to: the main one, or the backup when the main one is silent.
func (c *Ctx) pickTorrentClient() (string, error) { return c.torrentClientBut("") }

// torrentClientBut leaves one client out (the one where the torrent has just received nothing). A client that answers
// but is cut from the network (its VPN is down) is only taken when no other one is better.
func (c *Ctx) torrentClientBut(not string) (string, error) {
	cfg := c.Config()
	var list []string
	for _, client := range TorrentClients(cfg) {
		if client != not {
			list = append(list, client)
		}
	}
	first := ""
	if len(list) > 0 {
		first = list[0]
	}
	list = c.steadier(list)
	if len(list) == 1 {
		return list[0], nil // nothing to choose: its own error message will tell what is wrong
	}
	cut := ""
	for i, client := range list {
		q := qbitFrom(cfg, qbitSection(client))
		if _, err := q.Version(); err != nil {
			continue
		}
		if !q.Connected() {
			if cut == "" {
				cut = client
			}
			continue
		}
		if i > 0 && client != first {
			c.Log("", "The main qBittorrent does not answer or has no connection (VPN?): the backup one takes this torrent", "warn")
		}
		return client, nil
	}
	if cut != "" {
		return cut, nil
	}
	return "", errNoTorrentClient
}

// findTorrentByName looks in every torrent client for the torrent Prowlarr has just sent.
func (c *Ctx) findTorrentByName(same func(string) bool, since float64, timeout time.Duration) (client, hash string, err error) {
	list := TorrentClients(c.Config())
	if len(list) == 0 {
		return "", "", errNoTorrentClient
	}
	end := time.Now().Add(timeout)
	for {
		for _, client = range list {
			q := c.qbitFor(client)
			if hash, err = q.FindByName(same, since, time.Millisecond); err == nil {
				return client, hash, nil
			}
		}
		if !time.Now().Before(end) {
			return "", "", err
		}
		c.sleep(2 * time.Second)
	}
}

// torrentLine counts the torrents being downloaded (all files together).
type torrentLine struct {
	mu    sync.Mutex
	used  int
	wait  map[int]torrentWish    // the files that wait for their turn
	taken map[int]torrentWish    // those that have just been allowed
	last  int                    // number of the last wish
	link  map[string]torrentLink // the way out of each qBittorrent, a moment ago

	turn   sync.Mutex // one choice at a time
	next   int        // the wish whose turn it is (0 = none)
	chosen time.Time  // when that was worked out (zero = something has changed since)
	tight  bool       // some do not fit on the drive
	drop   string     // the blocked torrent that gives its room
}

// torrentWish is a file that wants a torrent of that size.
type torrentWish struct {
	key string
	gb  float64
	at  float64
}

// torrentSlots is how many torrents are downloaded at the same time (0 = as many as wanted).
func torrentSlots(cfg config.Map) int { return max(0, config.Int(cfg, "download.torrent_slots")) }

// takeTorrentSlot waits for the turn of a torrent and returns the function that gives its place back (safe to call twice).
// wait is called while waiting; a cancel passes through it. With force, the place is taken at once (a torrent that is
// already downloading, picked up after a restart).
//
// There is no largest number (unless one is set): what counts is the room on the drive. The turn goes to the first file
// in the chosen order (alphabetical, "this one first"...), not to the first that looks: a film in C passed before those
// in A that had waited since the morning.
func (c *Ctx) takeTorrentSlot(key string, gb float64, force bool, wait func()) (release func()) {
	l := &c.torrents
	l.mu.Lock()
	l.last++
	id := l.last
	if !force {
		if l.wait == nil {
			l.wait, l.taken = map[int]torrentWish{}, map[int]torrentWish{}
		}
		l.wait[id], l.chosen = torrentWish{key, gb, Now()}, time.Time{}
	}
	l.mu.Unlock()
	defer func() { // also when it is cancelled while it waits
		l.mu.Lock()
		delete(l.wait, id)
		l.chosen = time.Time{}
		l.mu.Unlock()
	}()
	for !force && c.nextTorrent() != id {
		wait()
		c.sleep(5 * time.Second)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.used++
	if !force {
		l.taken[id] = torrentWish{key, gb, Now()}
		delete(l.wait, id)
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			l.used--
			delete(l.taken, id)
			l.chosen = time.Time{}
			l.mu.Unlock()
		})
	}
}

// nextTorrent chooses the wish whose turn it is: a place is free (if there is a number), it fits on the drive, and no
// other that fits comes before it.
func (c *Ctx) nextTorrent() int {
	l := &c.torrents
	l.turn.Lock()
	defer l.turn.Unlock()
	l.mu.Lock()
	if time.Since(l.chosen) < 4*time.Second {
		defer l.mu.Unlock()
		return l.next
	}
	used, line := l.used, maps.Clone(l.wait)
	l.next, l.chosen, l.tight = 0, time.Now(), false
	l.mu.Unlock()
	if n := c.torrentPlaces(); n > 0 && used >= n {
		return 0
	}
	room, known := c.torrentSpace()
	for _, w := range line {
		if known && w.gb > room {
			l.mu.Lock()
			l.tight = true
			l.mu.Unlock()
			break
		}
	}
	first := map[string]int{} // the oldest wish of each file
	pick := func(all bool) {
		for id, w := range line {
			if (all || !known || w.gb <= room) && (first[w.key] == 0 || id < first[w.key]) {
				first[w.key] = id
			}
		}
	}
	if pick(false); len(first) == 0 && used == 0 {
		pick(true) // none fits and nothing will make room: the first one goes, the drive has its own guard
	}
	if len(first) == 0 {
		return 0
	}
	next := first[c.inOrder(slices.Collect(maps.Keys(first)))[0]]
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.chosen.IsZero() { // (else the line has changed meanwhile: chosen again at the next look)
		l.next = next
		return next
	}
	return 0
}

// roomWanted: a torrent waits because the drive cannot hold it.
func (c *Ctx) roomWanted() bool {
	c.torrents.mu.Lock()
	defer c.torrents.mu.Unlock()
	return c.torrents.tight && len(c.torrents.wait) > 0
}

// torrentsUnderWay goes through the torrents of the files that still receive, with what is known of each.
func (c *Ctx) torrentsUnderWay() iter.Seq2[Dl, torrentClock] {
	clocks := c.DB.KVPrefix(clockKey)
	return func(yield func(Dl, torrentClock) bool) {
		for _, d := range c.DB.DlRows() {
			var k torrentClock
			if d.IsReleased || !isTorrent(d.Client) || d.ItemKey == "" || d.Root != "" || json.Unmarshal([]byte(clocks[clockKey+d.ID]), &k) != nil {
				continue
			}
			if !yield(d, k) {
				return
			}
		}
	}
}

// dropBlocked chooses the torrent that has received nothing for the longest time (an hour at least, three when it is
// nearly complete): it gives its room to those that wait, and another version of its film is tried.
func (c *Ctx) dropBlocked() {
	worst, most := "", 0.0
	for d, k := range c.torrentsUnderWay() {
		still := (k.Idle + k.Cut) / 3600
		if still >= 1 && (k.Progress < 0.9 || still >= 3) && still > most {
			worst, most = d.ID, still
		}
	}
	c.torrents.mu.Lock()
	c.torrents.drop = worst
	c.torrents.mu.Unlock()
}

func (c *Ctx) dropped(id string) bool {
	c.torrents.mu.Lock()
	defer c.torrents.mu.Unlock()
	if id == "" || c.torrents.drop != id {
		return false
	}
	c.torrents.drop = ""
	return true
}

// TorrentStill tells for how many seconds the torrents of each file have received nothing (the one that lags the most).
func (c *Ctx) TorrentStill() map[string]float64 {
	out := map[string]float64{}
	for d, k := range c.torrentsUnderWay() {
		out[d.ItemKey] = max(out[d.ItemKey], k.Idle+k.Cut)
	}
	return out
}

// inOrder puts files in the order in which they are searched and downloaded.
func (c *Ctx) inOrder(keys []string) []string {
	if c.Worker == nil {
		return keys
	}
	var items []Item
	for _, k := range slices.Compact(slices.Sorted(slices.Values(keys))) {
		if it := c.DB.GetItem(k); it != nil {
			items = append(items, *it)
		}
	}
	var out []string
	for _, it := range c.Worker.order(items, false) {
		out = append(out, it.Key)
	}
	for _, k := range keys { // (one that has left the library meanwhile)
		if !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out
}

// torrentRules are the limits of a torrent (0 = no limit).
type torrentRules struct {
	start time.Duration // nothing at all received since it began
	stall time.Duration // had started, but not one new byte any more
	max   time.Duration // total age of the torrent, however it moves
}

func torrentRulesFrom(cfg config.Map) torrentRules {
	d := func(key string, unit time.Duration) time.Duration {
		return max(0, time.Duration(config.Float(cfg, key)*float64(unit)))
	}
	return torrentRules{start: d("download.torrent_start_minutes", time.Minute), stall: d("download.torrent_stall_hours", time.Hour),
		max: d("download.torrent_max_days", 24*time.Hour)}
}

// torrentWatch follows one torrent and says when it is no longer worth waiting for.
type torrentWatch struct {
	progress float64
	bytes    int64
	idle     time.Duration // time without a new byte, not counting the moments it was not its turn
	cut      time.Duration // time its qBittorrent had no way out to the Internet since the last new byte
	last     time.Time     // previous look (zero = none yet, or qBittorrent was not answering)
}

// see takes one look at the torrent and returns why it must be given up ("" = keep waiting). waiting = it is not the
// torrent's fault that nothing arrives (queued or paused in qBittorrent, SABnzbd using the line).
func (w *torrentWatch) see(r torrentRules, now, added time.Time, progress float64, bytes int64, waiting bool) string {
	switch {
	case progress > w.progress || bytes > w.bytes:
		w.progress, w.bytes, w.idle = max(progress, w.progress), max(bytes, w.bytes), 0
		w.cut = 0
	case !waiting && !w.last.IsZero():
		w.idle += now.Sub(w.last)
	}
	w.last = now
	nothing := w.progress <= 0 && w.bytes <= 0
	switch {
	case nothing && r.start > 0 && w.idle > r.start:
		return fmt.Sprintf("torrent dead: nothing received after %d min", int(w.idle.Minutes()))
	case !nothing && r.stall > 0 && w.idle > r.stall:
		return fmt.Sprintf("torrent stalled: not one new byte for %d h", int(w.idle.Hours()))
	case r.max > 0 && now.Sub(added) > r.max:
		return fmt.Sprintf("torrent too slow: not finished after %d days", int(now.Sub(added).Hours()/24))
	}
	return ""
}

// cutOff: the qBittorrent of this torrent does not work (no way out to the Internet, or no answer at all), and the other
// one does. The version is good: the other one takes the torrent over.
type cutOff struct{ DownloadError }

const (
	cutPatience  = 30 * time.Minute // a VPN that starts again needs a few minutes
	gonePatience = 15 * time.Minute // so does a qBittorrent that is being updated
)

// otherWorks is the other torrent client, when it answers and has a way out ("" = there is none).
func (c *Ctx) otherWorks(client string) string {
	for _, other := range TorrentClients(c.Config()) {
		if other == client {
			continue
		}
		q := c.qbitFor(other)
		if _, err := q.Version(); err == nil && q.Connected() {
			return other
		}
	}
	return ""
}

// cutTooLong adds up the time without a way out since the last new byte, and says when the other client should take over.
func (c *Ctx) cutTooLong(w *torrentWatch, client string) error {
	if !w.last.IsZero() {
		w.cut += time.Since(w.last)
	}
	if w.cut < cutPatience || c.otherWorks(client) == "" {
		return nil
	}
	return &cutOff{DownloadError{fmt.Sprintf("its qBittorrent has had no way out to the Internet for %.0f min (VPN?)", w.cut.Minutes())}}
}

// handOver gives a torrent to the other client with what it has already received: both write in the same folders, so the
// new one checks what is there and goes on. false = it starts again from nothing.
func (c *Ctx) handOver(h Handle) bool {
	cfg, other, row := c.Config(), c.otherWorks(h.Client), c.DB.DlByID(h.Client, h.ID)
	if other == "" || row == nil || row.GUID == "" {
		return false
	}
	from, to := c.qbitFor(h.Client), c.qbitFor(other)
	t, err := from.One(h.ID)
	if err != nil || t == nil || t.Progress <= 0 || t.SavePath == "" {
		return false
	}
	a, err1 := from.DefaultSavePath()
	b, err2 := to.DefaultSavePath()
	if err1 != nil || err2 != nil || a == "" || a != b {
		return false
	}
	file, err := from.Export(h.ID)
	if err != nil || from.Pause([]string{h.ID}) != nil {
		return false
	}
	// the old one lets go only once the new one has it
	if to.AddFile(file, config.Str(cfg, qbitSection(other)+".category"), fmt.Sprintf("audiograft-moved-%d", time.Now().UnixNano()), t.SavePath) != nil {
		_ = from.Resume(h.ID)
		return false
	}
	for end := time.Now().Add(listedWait); ; c.sleep(2 * time.Second) {
		if got, err := to.One(h.ID); err == nil && got != nil {
			break
		}
		if time.Now().After(end) {
			_ = from.Resume(h.ID)
			return false
		}
	}
	c.DB.DlAdd(other, h.ID, row.ItemKey, row.Title, row.SizeGB, row.GUID)
	c.DB.KVDel(clockKey + h.ID)
	c.letGo(h, "taken over by the other qBittorrent, with what it had received")
	return true
}

// letGo removes a torrent that another client has taken over. When its own client cannot do it now, it stays written
// down for the cleanup, but no longer as the download of this film.
func (c *Ctx) letGo(h Handle, why string) {
	for _, h := range c.DeleteDownloads([]Handle{h}, why) {
		if row := c.DB.DlByID(h.Client, h.ID); row != nil {
			c.DB.DlAdd(h.Client, h.ID, "", row.Title, row.SizeGB, "")
		}
	}
}

// sharedFiles: the same torrent is under way in the other client, in the same folders. Its files must stay.
func (c *Ctx) sharedFiles(h Handle) bool {
	for _, other := range sameDownload(h.Client) {
		if row := c.DB.DlByID(other, h.ID); other != h.Client && row != nil && !row.IsReleased {
			return true
		}
	}
	return false
}

// clientHealth: how much of its time a torrent client has lately been without Internet (0 to 1; it forgets in about half
// a day). One that loses its VPN every few minutes is connected at the moment one looks, and yet no place for a torrent.
const clientHealth = "torrent_client:"

type health struct {
	Off float64 `json:"off"`
	At  float64 `json:"at"`
}

func (c *Ctx) watchClients() {
	list := TorrentClients(c.Config())
	if len(list) < 2 {
		return
	}
	for _, client := range list {
		q, off := c.qbitFor(client), 0.0
		if _, err := q.Version(); err != nil || !q.Connected() {
			off = 1
		}
		var h health
		if !c.DB.KVGet(clientHealth+client, &h) {
			h = health{off, Now()}
		}
		k := math.Exp(-max(0, min(3600, Now()-h.At)) / (12 * 3600))
		c.DB.KVSet(clientHealth+client, health{h.Off*k + off*(1-k), Now()})
	}
}

// steadier puts the client that loses its connection too often last.
func (c *Ctx) steadier(list []string) []string {
	off := func(client string) float64 {
		var h health
		c.DB.KVGet(clientHealth+client, &h)
		return h.Off
	}
	if len(list) == 2 && off(list[0]) > 0.1 && off(list[0]) > 2*off(list[1]) {
		return []string{list[1], list[0]}
	}
	return list
}

// notItsTurn: states of qBittorrent in which a torrent cannot receive anything, through no fault of its own.
func notItsTurn(state string) bool {
	switch state {
	case "queuedDL", "pausedDL", "stoppedDL", "checkingDL", "checkingResumeData", "moving", "allocating":
		return true
	}
	return false
}

// usenetPulse remembers for a little while whether SABnzbd is downloading (many torrents ask the same thing).
type usenetPulse struct {
	mu   sync.Mutex
	at   time.Time
	busy bool
}

// torrentsConnected: this qBittorrent has a way out to the other peers. While its VPN is down nothing can arrive, and
// that is no torrent's fault. (Many torrents ask the same thing: the answer is kept for half a minute.)
func (c *Ctx) torrentsConnected(client string) bool {
	c.torrents.mu.Lock()
	seen := c.torrents.link[client]
	c.torrents.mu.Unlock()
	if time.Since(seen.at) <= 30*time.Second {
		return !seen.down
	}
	seen = torrentLink{time.Now(), !c.qbitFor(client).Connected()}
	c.torrents.mu.Lock()
	defer c.torrents.mu.Unlock()
	if c.torrents.link == nil {
		c.torrents.link = map[string]torrentLink{}
	}
	c.torrents.link[client] = seen
	return !seen.down
}

type torrentLink struct {
	at   time.Time
	down bool
}

// usenetBusy: SABnzbd is receiving data right now, so a silent torrent is probably only being left behind.
func (c *Ctx) usenetBusy() bool {
	cfg := c.Config()
	if !config.Bool(cfg, "sabnzbd.enabled") || config.Str(cfg, "sabnzbd.url") == "" {
		return false
	}
	c.pulse.mu.Lock()
	defer c.pulse.mu.Unlock()
	if time.Since(c.pulse.at) > 30*time.Second {
		c.pulse.at, c.pulse.busy = time.Now(), c.sab().Downloading()
	}
	return c.pulse.busy
}

// torrentToWrite is what the torrents already started still have to write on the drive, in GB.
func (c *Ctx) torrentToWrite() float64 {
	cfg := c.Config()
	var total float64
	for _, client := range TorrentClients(cfg) {
		cat := ownCategory(config.Str(cfg, qbitSection(client)+".category"))
		if cat == "" {
			continue
		}
		list, err := c.qbitFor(client).Torrents(cat)
		if err != nil {
			continue
		}
		for _, t := range list {
			if t.Progress < 1 {
				total += float64(t.Size) * (1 - t.Progress) / GB
			}
		}
	}
	return total
}
