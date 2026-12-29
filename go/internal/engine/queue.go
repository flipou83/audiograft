//go:build cgo

package engine

import (
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
)

// The waiting line of Radarr and Sonarr, kept free of what never ends by itself. Every five minutes:
//
//   - a torrent that has not received anything for hours: taken out, blocked, and another version is searched;
//   - "not an upgrade": blocked, and another one is searched (ten times at most per film and per week);
//   - "automatic import is not possible": the name of the file is compared with the film (its title, its other titles,
//     its year) or with the episode; when it is the right one and its score is not negative, it is imported; when it is
//     another one, it is blocked and another version is searched;
//   - a torrent that would take days at the speed of the last hours, that never receives its list of files, or that stops
//     on an error although it is started again: the same;
//   - a virus, a sample, an empty download: blocked, and another version is searched. The list of files of a torrent is
//     read as soon as it is known, before it is downloaded.
//
// What only the person can solve (a folder that cannot be found, a full disk) is left as it is and written down.
// Nothing of the library is ever deleted here: only downloads.

const (
	queueKey       = "arr_queue"
	queueRemovals  = 15       // per round
	queueSettle    = 4 * 60   // a problem must still be there at the next look
	queueArchive   = 2 * 3600 // an archive may still be unpacked by another program
	queueImportTry = 3
	queuePatience  = 3 * 86400
	queueProgress  = 5 << 20 // less than that between two looks is not "advancing"
	queueAway      = 15 * 60 // no look for longer than that: the program or Radarr/Sonarr was off, that time does not count
)

// QueueCare is what is known of the waiting line, for the page and the journal.
type QueueCare struct {
	Last     float64              `json:"last"`
	Seen     map[string]float64   `json:"seen"` // when each application last answered
	Imported int                  `json:"imported"`
	Refused  int                  `json:"refused"` // not an upgrade, wrong film, virus...
	Stalled  int                  `json:"stalled"`
	Waiting  int                  `json:"waiting"` // in the line now
	Lines    []TidyLine           `json:"lines"`
	Left     map[string]string    `json:"left"` // what needs the person: title -> why
	Known    map[string]*queued   `json:"known"`
	Searched map[string][]float64 `json:"searched"`
	Learned  Learned              `json:"learned"`
}

type queued struct {
	Left    float64 `json:"left"`  // bytes still to come
	Moved   float64 `json:"moved"` // when that last changed
	Kind    string  `json:"kind"`
	Since   float64 `json:"since"`
	Tries   int     `json:"tries"`
	Asked   float64 `json:"asked"`             // when the import was last asked
	Seen    bool    `json:"seen"`              // its list of files was looked at
	Error   int     `json:"error"`             // looks in a row with the torrent stopped on an error
	Checked bool    `json:"checked,omitempty"` // qBittorrent was asked to check what it had received
	From    float64 `json:"from"`              // the speed is measured since then...
	Then    float64 `json:"then"`              // ...when this much was still to come
	First   float64 `json:"first"`             // first look, while it was not finished yet
	Told    bool    `json:"told"`              // it needs the person
	Stage   string  `json:"stage"`             // where it was during its silence
	Look    float64 `json:"look"`              // previous look
	Cut     float64 `json:"cut,omitempty"`     // seconds its qBittorrent did not work since the last new byte: they do not count as silence
}

// QueueState reads it.
func (c *Ctx) QueueState() (q QueueCare) {
	c.DB.KVGet(queueKey, &q)
	if q.Known == nil {
		q.Known = map[string]*queued{}
	}
	if q.Searched == nil {
		q.Searched = map[string][]float64{}
	}
	if q.Seen == nil {
		q.Seen = map[string]float64{"radarr": q.Last, "sonarr": q.Last}
	}
	q.Left = map[string]string{}
	return q
}

// QueueLeft is what only the person can solve: one sentence each.
func (c *Ctx) QueueLeft() (out []TidyLine) {
	var q QueueCare
	c.DB.KVGet(queueKey, &q)
	for t, why := range q.Left {
		out = append(out, TidyLine{q.Last, t + ": " + why})
	}
	slices.SortFunc(out, func(a, b TidyLine) int { return strings.Compare(a.Text, b.Text) })
	return out
}

// queueSearches is how many times another version is searched for one film or episode, in seven days.
func (c *Ctx) queueSearches() int { return int(config.Or(c.Config(), "queue.searches", 10)) }

// cares says whether the person wants this kind of problem to be dealt with (yes unless the settings say no).
func (c *Ctx) cares(what string) bool { return config.At(c.Config(), "queue."+what) != false }

func (c *Ctx) queueSay(q *QueueCare, format string, a ...any) {
	s := fmt.Sprintf(format, a...)
	c.Logf("", "%s", s)
	q.Lines = append(q.Lines, TidyLine{Now(), s})
	if len(q.Lines) > 100 {
		q.Lines = q.Lines[len(q.Lines)-100:]
	}
}

