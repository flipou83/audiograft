//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/flipou83/audiograft/internal/config"
)

// The janitor keeps the download drive from filling up, by itself. Everything Audiograft downloads is written down
// (table downloads). The janitor looks at what is really in SABnzbd / qBittorrent (only Audiograft's own category: never
// what Radarr/Sonarr downloaded) and on disk, and removes whatever is no longer needed.
const (
	grace    = 30 * 60  // a download is left alone for its first 30 minutes, whatever happens (it was just added)
	busyKeep = 2 * 3600 // a finished job of a file being worked on is kept 2 hours, unless a kept version needs it
	minAge   = 15 * 60  // a finished job is left alone for 15 minutes (something may still be reading it)
)

// firstSeen remembers when the janitor first saw a job it does not know (not in Audiograft's list): such a job is
// removed only if it is still there, still unknown, after the grace time. Used under sweepLock.
var firstSeen = map[clientID]float64{}

var sweepLock sync.Mutex

// sharedCategories may be used by Radarr/Sonarr (or anyone else): the janitor never cleans these.
var sharedCategories = map[string]bool{"": true, "*": true, "default": true, "movies": true, "movie": true, "tv": true, "tv-sonarr": true,
	"radarr": true, "sonarr": true, "radarr-movies": true, "series": true}

func ownCategory(name string) string {
	c := strings.TrimSpace(name)
	if sharedCategories[strings.ToLower(c)] {
		return ""
	}
	return c
}

type clientID struct{ client, id string }

// sameDownload lists the client names a download may be written down under: a torrent hash means the same download
// whichever of the two qBittorrent it was noted with.
func sameDownload(client string) []string {
	if isTorrent(client) {
		return []string{torrentMain, torrentBackup}
	}
	return []string{client}
}

func (c *Ctx) needed() (need map[clientID]bool, busy map[string]bool) {
	need, busy = c.heldDownloads(), map[string]bool{} // what a running job holds is needed, however long its work takes
	newest := map[string]map[string]Dl{}              // file -> release -> its last download still written down as wanted
	for _, r := range c.DB.DlRows() {
		if r.IsReleased || r.ItemKey == "" || r.GUID == "" {
			continue
		}
		if newest[r.ItemKey] == nil {
			newest[r.ItemKey] = map[string]Dl{}
		}
		if o, ok := newest[r.ItemKey][r.GUID]; !ok || r.Started > o.Started {
			newest[r.ItemKey][r.GUID] = r
		}
	}
	// "ready" files hold the versions their preparation downloaded and kept, until the download step uses them
	for _, it := range c.DB.ItemsWithStatus("running", "queued", "ready", "awaiting_approval") {
		// the versions this file downloaded and kept (to measure them) are written down with its releases
		for _, r := range c.DB.ListReleases(it.Key) {
			if cc := viewOf(r).Cache; cc != nil {
				var h Handle
				if json.Unmarshal(cc.Handle, &h) == nil && h.ID != "" {
					need[clientID{h.Client, h.ID}] = true
				}
			}
		}
		if it.Status != "awaiting_approval" {
			busy[it.Key] = true
			// Before its job runs (after a restart, or while it waits in line) nothing says yet what a file needs: the last
			// download of each version is kept, however old it is, or a torrent of three days would be thrown away just before
			// being picked up again. A running job says itself what it holds.
			if dls := newest[it.Key]; len(dls) > 0 && !c.holding(it.Key) {
				tried := c.DB.TriedGuids(it.Key)
				for g, r := range dls {
					if !tried[g] {
						need[clientID{r.Client, r.ID}] = true
					}
				}
			}
		}
		if it.Plan != "" { // the plan lists the downloads the assembly will use: queued, running or waiting for approval
			var p struct {
				Downloads []struct {
					Handle Handle `json:"handle"`
				} `json:"downloads"`
			}
			if json.Unmarshal([]byte(it.Plan), &p) == nil {
				for _, d := range p.Downloads {
					need[clientID{d.Handle.Client, d.Handle.ID}] = true
				}
			}
		}
	}
	return
}

func (c *Ctx) libraryPaths(cfg config.Map) []string {
	var out []string
	for _, it := range c.DB.ListItems() {
		if p, err := filepath.Abs(LocalPath(cfg, it.Path, "arr")); err == nil {
			out = append(out, p)
		}
	}
	return out
}

