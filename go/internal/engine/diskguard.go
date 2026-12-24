//go:build cgo

package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/flipou83/audiograft/internal/config"
)

// The guard of the download drive. While less than the wanted space is free (download.keep_free_gb):
//   - no new file is started and no new version is downloaded; what is being assembled goes on, and gives its room back;
//   - the cleanup runs every minute and waits less before removing what nobody uses;
//   - when that is not enough, the versions kept for files that are only prepared are given up (they are downloaded again
//     when their turn comes).
//
// Work starts again once a little more than the limit is free, so that it does not stop and start all the time.

// DiskState is what the page shows of the download drive.
type DiskState struct {
	Path    string  `json:"path"`
	FreeGB  float64 `json:"free_gb"`
	TotalGB float64 `json:"total_gb"`
	KeepGB  float64 `json:"keep_gb"`
	Low     bool    `json:"low"`
	Since   float64 `json:"since,omitempty"`
}

type diskGuard struct {
	mu      sync.Mutex
	st      DiskState
	swept   float64 // last cleanup asked by the guard
	evicted float64
	stat    func(dir string) (free, total float64, ok bool) // tests
}

func statDrive(dir string) (free, total float64, ok bool) {
	var s syscall.Statfs_t
	if syscall.Statfs(dir, &s) != nil || s.Blocks == 0 {
		return 0, 0, false
	}
	return float64(s.Bavail) * float64(s.Bsize) / GB, float64(s.Blocks) * float64(s.Bsize) / GB, true
}

// Disk is the last state of the download drive (nil = its folder is not known yet).
func (c *Ctx) Disk() *DiskState {
	c.disk.mu.Lock()
	defer c.disk.mu.Unlock()
	if c.disk.st.Path == "" {
		return nil
	}
	s := c.disk.st
	return &s
}

func (c *Ctx) diskLow() bool { d := c.Disk(); return d != nil && d.Low }

// downloadFolder is a folder of the download drive that Audiograft sees.
func (c *Ctx) downloadFolder(cfg config.Map) string {
	var dirs []string
	if l, ok := config.At(cfg, "after.cleanup_dirs").([]any); ok {
		for _, d := range l {
			if s, ok := d.(string); ok && s != "" {
				dirs = append(dirs, s)
			}
		}
	}
	for _, r := range c.DB.DlRows() {
		if r.Root != "" {
			dirs = append(dirs, filepath.Dir(filepath.Dir(filepath.Clean(r.Root))))
			break
		}
	}
	for _, d := range dirs {
		if fi, err := os.Stat(d); err == nil && fi.IsDir() && len(filepath.Clean(d)) > 1 {
			return d
		}
	}
	return ""
}

// checkDisk measures the drive; it says whether a cleanup is wanted now.
func (c *Ctx) checkDisk() (sweep bool) {
	cfg := c.Config()
	dir := c.downloadFolder(cfg)
	stat := c.disk.stat
	if stat == nil {
		stat = statDrive
	}
	free, total, ok := 0.0, 0.0, false
	if dir != "" {
		free, total, ok = stat(dir)
	}
	now := Now()
	c.disk.mu.Lock()
	was := c.disk.st
	if !ok {
		c.disk.st = DiskState{}
		c.disk.mu.Unlock()
		return false
	}
	keep := min(config.Float(cfg, "download.keep_free_gb"), total*0.15) // a small drive must stay usable
	st := DiskState{Path: dir, FreeGB: free, TotalGB: total, KeepGB: keep, Low: was.Low, Since: was.Since}
	switch {
	case keep <= 0:
		st.Low = false
	case free < keep:
		st.Low = true
	case free >= keep*1.25, free >= keep && now-was.Since > 1800: // not at once at the limit itself: it would stop and start with each file
		st.Low = false
	}
	if st.Low != was.Low {
		st.Since = now
	}
	c.disk.st = st
	if st.Low && now-c.disk.swept >= 60 {
		c.disk.swept, sweep = now, true
	}
	evict := st.Low && now-st.Since > 180 && now-c.disk.evicted > 120
	if evict {
		c.disk.evicted = now
	}
	c.disk.mu.Unlock()
	if st.Low && !was.Low {
		c.Warn("", "Download drive: %.0f GB free, the limit is %.0f GB. Nothing new is downloaded; what is being assembled goes on and the cleanup makes room", free, keep)
	} else if was.Low && !st.Low {
		c.Logf("", "Download drive: %.0f GB free again, downloads start again", free)
	}
	if evict {
		c.giveUpPrepared()
	}
	return sweep
}

// giveUpPrepared removes the versions kept for ONE file that is only prepared, the one that holds the most.
func (c *Ctx) giveUpPrepared() {
	best, most := "", 0.0
	for _, it := range c.DB.ItemsWithStatus("ready") {
		gb := 0.0
		for _, r := range c.DB.ListReleases(it.Key) {
			if viewOf(r).Cache != nil {
				gb += float64(r.Size) / GB
			}
		}
		if gb > most && !c.holding(it.Key) {
			best, most = it.Key, gb
		}
	}
	if best != "" {
		c.Logf(best, "Its versions already downloaded (about %.0f GB) are removed: the download drive is nearly full. They are downloaded again when its turn comes", most)
		c.evictCache(best)
	}
}

// keepFree is the room a new download must leave.
func (c *Ctx) keepFree() float64 {
	if d := c.Disk(); d != nil {
		return d.KeepGB
	}
	return 0
}

func (d *DiskState) text() string {
	return fmt.Sprintf("Download drive nearly full (%.0f GB free, limit %.0f GB): making room before downloading again", d.FreeGB, d.KeepGB)
}
