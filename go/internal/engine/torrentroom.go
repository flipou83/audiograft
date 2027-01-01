//go:build cgo

package engine

import (
	"slices"
	"sync/atomic"
	"time"

	"github.com/flipou83/audiograft/internal/config"
)

// SABnzbd pauses itself when its drive is nearly full; qBittorrent fills it to the last byte. So when less than half of
// the space to keep free is left (100 GB of 200), the torrents that are downloading are paused, whoever asked for them.
// Nothing is removed, what is shared goes on being shared, and those paused here, only those, start again once there is
// room.

const kvTorrentsPaused = "torrents_paused_for_room" // client -> hashes

type torrentRoom struct {
	busy atomic.Bool
	next atomic.Int64
	told atomic.Bool // whether SABnzbd starts again by itself was looked at
}

var torrentsLoading = []string{"downloading", "forcedDL", "stalledDL", "metaDL", "forcedMetaDL", "queuedDL"}

// guardTorrents looks once a minute, beside the rest: qBittorrent may take its time to answer.
func (c *Ctx) guardTorrents() {
	if time.Now().Unix() < c.pausing.next.Load() || !c.pausing.busy.CompareAndSwap(false, true) {
		return
	}
	c.pausing.next.Store(time.Now().Unix() + 60)
	go func() {
		defer c.pausing.busy.Store(false)
		c.torrentsForRoom()
		c.watchClients()
		c.sabStartsAgain()
		if c.trialIsDue() {
			_ = c.TryLoaders()
		}
	}()
}

func (c *Ctx) torrentsForRoom() {
	d := c.Disk()
	if d == nil || d.KeepGB <= 0 {
		return
	}
	limit := d.KeepGB / 2
	paused := map[string][]string{}
	c.DB.KVGet(kvTorrentsPaused, &paused)
	wished := config.At(c.Config(), "download.pause_torrents") != false
	switch {
	case wished && d.FreeGB < limit:
		for _, client := range TorrentClients(c.Config()) {
			q := c.torrentFor(client)
			if free := q.FreeGB(); free != nil && *free >= limit { // it writes to another drive
				continue
			}
			all, err := q.All()
			if err != nil {
				continue
			}
			var l []string
			for _, t := range all { // (one that was started again by hand is left alone)
				if t.Progress < 1 && slices.Contains(torrentsLoading, t.State) && !slices.Contains(paused[client], t.Hash) {
					l = append(l, t.Hash)
				}
			}
			if len(l) == 0 {
				continue
			}
			paused[client] = append(paused[client], l...)
			c.DB.KVSet(kvTorrentsPaused, paused) // before, not after: a program that stops here must still start them again
			if err := q.Pause(l); err != nil {
				c.Warn("", "The torrents could not be paused although the drive is nearly full: %v", err)
				paused[client] = paused[client][:len(paused[client])-len(l)]
				c.DB.KVSet(kvTorrentsPaused, paused)
				continue
			}
			c.Warn("", "Download drive: %.0f GB free. %d torrents are paused; they start again by themselves once there is room", d.FreeGB, len(l))
		}
	case (!wished || d.FreeGB >= 1.25*limit) && len(paused) > 0:
		for client, l := range paused {
			if _, here := loaderAt(c.Config(), client); !here { // taken out since
				delete(paused, client)
				continue
			}
			q := c.torrentFor(client)
			all, err := q.All()
			if err != nil {
				continue // asked again in a minute
			}
			n, failed := 0, false
			for _, t := range all {
				if slices.Contains(l, t.Hash) && (t.State == "stoppedDL" || t.State == "pausedDL") {
					if q.Resume(t.Hash) != nil {
						failed = true
						continue
					}
					n++
				}
			}
			if failed {
				continue
			}
			delete(paused, client)
			if n > 0 {
				c.Logf("", "Download drive: %.0f GB free again, %d torrents start again", d.FreeGB, n)
			}
		}
		if len(paused) == 0 {
			c.DB.KVDel(kvTorrentsPaused)
		} else {
			c.DB.KVSet(kvTorrentsPaused, paused)
		}
	}
}

// sabStartsAgain says once, after each start, when SABnzbd would stay paused for ever after a full drive.
func (c *Ctx) sabStartsAgain() {
	if c.pausing.told.Load() {
		return
	}
	for _, l := range UsenetLoaders(c.Config()) {
		again, err := c.usenetFor(l.ID).StartsAgain()
		if err != nil {
			return
		}
		c.pausing.told.Store(true)
		if again {
			c.Logf("", "%s pauses when its drive is full, and starts again by itself", l.Name)
		} else {
			c.Warn("", "%s pauses when its drive is full but does not start again by itself: turn on 'Auto resume' in its settings, page Folders", l.Name)
		}
	}
}