// safeRoot: never remove anything that is, or contains, a file of your library.
func safeRoot(root string, lib []string) bool {
	root, _ = filepath.Abs(root)
	n := 0
	for _, p := range strings.Split(root, string(os.PathSeparator)) {
		if p != "" {
			n++
		}
	}
	if n < 3 {
		return false
	}
	for _, p := range lib {
		if p == root || strings.HasPrefix(p, root+string(os.PathSeparator)) {
			return false
		}
	}
	return true
}

// inUse says whether a path is one of those held, holds one of them, or lies inside one.
func inUse(hold map[string]bool, p string) bool {
	p = filepath.Clean(p)
	sep := string(os.PathSeparator)
	for k := range hold {
		if k == p || strings.HasPrefix(k, p+sep) || strings.HasPrefix(p, k+sep) {
			return true
		}
	}
	return false
}

// Sweep is one cleanup pass; safe to call from several places (one sweep at a time). Returns what was removed.
func (c *Ctx) Sweep(startup, aggressive, dry bool) []string {
	if !sweepLock.TryLock() {
		return nil
	}
	defer sweepLock.Unlock()
	return c.sweep(startup, aggressive, dry)
}

func (c *Ctx) sweep(startup, aggressive, dry bool) []string {
	cfg, now := c.Config(), Now()
	var done []string
	if startup && !dry {
		c.RecoverInterruptedSwaps() // first, make sure no film is missing from the library
	}
	// when the drive is nearly full, less time is left to what nobody uses (what a job holds is never touched)
	grace, busyKeep, minAge, leftAge := float64(grace), float64(busyKeep), float64(minAge), 1800.0
	if aggressive && c.diskLow() {
		grace, busyKeep, minAge, leftAge = 600, 900, 120, 600
	}
	errs := c.DB.ReadErrors()
	need, busy := c.needed()
	rows := map[clientID]Dl{}
	for _, r := range c.DB.DlRows() {
		rows[clientID{r.Client, r.ID}] = r
	}
	lib := c.libraryPaths(cfg)
	if c.DB.ReadErrors() != errs { // "nothing is needed" would be false: the database did not answer
		c.Warn("", "disk cleanup: the database could not be read completely, nothing is removed this time")
		return nil
	}
	// A download is kept only while a worker needs it: its file is being prepared, downloaded or assembled, or it waits
	// for your approval. Anything else, queued or finished, is a leftover and goes (after the grace time above).
	// fin: when the job finished (0 = not yet); queued: it is still in the download client's queue
	protected := func(client, id string, fin float64, queued bool) bool {
		k := clientID{client, id}
		for _, name := range sameDownload(client) { // the main and backup torrent clients may have been swapped
			if need[clientID{name, id}] {
				return true
			}
		}
		r, ok := rows[k]
		if !ok && client == torrentBackup {
			r, ok = rows[clientID{torrentMain, id}]
		} else if !ok && client == torrentMain {
			r, ok = rows[clientID{torrentBackup, id}]
		}
		if ok {
			if r.IsReleased {
				return false
			}
			if now-r.Started < grace {
				return true
			}
			if !busy[r.ItemKey] {
				return false
			}
			// a file that keeps failing is downloaded again at each try and leaves a finished job each time: a finished
			// job is kept for the file's work only for a few hours (what a file still needs is in `need`)
			switch {
			case queued:
				return true
			case fin > 0:
				return now-fin < busyKeep
			}
			return now-r.Started < 6*3600
		}
		first, seen := firstSeen[k]
		if !seen {
			firstSeen[k] = now
			return true
		}
		return now-first < grace
	}
	oldEnough := func(client, id string, finished float64) bool {
		if r, ok := rows[clientID{client, id}]; ok && r.IsReleased {
			return true
		}
		return finished == 0 || now-finished > minAge // still in the queue, or finished a while ago
	}
	// The folders and files that must not be touched on the disk: those of the downloads still needed, and those the
	// download clients still list. A written-down place can be a FILE inside its folder (SABnzbd gives the file itself for
	// a single-file job): the folder around it is then in use too.
	hold := map[string]bool{}
	use := func(p string) {
		if p != "" {
			hold[filepath.Clean(p)] = true
		}
	}
	for _, r := range c.DB.DlRows() {
		if r.Root != "" && protected(r.Client, r.ID, 0, false) {
			use(r.Root)
		}
	}
	unpacking := false // SABnzbd has an unfinished job: a folder "_UNPACK_..." may be the one it is writing in
	blind := false     // a client that did not answer: what it holds is unknown, so no unknown folder is removed this time
	drop := func(client, id, label string) (gone bool) {
		held := c.heldDownloads() // last look, right before deleting: a job may have taken it since this pass began
		for _, name := range sameDownload(client) {
			if held[clientID{name, id}] {
				return false
			}
		}
		if dry {
			done = append(done, "[would remove] "+label)
			return false
		}
		if len(c.DeleteDownloads([]Handle{{Client: client, ID: id}}, "disk cleanup (janitor): "+short(label, 60))) > 0 {
			return false
		}
		delete(firstSeen, clientID{client, id})
		done = append(done, label)
		return true
	}
	// 1) what the download clients still hold in Audiograft's own category
	if cat := ownCategory(config.Str(cfg, "sabnzbd.category")); config.Bool(cfg, "sabnzbd.enabled") && config.Str(cfg, "sabnzbd.url") != "" && cat != "" {
		jobs, err := c.sab().Jobs(cat)
		blind = blind || err != nil
		for _, j := range jobs {
			unpacking = unpacking || j.Done == nil // in the queue, or finished downloading and being repaired / unpacked
			fin, path := 0.0, ""
			if j.Done != nil {
				fin = *j.Done
			}
			if j.Path != nil && *j.Path != "" {
				path = resolveFolder(c.DownloadLocal(*j.Path))
			}
			if !protected("sab", j.ID, fin, j.Where == "queue") && oldEnough("sab", j.ID, fin) {
				name := j.Name
				if name == "" {
					name = j.ID
				}
				if drop("sab", j.ID, "SABnzbd: "+short(name, 70)) {
					continue
				}
			}
			use(path)
		}
	}
	for _, client := range TorrentClients(cfg) {
		cat := ownCategory(config.Str(cfg, qbitSection(client)+".category"))
		if cat == "" {
			continue
		}
		ts, err := c.qbitFor(client).Torrents(cat)
		if err != nil {
			// (the address is filled in even for someone who has no qBittorrent: it only matters when a torrent of ours
			// is written down as being there)
			for k, r := range rows {
				blind = blind || (isTorrent(k.client) && !r.IsReleased)
			}
			continue
		}
		for _, t := range ts {
			path := ""
			if t.ContentPath != "" {
				path = resolveFolder(c.DownloadLocal(t.ContentPath))
			}
			if protected(client, t.Hash, t.CompletionOn, t.CompletionOn <= 0) {
				use(path)
				continue
			}
			fin := 0.0
			if t.CompletionOn > 0 {
				fin = t.CompletionOn
			}
			if oldEnough(client, t.Hash, fin) {
				name := t.Name
				if name == "" {
					name = t.Hash
				}
				if drop(client, t.Hash, "qBittorrent: "+short(name, 70)) {
					continue
				}
			}
			use(path)
		}
	}
	// 2) folders left on the disk although the client forgot the job
	var fetching []string // releases being fetched (again): the folder of that name may be the new one
	for _, r := range c.DB.DlRows() {
		if !r.IsReleased && protected(r.Client, r.ID, 0, false) {
			fetching = append(fetching, r.Title)
		}
	}
	for _, r := range c.DB.DlRows() {
		if protected(r.Client, r.ID, 0, false) {
			continue
		}
		exists := false
		if r.Root != "" {
			_, err := os.Stat(r.Root)
			exists = err == nil
		}
		if exists && r.IsReleased && slices.ContainsFunc(fetching, func(t string) bool { return sameRelease(t, r.Title) }) {
			continue
		}
		if exists && inUse(hold, r.Root) {
			continue // the same place belongs to a download still there (the same release fetched again, for example)
		}
		if exists {
			if !r.IsReleased && now-r.Started < grace {
				continue
			}
			if !safeRoot(r.Root, lib) {
				continue
			}
			if dry {
				done = append(done, "[would remove] disk: "+short(filepath.Base(r.Root), 70))
				continue
			}
			t := r.Title
			if t == "" {
				t = filepath.Base(r.Root)
			}
			c.DB.AddHistory(r.ItemKey, "download_removed", fmt.Sprintf("%s | folder removed by the disk cleanup (janitor) | by janitor", short(t, 90)))
			if err := os.RemoveAll(r.Root); err != nil {
				continue
			}
			done = append(done, "disk: "+short(filepath.Base(r.Root), 70))
		}
		if !r.IsReleased && !dry {
			c.DB.DlRelease(r.Client, r.ID)
		}
		if !exists && r.IsReleased && now-r.Released > 3*86400 && !dry {
			c.DB.DlForget(r.Ref)
		}
	}
	// 2b) leftovers in Audiograft's OWN download folder (the folder named like its category) that no job needs any more,
	// even when the database no longer knows them (an old run, a failed unpack, a duplicate folder). Never anything else.
	cats := map[string]bool{}
	for _, k := range []string{"sabnzbd.category", "qbittorrent.category", "qbittorrent2.category"} {
		if cat := ownCategory(config.Str(cfg, k)); cat != "" {
			cats[strings.ToLower(cat)] = true
		}
	}
	dirs := map[string]bool{}
	if old, ok := config.At(cfg, "after.cleanup_dirs").([]any); ok {
		for _, d := range old {
			if str, ok := d.(string); ok && str != "" {
				dirs[str] = true
			}
		}
	}
	known := len(dirs)
	for _, r := range c.DB.DlRows() {
		if r.Root == "" {
			continue
		}
		// the category folder is the parent of the job folder, or its grandparent when the place written down is a file
		up := []string{filepath.Dir(filepath.Clean(r.Root))}
		if fi, err := os.Stat(r.Root); err == nil && !fi.IsDir() || err != nil && isVideo(r.Root) {
			up = append(up, filepath.Dir(up[0]))
		}
		for _, d := range up {
			if cats[strings.ToLower(filepath.Base(d))] {
				dirs[d] = true
			}
		}
	}
	if len(dirs) != known && !dry {
		var l []any
		for d := range dirs {
			l = append(l, d)
		}
		_ = c.Cfg.Update(config.Map{"after": config.Map{"cleanup_dirs": l}})
	}
	for dir := range dirs {
		ents, err := os.ReadDir(dir)
		if err != nil || len(cats) == 0 || !cats[strings.ToLower(filepath.Base(dir))] {
			continue
		}
		for _, e := range ents {
			p := filepath.Join(dir, e.Name())
			fi, err := e.Info()
			if err != nil || blind || inUse(hold, p) || now-float64(fi.ModTime().UnixNano())/1e9 < leftAge {
				continue
			}
			if !safeRoot(p, lib) || (unpacking && strings.HasPrefix(e.Name(), "_UNPACK_")) {
				continue
			}
			if dry {
				done = append(done, "[would remove] leftover: "+short(e.Name(), 70))
				continue
			}
			if os.RemoveAll(p) == nil {
				c.DB.AddHistory("", "download_removed", fmt.Sprintf("%s | leftover folder removed by the disk cleanup (janitor) | by janitor", short(e.Name(), 90)))
				done = append(done, "leftover: "+short(e.Name(), 70))
			}
		}
	}
	// 3) half-assembled files in the work folder
	if work := strings.TrimSpace(config.Str(cfg, "after.work_dir")); work != "" {
		if ents, err := os.ReadDir(work); err == nil {
			for _, e := range ents {
				p := filepath.Join(work, e.Name())
				fi, err := e.Info()
				key, _, tmp := strings.Cut(e.Name(), ".audiograft-tmp")
				if err != nil || e.IsDir() || !tmp || busy[key] {
					continue // (each file is judged by its own name: there are always other files at work)
				}
				if startup || now-float64(fi.ModTime().UnixNano())/1e9 > 3600 {
					if os.Remove(p) == nil {
						done = append(done, "work folder: "+short(e.Name(), 70))
					}
				}
			}
		}
	}
	// 4) extracted sound nobody has used for three weeks
	if !dry {
		stashAge := 21 * 24 * time.Hour
		if aggressive && c.diskLow() {
			stashAge = 24 * time.Hour
		}
		for _, it := range c.DB.ItemsWithStatus("awaiting_approval") {
			busy[it.Key] = true
		}
		done = append(done, c.sweepStash(stashAge, busy)...)
	}
	if len(done) > 0 && !dry {
		more := ""
		if len(done) > 3 {
			more = " ..."
		}
		c.Logf("", "Disk cleanup: %d leftover(s) removed (%s%s)", len(done), strings.Join(done[:min(3, len(done))], "; "), more)
		c.DB.AddHistory("", "cleanup", fmt.Sprintf("%d leftover download(s) removed", len(done)))
	}
	return done
}
