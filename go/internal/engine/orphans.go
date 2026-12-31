//go:build cgo

package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
)

// The orphans of the download folders: what a download left behind and nobody will ever use. Radarr and Sonarr do not
// look at their download folders: a failed import, a torrent removed by hand, a half-deleted folder stay there for good.
//
// A file or a folder is an orphan when it has not moved for three days and nobody claims it: no torrent of the download
// programs, no job of SABnzbd, no line of Radarr/Sonarr. Only the folders where their own downloads really arrive are
// looked at. If one of the programs does not answer, nothing is said.
//
// Without the box ticked they are only counted. With it, they are put aside in a folder next to them; they are deleted
// after a number of days only when the person has set one.

const (
	orphanKey  = "orphans"
	orphanAge  = 3 * 86400
	orphanDir  = "_audiograft_orphans"
	orphanList = 200
)

// Orphans is what was found, for the page and the journal.
type Orphans struct {
	Last  float64      `json:"last"`
	Dirs  []string     `json:"dirs"` // where the downloads of Radarr/Sonarr arrive (as Audiograft sees them)
	Now   []OrphanItem `json:"now"`
	GB    float64      `json:"gb"`
	Aside int          `json:"aside"`
	Freed float64      `json:"freed"`
	Lines []TidyLine   `json:"lines"`
}

// OrphanItem is one of them.
type OrphanItem struct {
	Path string  `json:"path"`
	GB   float64 `json:"gb"`
	Days float64 `json:"days"`
}

// OrphanState reads it.
func (c *Ctx) OrphanState() (o Orphans) { c.DB.KVGet(orphanKey, &o); return o }

func inside(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, strings.TrimRight(dir, "/")+"/")
}

// arrClients reads the download programs of Radarr and Sonarr: the categories they give to their downloads, and
// whether qBittorrent is one of them. known = false when one of them is a program Audiograft cannot ask.
func (c *Ctx) arrClients() (cats map[string]bool, qbit, known bool, err error) {
	cats, known = map[string]bool{}, true
	cfg := c.Config()
	for _, app := range []string{"radarr", "sonarr"} {
		if !config.Bool(cfg, app+".enabled") {
			continue
		}
		var raw json.RawMessage
		if err := c.Arr(app).Req("GET", "downloadclient", nil, nil, 0, &raw); err != nil {
			return nil, false, false, err
		}
		l, err := clients.ParseDownloadClients(raw)
		if err != nil {
			return nil, false, false, err
		}
		for _, x := range l {
			if !x.Enabled {
				continue
			}
			qbit = qbit || x.Kind == "qbittorrent"
			known = known && (x.Kind == "qbittorrent" || x.Kind == "sabnzbd" && config.Bool(cfg, "sabnzbd.enabled"))
			if x.Category != "" {
				cats[x.Category] = true
			}
		}
	}
	for _, own := range c.ownCategories() { // Audiograft keeps its own downloads clean itself
		delete(cats, own)
	}
	return cats, qbit, known, nil
}

func (c *Ctx) ownCategories() (out []string) {
	for _, k := range []string{"sabnzbd", "qbittorrent", "qbittorrent2"} {
		out = append(out, or(config.Str(c.Config(), k+".category"), "audiograft"))
	}
	return out
}

// folderSize adds up a file or a folder; newest is when anything in it last changed.
func folderSize(p string) (size int64, newest time.Time) {
	_ = filepath.Walk(p, func(_ string, fi os.FileInfo, err error) error {
		if err == nil {
			if !fi.IsDir() {
				size += fi.Size()
			}
			if fi.ModTime().After(newest) {
				newest = fi.ModTime()
			}
		}
		return nil
	})
	return size, newest
}

