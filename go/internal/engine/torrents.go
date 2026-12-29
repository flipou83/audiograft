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
	"errors"
	"fmt"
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
		if i > 0 {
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
	mu   sync.Mutex
	used int
	link map[string]torrentLink // the way out of each qBittorrent, a moment ago
}

// torrentSlots is how many torrents are downloaded at the same time (0 = as many as wanted).
func torrentSlots(cfg config.Map) int { return max(0, config.Int(cfg, "download.torrent_slots")) }

// takeTorrentSlot waits for a place in the torrent line and returns the function that gives it back (safe to call twice).
// wait is called while waiting; a cancel passes through it. With force, the place is taken at once (a torrent that is
// already downloading, picked up after a restart).
func (c *Ctx) takeTorrentSlot(force bool, wait func()) (release func()) {
	for {
		n := c.torrentPlaces()
		c.torrents.mu.Lock()
		if force || n == 0 || c.torrents.used < n {
			c.torrents.used++
			c.torrents.mu.Unlock()
			var once sync.Once
			return func() {
				once.Do(func() {
					c.torrents.mu.Lock()
					c.torrents.used--
					c.torrents.mu.Unlock()
				})
			}
		}
		c.torrents.mu.Unlock()
		wait()
		c.sleep(5 * time.Second)
	}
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

// cutOff: the qBittorrent of this torrent has had no way out to the Internet for hours, while the other one has. The
// version is good: it is only taken again by the other one.
type cutOff struct{ DownloadError }

// cutTooLong adds up the time without a way out, and says when the other client should take the torrent over: after
// three hours, or a day when more than half of it has already arrived.
func (c *Ctx) cutTooLong(w *torrentWatch, client string, progress float64) error {
	if !w.last.IsZero() {
		w.cut += time.Since(w.last)
	}
	limit := 3 * time.Hour
	if progress > 0.5 {
		limit = 24 * time.Hour
	}
	if w.cut < limit {
		return nil
	}
	for _, other := range TorrentClients(c.Config()) {
		if other == client {
			continue
		}
		q := c.qbitFor(other)
		if _, err := q.Version(); err == nil && q.Connected() {
			return &cutOff{DownloadError{fmt.Sprintf("its qBittorrent has had no way out to the Internet for %.0f h (VPN?)", w.cut.Hours())}}
		}
	}
	return nil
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
