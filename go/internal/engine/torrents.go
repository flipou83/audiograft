//go:build cgo

package engine

// Torrents are much slower than Usenet, so they are handled on their own:
//   - two qBittorrent can be set up: the main one, and a backup used when the main one does not answer;
//   - they have their own line (download.torrent_slots at once), and a file that only waits for torrents does not take
//     one of the Usenet download places;
//   - a torrent that does not move, or would take too long, is dropped with its files (see WaitDone).

import (
	"errors"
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

// qbit is the main torrent client.
func (c *Ctx) qbit() *clients.QBit { return c.qbitFor(torrentMain) }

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
func (c *Ctx) pickTorrentClient() (string, error) {
	cfg := c.Config()
	list := TorrentClients(cfg)
	if len(list) == 1 {
		return list[0], nil // nothing to choose: its own error message will tell what is wrong
	}
	for i, client := range list {
		if _, err := qbitFrom(cfg, qbitSection(client)).Version(); err == nil {
			if i > 0 {
				c.Log("", "The main qBittorrent does not answer: the backup one takes this torrent", "warn")
			}
			return client, nil
		}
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
}

// torrentSlots is how many torrents are downloaded at the same time.
func torrentSlots(cfg config.Map) int {
	n := config.Int(cfg, "download.torrent_slots")
	if n <= 0 {
		n = 2
	}
	return min(n, 8)
}

// takeTorrentSlot waits for a place in the torrent line and returns the function that gives it back (safe to call twice).
// wait is called while waiting; a cancel passes through it. With force, the place is taken at once (a torrent that is
// already downloading, picked up after a restart).
func (c *Ctx) takeTorrentSlot(force bool, wait func()) (release func()) {
	for {
		c.torrents.mu.Lock()
		if force || c.torrents.used < torrentSlots(c.Config()) {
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