// one download: Sonarr has a line per episode for the same one.
type pull struct {
	id       int
	download string
	title    string
	torrent  bool
	status   string // downloading, warning, completed, paused, queued, failed...
	left     float64
	size     float64
	output   string // where its files are
	says     string // everything Radarr/Sonarr says about it
	owner    map[string]any
	episodes []map[string]any
}

func (c *Ctx) arrQueue(app string) ([]pull, error) {
	p := url.Values{"page": {"1"}, "pageSize": {"2000"}, "includeUnknownMovieItems": {"true"}, "includeMovie": {"true"}}
	if app == "sonarr" {
		p = url.Values{"page": {"1"}, "pageSize": {"2000"}, "includeUnknownSeriesItems": {"true"}, "includeSeries": {"true"}, "includeEpisode": {"true"}}
	}
	var page struct {
		Records []map[string]any `json:"records"`
	}
	if err := c.Arr(app).Req("GET", "queue", p, nil, 60*time.Second, &page); err != nil {
		return nil, err
	}
	var out []pull
	at := map[string]int{}
	for _, r := range page.Records {
		id := jstr(r, "downloadId")
		if id == "" {
			continue // waiting for its delay: not downloaded yet
		}
		i, ok := at[id]
		if !ok {
			i = len(out)
			at[id] = i
			x := pull{id: jint(r, "id"), download: id, title: jstr(r, "title"), torrent: jstr(r, "protocol") == "torrent", status: strings.ToLower(jstr(r, "status")), left: toF(r["sizeleft"]), size: toF(r["size"]), output: jstr(r, "outputPath")}
			x.owner, _ = r["movie"].(map[string]any)
			if app == "sonarr" {
				x.owner, _ = r["series"].(map[string]any)
			}
			says := []string{jstr(r, "errorMessage")}
			l, _ := r["statusMessages"].([]any)
			for _, m := range l {
				if m, ok := m.(map[string]any); ok {
					ms, _ := m["messages"].([]any)
					if len(ms) == 0 { // otherwise it is only the name of the file
						says = append(says, jstr(m, "title"))
					}
					for _, s := range ms {
						says = append(says, fmt.Sprint(s))
					}
				}
			}
			x.says = strings.Join(slices.DeleteFunc(says, func(s string) bool { return strings.TrimSpace(s) == "" }), " · ")
			out = append(out, x)
		}
		if e, ok := r["episode"].(map[string]any); ok {
			out[i].episodes = append(out[i].episodes, e)
		}
	}
	return out, nil
}

func saysAny(s string, words ...string) bool {
	s = strings.ToLower(s)
	return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(s, w) })
}

var (
	notBetter   = []string{"not an upgrade", "not a custom format upgrade", "not a quality revision upgrade", "contains more episodes than this file"}
	uselessFile = []string{"potentially dangerous", "executable file", "rejected extension", "no files found are eligible", "no audio tracks", "multi-part", "split into multiple files", "unsupported extension"}
	byHand      = []string{"title mismatch", "matched to movie by id", "matched to series by id", "unable to parse", "unable to import automatically", "unable to determine if file is a sample",
		"was not found in the grabbed release", "were not found in the grabbed release", "unexpected considering", "unknown movie", "unknown series", "invalid season or episode", "manual import", "manually import"}
	passes   = []string{"being unpacked", "locked file", "recently aired", "unexpected error processing"} // it may solve itself: left alone for three days
	yourTurn = []string{"not a valid local path", "intermediate path", "free space", "not in a category", "access to the path", "access denied", "permission denied", "thexem"}
)

// problem names what is wrong with a finished download ("" = nothing, or not known).
func (p pull) problem() string {
	switch {
	case p.status == "failed" && saysAny(p.says, "disk is full", "write error", "no space left"):
		return "yours"
	case p.status == "failed":
		return "useless"
	case p.status != "completed" && p.status != "warning" || p.left > 0:
		return ""
	case saysAny(p.says, yourTurn...):
		return "yours"
	case saysAny(p.says, passes...):
		return "passing"
	case saysAny(p.says, "already imported"):
		return "imported"
	case saysAny(p.says, notBetter...):
		return "not better"
	case saysAny(p.says, "found archive"):
		return "archive"
	case saysAny(p.says, uselessFile...):
		return "useless"
	case saysAny(p.says, byHand...):
		return "by hand"
	case strings.TrimSpace(p.says) != "":
		return "unknown"
	}
	return ""
}