// findOrphans looks for them; an error = one of the programs did not answer, nothing can be said.
func (c *Ctx) findOrphans(o *Orphans) ([]OrphanItem, error) {
	cfg := c.Config()
	cats, qbit, known, err := c.arrClients()
	if err == nil && !known {
		err = errors.New("a download program that Audiograft cannot ask")
	}
	if err != nil || len(cats) == 0 {
		return nil, err
	}
	local := func(p string) string {
		return filepath.Clean(LocalPath(cfg, strings.ReplaceAll(p, `\`, "/"), "download"))
	}
	var claimed []string
	dirs := map[string]bool{}
	for _, d := range o.Dirs {
		dirs[d] = true
	}
	names := map[string]bool{} // what Radarr/Sonarr is still busy with
	for _, app := range []string{"radarr", "sonarr"} {
		if !config.Bool(cfg, app+".enabled") {
			continue
		}
		l, err := c.arrQueue(app)
		if err != nil {
			return nil, err
		}
		for _, p := range l {
			names[p.title] = true
			if p.output != "" {
				claimed = append(claimed, local(p.output))
			}
		}
		var roots []map[string]any // never a folder of the library
		if err := c.Arr(app).Req("GET", "rootfolder", nil, nil, 0, &roots); err != nil {
			return nil, err
		}
		for _, r := range roots {
			claimed = append(claimed, filepath.Clean(c.Local(jstr(r, "path"))))
		}
	}
	for _, section := range []string{torrentMain, torrentBackup} {
		if section == torrentMain && !qbit || section == torrentBackup && config.Str(cfg, "qbittorrent2.url") == "" {
			continue
		}
		l, err := c.qbitFor(section).All()
		if err != nil {
			return nil, err
		}
		more, err := c.qbitFor(section).Categories()
		if err != nil {
			return nil, err
		}
		for _, x := range more {
			names[x] = true // the folder of a category
		}
		for _, t := range l {
			p := t.ContentPath
			if p == "" {
				p = t.SavePath + "/" + t.Name
			}
			claimed = append(claimed, local(p), local(t.SavePath+"/"+t.Name))
			if cats[t.Category] && t.SavePath != "" {
				dirs[local(t.SavePath)] = true
			}
		}
	}
	if config.Bool(cfg, "sabnzbd.enabled") {
		s := clients.NewSAB(config.Str(cfg, "sabnzbd.url"), config.Str(cfg, "sabnzbd.api_key"))
		more, err := s.Categories()
		if err != nil {
			return nil, err
		}
		for _, x := range more {
			names[x] = true
		}
		l, err := s.AllJobs("")
		if err != nil {
			return nil, err
		}
		for _, j := range l {
			if j.Where == "queue" {
				names[j.Name] = true
			}
			if j.Path == nil || *j.Path == "" {
				continue
			}
			p := local(*j.Path)
			if filepath.Ext(p) != "" && slices.Contains(MuxExt, strings.ToLower(filepath.Ext(p))) {
				p = filepath.Dir(p)
			}
			mine := cats[j.Cat]
			if mine {
				dirs[filepath.Dir(p)] = true
			}
			if !mine || j.Done == nil || Now()-*j.Done < orphanAge { // the download of somebody else is never an orphan
				claimed = append(claimed, p)
			}
		}
	}
	for _, own := range []string{"download.work_dir", "after.work_dir", "after.backup_dir", "after.archive_dir"} {
		if p := config.Str(cfg, own); p != "" {
			claimed = append(claimed, filepath.Clean(p))
		}
	}
	if d := c.Disk(); d != nil && d.Path != "" { // Audiograft's own folder (unless only the one above it is known)
		if own := filepath.Clean(d.Path); !anyInside(dirs, own) {
			claimed = append(claimed, own)
		}
	}
	for _, own := range c.ownCategories() {
		names[own] = true
	}
	o.Dirs = o.Dirs[:0]
	var out []OrphanItem
	for d := range dirs {
		fi, err := os.Stat(d)
		if err != nil || !fi.IsDir() || strings.Count(d, "/") < 2 { // never "/" nor "/downloads" itself
			continue
		}
		if slices.ContainsFunc(claimed, func(p string) bool { return inside(d, p) }) {
			continue // the folder itself belongs to somebody
		}
		o.Dirs = append(o.Dirs, d)
		ents, err := os.ReadDir(d)
		if err != nil {
			return nil, err
		}
		for _, e := range ents {
			p := filepath.Join(d, e.Name())
			if strings.HasPrefix(e.Name(), ".") || e.Name() == orphanDir || dirs[p] || names[e.Name()] || names[strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))] {
				continue
			}
			if slices.ContainsFunc(claimed, func(x string) bool { return inside(x, p) || inside(p, x) }) {
				continue
			}
			if anyInside(dirs, p) { // the folder of another category
				continue
			}
			size, newest := folderSize(p)
			if age := time.Since(newest); !newest.IsZero() && age > orphanAge*time.Second { // (no date: it has just left)
				out = append(out, OrphanItem{p, float64(size) / 1e9, age.Hours() / 24})
			}
		}
	}
	sort.Strings(o.Dirs)
	sort.Slice(out, func(i, j int) bool { return out[i].GB > out[j].GB })
	return out, nil
}

func anyInside(dirs map[string]bool, p string) bool {
	for d := range dirs {
		if inside(d, p) {
			return true
		}
	}
	return false
}

func (w *Worker) orphanLoop() {
	c := w.c
	for wait := 40 * time.Minute; ; wait = time.Hour {
		select {
		case <-w.stop:
			return
		case <-time.After(wait):
		}
		if w.Draining() || Now()-c.OrphanState().Last < 20*3600 {
			continue
		}
		w.orphansNow()
	}
}

func (w *Worker) orphansNow() {
	if !w.orphaning.CompareAndSwap(false, true) {
		return
	}
	defer w.orphaning.Store(false)
	defer func() {
		if r := recover(); r != nil {
			w.c.Warn("", "orphans of the download folders: %v", r)
		}
	}()
	w.orphanRound()
}

func (w *Worker) orphanRound() {
	c := w.c
	cfg := c.Config()
	o := c.OrphanState()
	l, err := c.findOrphans(&o)
	if err != nil {
		return // one of the programs is away: another time
	}
	say := func(format string, a ...any) {
		s := fmt.Sprintf(format, a...)
		c.Logf("", "%s", s)
		o.Lines = append(o.Lines, TidyLine{Now(), s})
		o.Lines = o.Lines[max(0, len(o.Lines)-50):]
	}
	if config.Bool(cfg, "orphans.on") {
		kept := l[:0]
		for _, x := range l {
			to := filepath.Join(filepath.Dir(x.Path), orphanDir)
			if os.MkdirAll(to, 0o775) != nil {
				kept = append(kept, x)
				continue
			}
			dst := filepath.Join(to, filepath.Base(x.Path))
			if exists(dst) {
				dst += time.Now().Format(".20060102-150405")
			}
			if os.Rename(x.Path, dst) != nil {
				kept = append(kept, x)
				continue
			}
			now := time.Now()
			_ = os.Chtimes(dst, now, now) // its days are counted from here
			o.Aside++
			say("'%s' (%.1f GB) belonged to no download any more: put aside", short(filepath.Base(x.Path), 110), x.GB)
		}
		l = kept
	}
	if days := config.Float(cfg, "orphans.delete_days"); days > 0 {
		if c.roomWanted() { // the room is needed: one day aside is enough
			days = min(days, 1)
		}
		for _, d := range o.Dirs {
			ents, _ := os.ReadDir(filepath.Join(d, orphanDir))
			for _, e := range ents {
				p := filepath.Join(d, orphanDir, e.Name())
				fi, err := e.Info()
				if err != nil || time.Since(fi.ModTime()).Hours() < days*24 {
					continue
				}
				size, _ := folderSize(p)
				if os.RemoveAll(p) == nil {
					o.Freed += float64(size) / 1e9
					say("'%s' was aside for %.0f days: deleted, %.1f GB freed", short(e.Name(), 110), days, float64(size)/1e9)
				}
			}
		}
	}
	o.GB = 0
	for _, x := range l {
		o.GB += x.GB
	}
	o.Now, o.Last = l[:min(len(l), orphanList)], Now()
	c.DB.KVSet(orphanKey, o)
}

// OrphanText is its part of the journal.
func (c *Ctx) OrphanText() string {
	o := c.OrphanState()
	if o.Last == 0 {
		return "ORPHANS of the download folders: not looked at yet\n"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "ORPHANS of the download folders (%s): %d now, %.1f GB; put aside since the beginning: %d; %.1f GB deleted\n", strings.Join(o.Dirs, ", "), len(o.Now), o.GB, o.Aside, o.Freed)
	for _, x := range o.Now[:min(20, len(o.Now))] {
		fmt.Fprintf(&b, "  %.1f GB, %.0f days: %s\n", x.GB, x.Days, x.Path)
	}
	return b.String()
}