func (w *Worker) queueLoop() {
	c := w.c
	for n := -1; ; n++ { // every minute the versions that are too heavy, every five minutes the rest
		select {
		case <-w.stop:
			return
		case <-time.After(time.Minute):
		}
		if config.At(c.Config(), "queue.on") == false || w.Draining() || w.Paused() {
			continue
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					c.Warn("", "waiting line of Radarr/Sonarr: %v", r)
				}
			}()
			w.heavyRound()
			if n%5 == 0 {
				w.queueRound()
			}
		}()
	}
}

func (w *Worker) queueRound() {
	c := w.c
	cfg := c.Config()
	q := c.QueueState()
	seen := map[string]bool{}
	q.Waiting = 0
	torrents, unread := c.torrentStates()
	removed := 0
	all := true
	for _, app := range []string{"radarr", "sonarr"} {
		if !config.Bool(cfg, app+".enabled") {
			continue
		}
		busy := c.arrMoving(app)
		l, err := c.arrQueue(app)
		if err != nil {
			all = false
			continue // not answering: the next round
		}
		q.skipAway(app)
		q.Waiting += len(l)
		for _, p := range l {
			id := app + "|" + p.download
			seen[id] = true
			k := q.Known[id]
			if k == nil {
				k = &queued{Left: p.left, Moved: Now()}
				if p.left > 0 {
					k.First = Now()
				}
				q.Known[id] = k
			}
			tr, known := torrents[strings.ToLower(p.download)]
			moving := known && tr.turn
			blind := known && tr.off || !known && unread != "" && strings.EqualFold(p.status, "downloadClientUnavailable") // nothing can be said of it: its clock stops, it does not start again
			if !known {
				tr.client = unread
			}
			pause := Now() - k.Look
			if k.Look == 0 || pause < 0 || pause > 1800 { // (Audiograft was stopped meanwhile)
				pause = 0
			}
			k.Look = Now()
			if ignoredPull(cfg, p, tr.Torrent) {
				k.Moved, k.Since, k.From = Now(), Now(), 0
				continue
			}
			meta := known && (tr.State == "metaDL" || tr.State == "forcedMetaDL") // no size yet: nothing "left" to see
			advanced := k.Left-p.left >= queueProgress || k.Stage == "list" && known && !meta
			if advanced && p.torrent && !blind {
				q.Learned.silence(k.Stage, (Now()-k.Moved)/3600, true)
			}
			if advanced || k.Left < p.left || !p.torrent || (p.left <= 0 && !meta) || (known && !moving && !blind) || (!known && !blind && p.status != "downloading" && p.status != "warning") {
				k.Left, k.Moved, k.Cut = p.left, Now(), 0 // it advances, or it is not its turn
			} else if blind {
				k.Moved, k.Cut = min(Now(), k.Moved+pause), k.Cut+pause
			}
			k.Stage = "start"
			if meta {
				k.Stage = "list"
			} else if tr.Progress >= 0.9 {
				k.Stage = "end"
			}
			if p.torrent && p.left <= 0 && !meta { // finished
				if k.First > 0 {
					q.Learned.Took = keepLast(append(q.Learned.Took, (Now()-k.First)/3600))
					k.First = 0
				}
			}
			if p.left <= 0 && !meta { // (from Usenet too: another version did arrive)
				q.arrived(app, p)
			}
			kind := p.problem()
			if kind != k.Kind {
				k.Kind, k.Since, k.Tries = kind, Now(), 0
			}
			if removed >= queueRemovals {
				continue
			}
			if p.torrent && (p.left > 0 || meta) {
				if !c.cares("stalled") {
					continue
				}
				if why := c.badTorrent(&q, app, p, k, tr, known, blind); why != "" {
					if c.refuse(&q, app, p, why) {
						q.Learned.silence(k.Stage, (Now()-k.Moved)/3600, false)
						q.Stalled++
						removed++
					}
				}
				continue
			}
			if kind == "" || Now()-k.Since < queueSettle {
				continue
			}
			switch kind {
			case "passing":
				if Now()-k.Since > queuePatience {
					q.Left[short(p.title, 120)] = short(p.says, 300)
				}
			case "yours", "unknown":
				q.Left[short(p.title, 120)] = short(p.says, 300)
			case "imported":
				if c.dropPull(app, p, false) == nil {
					c.queueSay(&q, "%s: '%s' was already imported: taken out of the line", capital(app), short(p.title, 110))
				}
			case "archive":
				if !c.cares("useless") {
					q.Left[short(p.title, 120)] = short(p.says, 300)
				} else if Now()-k.Since > queueArchive && c.refuse(&q, app, p, "an archive that nothing unpacks") {
					q.Refused++
					removed++
				}
			case "not better", "useless":
				if kind == "useless" && !c.cares("useless") {
					q.Left[short(p.title, 120)] = short(p.says, 300)
					continue
				} else if kind != "useless" && !c.cares("not_better") {
					continue
				}
				if hidden := c.hiddenDownload(p); kind == "useless" && hidden != "" {
					q.Left[short(p.title, 120)] = hidden
					continue
				}
				why := "it is no better than the file you have"
				if kind == "useless" {
					why = "it holds no usable film (" + short(or(p.says, "failed download"), 160) + ")"
				}
				if c.refuse(&q, app, p, why) {
					q.Refused++
					removed++
				}
			case "by hand":
				if !c.cares("import_waiting") {
					q.Left[short(p.title, 120)] = short(p.says, 300)
					continue
				}
				if busy || Now()-k.Asked < 15*60 { // it is moving files: they are left alone
					if k.Told {
						q.Left[short(p.title, 120)] = short(p.says, 300)
					}
					continue
				}
				k.Told = false
				k.Asked = Now()
				ok, why := false, ""
				if k.Tries < queueImportTry { // after that, only the person can tell: it is never thrown away for that
					k.Tries++
					ok, why = c.importByHand(app, p)
				}
				switch {
				case ok:
					q.Imported++
					c.queueSay(&q, "%s: '%s' imported: %s", capital(app), short(p.title, 110), why)
				case why == "":
					k.Told = true
					q.Left[short(p.title, 120)] = short(p.says, 300)
				case c.refuse(&q, app, p, why):
					q.Refused++
					removed++
				}
			}
		}
	}
	if all {
		for id := range q.Known {
			if !seen[id] {
				delete(q.Known, id)
			}
		}
	}
	for t, l := range q.Searched {
		if l = slices.DeleteFunc(l, func(x float64) bool { return Now()-x > 7*86400 }); len(l) == 0 {
			delete(q.Searched, t)
		} else {
			q.Searched[t] = l
		}
	}
	for t, at := range q.Learned.Swaps {
		if Now()-at > 7*86400 { // nothing came
			delete(q.Learned.Swaps, t)
			q.Learned.Swapped = keepLast(append(q.Learned.Swapped, false))
		}
	}
	q.Last = Now()
	c.DB.KVSet(queueKey, q)
}

// skipAway: the time during which the program or this application was off is held against nobody.
func (q *QueueCare) skipAway(app string) {
	last := q.Seen[app]
	q.Seen[app] = Now()
	away := Now() - last
	if last == 0 || away <= queueAway {
		return
	}
	for id, k := range q.Known {
		if !strings.HasPrefix(id, app+"|") {
			continue
		}
		for _, t := range []*float64{&k.Moved, &k.Since, &k.From, &k.First} {
			if *t > 0 {
				*t += away
			}
		}
	}
}

// hiddenDownload: Radarr says "nothing to import" as well when it cannot see the folder. Before a finished download is
// thrown away for that, Audiograft looks for itself: a folder that is away, or that does hold a film, needs the person.
func (c *Ctx) hiddenDownload(p pull) string {
	if p.status == "failed" || !saysAny(p.says, "no files found are eligible") {
		return ""
	}
	dir := c.DownloadLocal(p.output)
	if _, err := os.Stat(dir); p.output == "" || err != nil {
		return "neither Radarr/Sonarr nor Audiograft sees its folder: is the download drive mounted? (" + short(p.output, 160) + ")"
	}
	film := ""
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && reVideo.MatchString(d.Name()) && !reExtraName.MatchString(strings.TrimSuffix(d.Name(), filepath.Ext(d.Name()))) {
			if fi, err := d.Info(); err == nil && fi.Size() > 15<<20 {
				film = d.Name()
				return fs.SkipAll
			}
		}
		return nil
	})
	if film != "" {
		return "Radarr/Sonarr sees no film there, yet there is one: its folder or its rights need a look (" + short(film, 160) + ")"
	}
	return ""
}

// targets names the films or the episodes of a download.
func (p pull) targets(app string) (out []string) {
	if app == "radarr" && jint(p.owner, "id") != 0 {
		return []string{fmt.Sprintf("radarr|%d", jint(p.owner, "id"))}
	}
	for _, e := range p.episodes {
		out = append(out, fmt.Sprintf("sonarr|%d", jint(e, "id")))
	}
	return out
}

func (q *QueueCare) awaits(app string, p pull) {
	if q.Learned.Swaps == nil {
		q.Learned.Swaps = map[string]float64{}
	}
	if l := p.targets(app); len(l) > 0 {
		q.Learned.Swaps[l[0]] = Now()
	}
}

func (q *QueueCare) arrived(app string, p pull) {
	for _, t := range p.targets(app) {
		if _, ok := q.Learned.Swaps[t]; ok {
			delete(q.Learned.Swaps, t)
			q.Learned.Swapped = keepLast(append(q.Learned.Swapped, true))
		}
	}
}

// blockedBefore is how many versions of it were blocked this week, and followed by a search.
func (q *QueueCare) blockedBefore(app string, p pull) (n int) {
	for _, t := range p.targets(app) {
		n = max(n, len(q.Searched[t]))
	}
	return n
}

// arrMoving: Radarr/Sonarr is importing or scanning right now. No answer counts as busy.
func (c *Ctx) arrMoving(app string) bool {
	var l []struct {
		Name   string `json:"name"`
		Status string `json:"status"`
	}
	if c.Arr(app).Req("GET", "command", nil, nil, 0, &l) != nil {
		return true
	}
	for _, x := range l {
		if x.Status == "started" && slices.Contains([]string{"ProcessMonitoredDownloads", "DownloadedMoviesScan", "DownloadedEpisodesScan", "ManualImport", "RescanMovie", "RescanSeries", "RenameFiles", "RenameMovie", "RenameSeries"}, x.Name) {
			return true
		}
	}
	return false
}

// queueCut: a qBittorrent that has not worked for that long is not waited for any more.
const queueCut = 6 * 3600

type torrentSeen struct {
	clients.Torrent
	client string // the qBittorrent it is in
	off    bool   // which has no way out to the Internet
	turn   bool   // it should be advancing: not paused, not waiting for its turn, not being checked
}

// torrentStates reads the torrents of every qBittorrent (Radarr and Sonarr may use both). unread = one that does not answer.
func (c *Ctx) torrentStates() (states map[string]torrentSeen, unread string) {
	out := map[string]torrentSeen{}
	for _, client := range TorrentClients(c.Config()) {
		q := c.qbitFor(client)
		l, err := q.All()
		if err != nil {
			unread = client
			continue
		}
		off := !q.Connected() // its VPN is down: none of its torrents can advance
		for _, t := range l {
			h := strings.ToLower(t.Hash)
			if was, twice := out[h]; twice && !was.off { // being handed over from one to the other
				continue
			}
			out[h] = torrentSeen{t, client, off, slices.Contains([]string{"downloading", "forcedDL", "stalledDL", "metaDL", "forcedMetaDL", "error", "missingFiles"}, t.State)}
		}
	}
	return out, unread
}

// ignoredPull: the person asked to leave it alone (a word of its name, its category, its tags, its tracker, its number).
func ignoredPull(cfg config.Map, p pull, t clients.Torrent) bool {
	l, _ := config.At(cfg, "queue.ignore").([]any)
	for _, x := range l {
		w := strings.ToLower(strings.TrimSpace(fmt.Sprint(x)))
		if w == "" {
			continue
		}
		if strings.Contains(strings.ToLower(p.title), w) || strings.EqualFold(p.download, w) || strings.EqualFold(t.Category, w) || strings.Contains(strings.ToLower(t.Tracker), w) {
			return true
		}
		for _, g := range strings.Split(t.Tags, ",") {
			if strings.EqualFold(strings.TrimSpace(g), w) {
				return true
			}
		}
	}
	return false
}

var (
	virusExt = []string{".exe", ".scr", ".bat", ".cmd", ".pif", ".lnk", ".vbs", ".vbe", ".js", ".jse", ".wsf", ".wsh", ".hta", ".msi", ".msp", ".ps1", ".psm1", ".reg", ".jar", ".apk", ".dll", ".cpl", ".zipx", ".arj", ".ace", ".cab", ".chm", ".sct", ".gadget", ".application", ".appx"}
	reVideo  = regexp.MustCompile(`(?i)\.(mkv|mp4|m4v|avi|ts|m2ts|mov|wmv|mpg|mpeg|webm|vob|iso|flv|ogm|divx)$`)
	rePacked = regexp.MustCompile(`(?i)\.(rar|r\d\d|zip|7z|\d{3})$`)
)

// badFiles reads the list of files of a torrent as soon as it is known, before the download is over.
func badFiles(l []clients.File) string {
	video, wanted := false, false
	for _, f := range l {
		if slices.Contains(virusExt, strings.ToLower(filepath.Ext(f.Name))) {
			return "it holds a program, probably a virus (" + short(filepath.Base(f.Name), 80) + ")"
		}
		wanted = wanted || f.Priority != 0
		video = video || rePacked.MatchString(f.Name) || reVideo.MatchString(f.Name)
	}
	switch {
	case !video:
		return "it holds no film"
	case !wanted:
		return "all its files are refused by qBittorrent"
	}
	return ""
}

// badTorrent says why a torrent that is not finished must go ("" = it stays). How long it may be silent or slow is
// learned from the torrents of this server (see learn.go), or fixed when the person prefers.
func (c *Ctx) badTorrent(q *QueueCare, app string, p pull, k *queued, t torrentSeen, known, blind bool) string {
	cfg := c.Config()
	if blind {
		k.From, k.Error = 0, 0
		if k.Cut >= queueCut && c.otherWorks(t.client) != "" { // the other one can take another version
			return fmt.Sprintf("its qBittorrent has not worked for %.0f h (VPN?)", k.Cut/3600)
		}
		return ""
	}
	meta := t.State == "metaDL" || t.State == "forcedMetaDL"
	if known && !k.Seen && !meta {
		if l, err := c.qbitFor(or(t.client, torrentMain)).Files(t.Hash); err == nil && len(l) > 0 {
			k.Seen = true
			if why := badFiles(l); why != "" {
				return why
			}
		}
	}
	auto, more := adapts(cfg), 1.0
	if auto {
		more = suits(t, p, q.blockedBefore(app, p))
	}
	if known && (t.State == "error" || t.State == "missingFiles") {
		if free := c.torrentRoom(c.qbitFor(or(t.client, torrentMain)), &t.Torrent); free != nil && *free < 2 {
			k.Moved, k.From = Now(), 0
			return "" // its drive is full: no torrent can go on
		}
		limit := 3
		if auto {
			limit, _ = q.Learned.tries()
			if curious(p.download) {
				limit += 2
			}
		}
		if k.Error >= limit && !k.Checked && c.recheck("", c.qbitFor(or(t.client, torrentMain)), &t.Torrent) {
			k.Checked, k.Error = true, max(0, limit-2)
			return "" // what is good stays, only the damaged pieces are downloaded again
		}
		if k.Error >= limit {
			return "qBittorrent stopped it on an error, and starting it again did not help"
		}
		k.Error++
		q.Learned.askedAgain(k.Error, false)
		_ = c.qbitFor(or(t.client, torrentMain)).Resume(t.Hash) // often a disk or a network share that was away
		return ""
	}
	if k.Error > 0 {
		q.Learned.askedAgain(k.Error, true)
		k.Error = 0
	}
	still := (Now() - k.Moved) / 3600
	hours := config.Float(cfg, "queue.stalled_hours")
	if hours == 0 {
		hours = 2
	}
	switch {
	case auto:
		hours, _ = q.Learned.patience(k.stage())
		hours = min(72, max(0.5, hours*more))
		if curious(p.download) {
			hours = max(hours, learnHorizon) // to see whether it would have come back
		}
	case meta:
		hours = min(1, hours)
	case t.Progress >= 0.9:
		hours *= 3 // almost there: more patience
	}
	if still >= hours {
		if meta {
			return fmt.Sprintf("the torrent has not even received its list of files in %.1f h", still)
		}
		return fmt.Sprintf("the torrent has received nothing for %.1f h", still)
	}
	// too slow: at the speed of the last hours, what is left would take longer than finding another version
	limit := 72.0
	if auto {
		limit, _ = q.Learned.slowLimit()
		limit *= more
	} else {
		if v, ok := config.At(cfg, "queue.slow_hours").(float64); ok {
			limit = v
		}
		if !p.replaces() {
			limit *= 2 // there is nothing yet: a slow version is better than none
		}
	}
	if limit <= 0 || !known || !t.turn || meta {
		k.From = 0
		return ""
	}
	if k.From == 0 {
		k.From, k.Then = Now(), p.left
		return ""
	}
	if Now()-k.From < min(6, max(1, limit/12))*3600 { // the speed is judged over hours, never at one moment
		return ""
	}
	speed := (k.Then - p.left) / (Now() - k.From)
	k.From, k.Then = Now(), p.left
	if speed <= 0 || p.left/speed/3600 <= limit || c.qbitFor(or(t.client, torrentMain)).Slowed() {
		return ""
	}
	return fmt.Sprintf("too slow: %.0f more hours at %.0f kB/s", p.left/speed/3600, speed/1000)
}

func (k *queued) stage() string { return or(k.Stage, "start") }

// replaces: every film or episode of the download already has a file.
func (p pull) replaces() bool {
	if len(p.episodes) == 0 {
		return p.owner["hasFile"] == true
	}
	return !slices.ContainsFunc(p.episodes, func(e map[string]any) bool { return e["hasFile"] != true })
}

func (c *Ctx) dropPull(app string, p pull, block bool) error {
	return c.Arr(app).Req("DELETE", "queue/"+strconv.Itoa(p.id), url.Values{"removeFromClient": {"true"}, "blocklist": {strconv.FormatBool(block)}, "skipRedownload": {"true"}, "changeCategory": {"false"}}, nil, 60*time.Second, nil)
}

// refuse takes a download out, blocks that version for good, and has another one searched.
func (c *Ctx) refuse(q *QueueCare, app string, p pull, why string) bool {
	if err := c.dropPull(app, p, true); err != nil {
		q.Left[short(p.title, 120)] = short(fmt.Sprintf("%s could not take it out: %v", capital(app), err), 300)
		return false
	}
	var asked []string
	body := map[string]any{}
	if app == "radarr" && jint(p.owner, "id") != 0 {
		asked = p.targets(app)
		body = map[string]any{"name": "MoviesSearch", "movieIds": []int{jint(p.owner, "id")}}
	} else if app == "sonarr" && len(p.episodes) > 0 {
		var ids []int
		for _, e := range p.episodes {
			if len(p.episodes) == 1 || e["hasFile"] != true { // a whole season: only what is missing is searched again
				ids = append(ids, jint(e, "id"))
				asked = append(asked, fmt.Sprintf("sonarr|%d", jint(e, "id")))
			}
		}
		body = map[string]any{"name": "EpisodeSearch", "episodeIds": ids}
	}
	next := "nothing else is searched"
	if len(asked) > 0 {
		switch {
		case q.blockedBefore(app, p) >= c.queueSearches():
			next = "blocked too many times this week: no new search"
		case c.diskLow():
			next = "the download drive is nearly full: no new search for now"
		case c.Arr(app).Req("POST", "command", nil, body, 0, nil) == nil:
			for _, t := range asked {
				q.Searched[t] = append(q.Searched[t], Now())
			}
			q.awaits(app, p)
			next = "another version is searched"
		}
	}
	c.queueSay(q, "%s: '%s' blocked, %s; %s", capital(app), short(p.title, 110), why, next)
	return true
}

// importByHand does what one does in "manual import": look whether the file is the right film, whether its score is not
// negative, then import it. ok = the import was asked; why = the reason (of the import or of the refusal); "" = not now.
func (c *Ctx) importByHand(app string, p pull) (ok bool, why string) {
	if jint(p.owner, "id") == 0 {
		return false, ""
	}
	a := c.Arr(app)
	var files []map[string]any
	if a.Req("GET", "manualimport", url.Values{"downloadId": {p.download}, "filterExistingFiles": {"false"}}, nil, 180*time.Second, &files) != nil {
		return false, ""
	}
	files = slices.DeleteFunc(files, func(f map[string]any) bool {
		return toF(f["size"]) < 15<<20 || reExtraName.MatchString(strings.TrimSuffix(filepath.Base(jstr(f, "path")), filepath.Ext(jstr(f, "path"))))
	})
	if len(files) == 0 {
		return false, "it holds no film"
	}
	if app == "radarr" {
		slices.SortFunc(files, func(x, y map[string]any) int { return int(toF(y["size"])/1e6) - int(toF(x["size"])/1e6) })
		files = files[:1]
	}
	expected := map[string]int{} // "2:5," -> the episode of the line
	for _, e := range p.episodes {
		expected[fmt.Sprintf("%d:%d,", jint(e, "seasonNumber"), jint(e, "episodeNumber"))] = jint(e, "id")
	}
	var send []map[string]any
	refused, later := "", false
	for _, f := range files { // a season may hold good files and bad ones: the good ones are imported
		one, w, wait := c.judgeByHand(app, p, f, expected)
		switch {
		case wait:
			later = true
		case one == nil:
			refused = or(refused, w)
		default:
			send, why = append(send, one), w
		}
	}
	if len(send) == 0 {
		if later {
			return false, ""
		}
		return false, refused
	}
	if err := a.Req("POST", "command", nil, map[string]any{"name": "ManualImport", "importMode": "auto", "files": send}, 0, nil); err != nil {
		return false, ""
	}
	return true, why
}

// secondLook is what Radarr/Sonarr thinks of a file of the manual import, now that it knows which film or episode it is;
// the quality and the languages it had not read are filled in. nil = no answer.
func (c *Ctx) secondLook(app string, one, f map[string]any) map[string]any {
	check := map[string]any{}
	for k, v := range one {
		if v != nil {
			check[k] = v
		}
	}
	for _, k := range []string{"id", "seasonNumber"} {
		if f[k] != nil {
			check[k] = f[k]
		}
	}
	var back []map[string]any
	if c.Arr(app).Req("POST", "manualimport", nil, []any{check}, 120*time.Second, &back) != nil || len(back) != 1 {
		return nil
	}
	for _, k := range []string{"quality", "languages", "releaseGroup"} {
		if back[0][k] != nil {
			one[k] = back[0][k]
		}
	}
	return back[0]
}

// judgeByHand looks at one file: what to send to import it, or why not. wait = nothing can be said now.
func (c *Ctx) judgeByHand(app string, p pull, f map[string]any, expected map[string]int) (one map[string]any, why string, wait bool) {
	id := jint(p.owner, "id")
	stem := strings.TrimSuffix(filepath.Base(jstr(f, "path")), filepath.Ext(jstr(f, "path")))
	saysWhat := func() int {
		says := nameSays(app, p.owner, stem)
		if says == 0 { // a file name that means nothing: the name of the download tells
			says = nameSays(app, p.owner, p.title)
		}
		if says == 0 {
			says = nameSays(app, p.owner, jstr(f, "folderName"))
		}
		return says
	}
	says := saysWhat()
	if says != 1 { // the line gives a short card: its other names are read before anything is thrown away
		if !c.otherNames(app, p.owner) {
			return nil, "", true
		}
		says = saysWhat()
	}
	if says != 1 {
		return nil, fmt.Sprintf("its name ('%s') is not the one of %s", short(stem, 90), jstr(p.owner, "title")), false
	}
	one = map[string]any{"path": f["path"], "folderName": f["folderName"], "quality": f["quality"], "languages": f["languages"], "releaseGroup": f["releaseGroup"],
		"indexerFlags": f["indexerFlags"], "downloadId": p.download}
	if app == "radarr" {
		one["movieId"] = id
	} else {
		eps := episodesIn(stem)
		if eps == "" {
			eps = episodesIn(p.title)
		}
		season, l, _ := strings.Cut(eps, ":")
		var ids []int
		for _, e := range strings.Split(strings.TrimSuffix(l, ","), ",") { // (there can be two in one file)
			ep, known := expected[season+":"+e+","]
			if !known {
				return nil, fmt.Sprintf("'%s' is not the episode that was asked for", short(stem, 90)), false
			}
			ids = append(ids, ep)
		}
		one["seriesId"], one["episodeIds"], one["releaseType"] = id, ids, f["releaseType"]
	}
	back := c.secondLook(app, one, f)
	if back == nil {
		return nil, "", true
	}
	var against []string
	sample := false
	l, _ := back["rejections"].([]any)
	for _, x := range l {
		if m, ok := x.(map[string]any); ok {
			against = append(against, jstr(m, "reason"))
			sample = sample || strings.EqualFold(strings.TrimSpace(jstr(m, "reason")), "sample")
		}
	}
	no := strings.Join(against, " · ")
	score := jint(back, "customFormatScore")
	switch {
	case saysAny(no, yourTurn...), saysAny(no, passes...):
		return nil, "", true
	case sample:
		return nil, "it is only a sample", false
	case saysAny(no, notBetter...), saysAny(no, "already imported"):
		return nil, "it is no better than the file you have", false
	case saysAny(no, uselessFile...):
		return nil, short(no, 160), false
	case score < 0:
		return nil, fmt.Sprintf("its score is negative (%d)", score), false
	}
	return one, fmt.Sprintf("it is the right one, its score is %d", score), false
}

// otherNames completes the card of a line with the names Radarr/Sonarr knows the film or the series by (original and
// alternative titles). false = no answer.
func (c *Ctx) otherNames(app string, owner map[string]any) bool {
	path := "movie/"
	if app == "sonarr" {
		path = "series/"
	}
	var full map[string]any
	if c.Arr(app).Req("GET", path+strconv.Itoa(jint(owner, "id")), nil, nil, 60*time.Second, &full) != nil {
		return false
	}
	for _, k := range []string{"originalTitle", "alternateTitles"} {
		if full[k] != nil {
			owner[k] = full[k]
		}
	}
	return true
}

// QueueLimits are the limits in force, learned from the torrents of this server (nil = fixed by the person).
func (c *Ctx) QueueLimits() []Limit {
	if !adapts(c.Config()) {
		return nil
	}
	q := c.QueueState()
	return q.Learned.limits()
}

// QueueText is its part of the journal.
func (c *Ctx) QueueText() string {
	var q QueueCare
	c.DB.KVGet(queueKey, &q)
	if q.Last == 0 {
		return "WAITING LINE of Radarr/Sonarr: not looked at yet\n"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "WAITING LINE of Radarr/Sonarr: %d downloads now; since the beginning: %d imported, %d refused, %d torrents that did not advance; %d need you\n", q.Waiting, q.Imported, q.Refused, q.Stalled, len(q.Left))
	b.WriteString(q.Learned.text())
	for t, why := range q.Left {
		fmt.Fprintf(&b, "  needs you: %s: %s\n", t, why)
	}
	for id, k := range q.Known {
		if k.Left > 0 || k.Stage == "list" {
			fmt.Fprintf(&b, "  under way: %s: %.1f GB left, silent for %.1f h, its client did not work for %.1f h\n", id, k.Left/GB, max(0, Now()-k.Moved)/3600, k.Cut/3600)
		}
	}
	for _, l := range q.Lines[max(0, len(q.Lines)-40):] {
		b.WriteString("  " + l.Text + "\n")
	}
	return b.String()
}
