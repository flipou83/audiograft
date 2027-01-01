//go:build cgo

package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/flipou83/audiograft/internal/arr"
	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
)

// What WaitDone tells the page while it waits. PhaseOf turns them into 'queued' / 'download' / 'post'.
const (
	StepQueued  = "Queued in SABnzbd"
	StepUsenet  = "Downloading (Usenet)"
	StepPost    = "Unpacking / repairing"
	StepTorrent = "Downloading (torrent)"
	// torrents have their own line: this is shown while a file waits for one of its places
	StepTorrentQueued = "Waiting for a torrent place"
)

// PhaseOf is 'queued' (not started), 'post' (unpacking: no exact ETA) or 'download' (bytes are arriving).
// PostSub says which after-download job SABnzbd is doing: verify, repair, unpack, move, script or post (unknown).
func PostSub(msg string) string {
	l := strings.ToLower(msg)
	switch {
	case strings.Contains(l, "repair"):
		return "repair"
	case strings.Contains(l, "verif"), strings.Contains(l, "quickcheck"):
		return "verify"
	case strings.Contains(l, "extract"), strings.Contains(l, "unpack"), strings.Contains(l, "unrar"), strings.Contains(l, "unzip"):
		return "unpack"
	case strings.Contains(l, "mov"):
		return "move"
	case strings.Contains(l, "script"):
		return "script"
	}
	return "post"
}

var dupSuffix = regexp.MustCompile(`^\.\d+$`)

var pctRe = regexp.MustCompile(`(\d{1,3})\s*%`)

// PostPct reads the percentage of SABnzbd's action line ("Unpacking 3/12 file.rar 45%"), when there is one.
func PostPct(action string) (float64, bool) {
	m := pctRe.FindStringSubmatch(action)
	if m == nil {
		return 0, false
	}
	n, _ := strconv.Atoi(m[1])
	return float64(min(100, n)), true
}

func PhaseOf(text string) string {
	text, _, _ = strings.Cut(text, "|")
	switch text {
	case StepPost:
		return "post"
	case StepQueued, StepTorrentQueued:
		return "queued"
	}
	return "download"
}

// VideoExt are the file types taken for the movie inside a download.
var VideoExt = []string{".mkv", ".mp4", ".m4v", ".m2ts", ".ts", ".avi"}

func isVideo(name string) bool {
	n := strings.ToLower(name)
	for _, e := range VideoExt {
		if strings.HasSuffix(n, e) {
			return true
		}
	}
	return false
}

func (c *Ctx) sleep(d time.Duration) {
	if c.Sleep != nil {
		c.Sleep(d)
		return
	}
	time.Sleep(d)
}

// DownloadLocal translates a download client's path into the path Audiograft sees.
func (c *Ctx) DownloadLocal(p string) string { return LocalPath(c.Config(), p, "download") }

func (c *Ctx) note(h Handle, item *Item, title string, r Rel, guid string) {
	if guid == "" {
		guid = r.GUID
	}
	key := ""
	if item != nil {
		key = item.Key
	}
	c.DB.DlAdd(h.Client, h.ID, key, title, float64(r.Size)/GB, guid)
}

func (c *Ctx) noteRoot(h Handle, path string) {
	if path != "" {
		c.DB.DlRoot(h.Client, h.ID, path)
	}
}

// FreeGB is the free space on the drive of the client that will receive this protocol (nil when unknown).
func (c *Ctx) FreeGB(protocol string) *float64 {
	if protocol == "usenet" {
		id, err := c.pickUsenet()
		if err != nil {
			return nil
		}
		v, err := c.usenetFor(id).FreeGB()
		if err != nil {
			return nil
		}
		return v
	}
	client, err := c.pickTorrentClient()
	if err != nil {
		return nil
	}
	return c.torrentFor(client).FreeGB()
}

// EnsureSpace does not start a download that would fill the disk: it frees what can be freed and waits for the rest.
func (c *Ctx) EnsureSpace(r Rel, evict, sweep func(), say func(string), timeout time.Duration) error {
	return c.ensureSpace(r, evict, sweep, say, timeout, 20)
}

func (c *Ctx) ensureSpace(r Rel, evict, sweep func(), say func(string), timeout time.Duration, reserve float64) error {
	torrent := r.Protocol == "torrent"
	if torrent { // a slow torrent holds its room for days: more is left free, for Usenet
		reserve = max(reserve, config.Float(c.Config(), "download.torrent_keep_free_gb"))
	}
	reserve = max(reserve, c.keepFree())
	size := float64(r.Size) / GB
	need := size + reserve
	t0, evicted := time.Now(), false
	for {
		// one at a time: four versions started together must not each believe that the same free space is theirs
		c.space.mu.Lock()
		f := c.FreeGB(r.Protocol)
		if f != nil {
			left := *f - c.space.soon(r.Protocol)
			if torrent { // what the torrents already started will still write is not really free
				left -= c.torrentToWrite()
			}
			f = &left
		}
		if f == nil || *f >= need {
			c.space.add(r.Protocol, size)
			c.space.mu.Unlock()
			return nil
		}
		c.space.mu.Unlock()
		if !evicted && evict != nil {
			evicted = true
			evict()
		}
		if sweep != nil {
			sweep()
		}
		if say != nil {
			say(fmt.Sprintf("Waiting for disk space on the download drive (%.0f GB free, %.0f GB needed)", max(0, *f), need))
		}
		if time.Since(t0) > timeout {
			return &NoSpace{DownloadError{fmt.Sprintf("not enough disk space on the download drive (%.0f GB free, %.0f GB needed)", max(0, *f), need)}}
		}
		c.sleep(30 * time.Second)
	}
}

// spaceBook remembers the downloads that were just allowed and that the download client does not count yet.
type spaceBook struct {
	mu   sync.Mutex
	list []promised
}

type promised struct {
	proto string
	gb    float64
	at    time.Time
}

func (b *spaceBook) add(proto string, gb float64) {
	b.list = append(b.list, promised{proto, gb, time.Now()})
}

// soon is what will be taken within a moment (after a minute the client's own queue says it).
func (b *spaceBook) soon(proto string) float64 {
	keep, sum := b.list[:0], 0.0
	for _, p := range b.list {
		if time.Since(p.at) < time.Minute {
			keep = append(keep, p)
			if p.proto == proto {
				sum += p.gb
			}
		}
	}
	b.list = keep
	return sum
}

// UsableProtocols says which protocols may be used, best first. 'arr' mode copies the preference set in Radarr/Sonarr
// (Settings > Profiles > Delay Profiles, including tag-specific profiles).
func UsableProtocols(cfg config.Map, a *arr.Client, item Item) []string {
	have := map[string]bool{
		"usenet":  usenetOn(cfg),
		"torrent": torrentsOn(cfg),
	}
	var order []string
	switch config.Str(cfg, "search.protocol_priority") {
	case "usenet_first", "usenet": // ("usenet": the torrents only when Usenet has nothing better, see rescue.go)
		order = []string{"usenet", "torrent"}
	case "torrent_first", "torrent":
		order = []string{"torrent", "usenet"}
	case "usenet_only":
		order = []string{"usenet"}
	case "torrent_only":
		order = []string{"torrent"}
	default:
		pref, allowed := a.ProtocolPolicy(item.Arr())
		other := "usenet"
		if pref == "usenet" {
			other = "torrent"
		}
		for _, p := range []string{pref, other} {
			if allowed[p] {
				order = append(order, p)
			}
		}
	}
	var out []string
	for _, p := range order {
		if have[p] {
			out = append(out, p)
		}
	}
	return out
}

// PickFile chooses the real movie/episode among a download's files: the biggest video, not a sample; for a season
// pack, the episode asked for.
func PickFile(files []clients.File, item Item) (clients.File, error) {
	var vids []clients.File
	titled := strings.Contains(strings.ToLower(item.Title), "sample") // "Free Samples" is a film: the biggest one is taken
	for _, f := range files {
		if isVideo(f.Name) && (titled || !strings.Contains(strings.ToLower(f.Name), "sample")) {
			vids = append(vids, f)
		}
	}
	if len(vids) == 0 {
		ext := map[string]bool{}
		for _, f := range files {
			e := strings.ToLower(filepath.Ext(f.Name))
			if e == "" {
				e = "(none)"
			}
			ext[e] = true
		}
		var l []string
		for e := range ext {
			l = append(l, e)
		}
		sort.Strings(l)
		if len(l) > 8 {
			l = l[:8]
		}
		seen := strings.Join(l, ", ")
		if seen == "" {
			seen = "nothing"
		}
		return clients.File{}, dlErr("no video file in the download (files seen: %d; types: %s)", len(files), seen)
	}
	biggest := func(l []clients.File) clients.File {
		b := l[0]
		for _, f := range l[1:] {
			if f.Size > b.Size {
				b = f
			}
		}
		return b
	}
	if item.App == "sonarr" && item.Season != nil && item.Episode != nil {
		var m []clients.File
		for _, f := range vids {
			if episodeIn(filepath.Base(f.Name), *item.Season, *item.Episode) {
				m = append(m, f)
			}
		}
		if len(m) > 0 {
			return biggest(m), nil
		}
		if len(vids) == 1 {
			return vids[0], nil
		}
		return clients.File{}, dlErr("episode not found inside the season pack")
	}
	return biggest(vids), nil
}

func isDigitAt(s string, i int) bool { return i >= 0 && i < len(s) && s[i] >= '0' && s[i] <= '9' }

// episodeIn is Python's re.search(r"s0*S[ ._-]?e0*E(?!\d)|(?<!\d)SxE0*(?!\d)", name, I): the look-around is checked by hand.
func episodeIn(name string, s, e int) bool {
	a := regexp.MustCompile(`(?i)s0*` + strconv.Itoa(s) + `[ ._-]?e0*` + strconv.Itoa(e))
	b := regexp.MustCompile(`(?i)` + strconv.Itoa(s) + `x0*` + strconv.Itoa(e))
	for i := range name {
		if m := a.FindStringIndex(name[i:]); m != nil && m[0] == 0 && !isDigitAt(name, i+m[1]) {
			return true
		}
		if m := b.FindStringIndex(name[i:]); m != nil && m[0] == 0 && !isDigitAt(name, i-1) && !isDigitAt(name, i+m[1]) {
			return true
		}
	}
	return false
}

// qbitPath is where a file of a torrent is. unfinished: it is looked for where it is written now, too; a finished one is
// about to be moved from there.
func (c *Ctx) qbitPath(q clients.TorrentClient, h, fname string, unfinished bool) string {
	t, _ := q.One(h)
	save, content := "", ""
	if t != nil {
		save, content = t.SavePath, t.ContentPath
	}
	p := filepath.Join(c.DownloadLocal(save), fname)
	list := []string{p, p + ".!qB", p + ".part"}
	if unfinished && content != "" { // qBittorrent may keep it in another folder until it is complete
		now := filepath.Join(filepath.Dir(c.DownloadLocal(content)), fname)
		list = append(list, now, now+".!qB", now+".part")
	}
	for _, cand := range list {
		if _, err := os.Stat(cand); err == nil {
			return cand
		}
	}
	return p
}

func (c *Ctx) grabViaProwlarr(cfg config.Map) bool {
	mode := config.Str(cfg, "search.grab_via")
	if mode == "" {
		mode = "auto"
	}
	have := config.Bool(cfg, "prowlarr.enabled") && config.Str(cfg, "prowlarr.url") != ""
	return have && (mode == "auto" || mode == "prowlarr")
}

func (c *Ctx) startViaProwlarr(raw Rel, item Item, title string) (Handle, error) {
	t0 := Now()
	if err := c.Prowlarr().Grab(clients.Release{GUID: raw.GUID, IndexerID: raw.IndexerID}); err != nil {
		return Handle{}, err
	}
	same := func(n string) bool { return clients.SameName(n, title) }
	if raw.Protocol == "usenet" {
		return c.findUsenetByName(same, t0, 120*time.Second)
	}
	client, h, err := c.findTorrentByName(same, t0, 120*time.Second)
	if err != nil {
		return Handle{}, err
	}
	q := c.torrentFor(client)
	files, err := q.WaitFiles(h, 180*time.Second)
	if err != nil {
		return Handle{}, err
	}
	f, err := PickFile(files, item)
	if err != nil {
		return Handle{}, err
	}
	if err := q.OnlyFile(h, files, f.Index); err != nil {
		return Handle{}, err
	}
	return Handle{Client: client, ID: h, File: &DlFile{f.Index, f.Name, f.Size}}, nil
}

// Blocked is true when the 'Download priority' setting forbids this protocol. Checked right before every download.
func Blocked(cfg config.Map, protocol string) bool {
	mode := config.Str(cfg, "search.protocol_priority")
	return (mode == "usenet_only" && protocol == "torrent") || (mode == "torrent_only" && protocol == "usenet")
}

// StartDownload starts the download of one release; guid is Audiograft's id of the release, written down so that the
// download can be picked up again after a restart.
func (c *Ctx) StartDownload(raw Rel, item Item, title, tag, guid string) (Handle, error) {
	cfg := c.Config()
	if Blocked(cfg, raw.Protocol) {
		return Handle{}, dlErr("this protocol is turned off in the setting 'Usenet or torrent'")
	}
	if raw.Prowlarr && c.grabViaProwlarr(cfg) {
		h, err := c.startViaProwlarr(raw, item, title)
		if err == nil {
			c.note(h, &item, title, raw, guid)
			return h, nil
		}
		if !errors.Is(err, clients.ErrForgotten) { // (forgotten: the link of the release still works)
			return Handle{}, err
		}
	}
	url := raw.DownloadURL
	if url == "" {
		url = raw.MagnetURL
	}
	if url == "" {
		return Handle{}, dlErr("release has no download link")
	}
	if raw.Protocol == "usenet" {
		to, err := c.pickUsenet()
		if err != nil {
			return Handle{}, err
		}
		u, cat, id := c.usenetFor(to), c.category(to), ""
		if nzb := takeNZB(url); nzb != nil {
			if id, err = u.AddNZB(nzb, cat, title); err != nil && !errors.Is(err, clients.ErrRefused) {
				// the answer was lost, the film may well be there: sending it again would download it twice
				jobs, _ := u.Jobs(cat)
				for _, j := range jobs {
					if j.Where == "queue" && sameRelease(j.Name, title) {
						id = j.ID
					}
				}
				if id == "" {
					return Handle{}, c.usenetTrouble(to, err)
				}
				err = nil
			}
		}
		if id == "" {
			id, err = u.AddURL(url, cat, title)
		}
		if err != nil {
			return Handle{}, c.usenetTrouble(to, err)
		}
		c.wentWell(item.Key)
		h := Handle{Client: to, ID: id}
		if item.Key != "" && config.At(cfg, "download.group_by_file") != false && c.DB.DlHeld(item.Key) > 0 {
			// the film already has a version: its next ones go first, so a film is finished before the others start
			if err := u.SetPriority(id, 1); err != nil {
				c.Log(item.Key, "could not move the next version ahead in the queue: "+err.Error())
			}
		}
		c.note(h, &item, title, raw, guid)
		return h, nil
	}
	client, err := c.torrentClientBut(raw.notIn)
	if err != nil {
		return Handle{}, err
	}
	q := c.torrentFor(client)
	if err := q.Add(url, c.category(client), tag, config.Str(cfg, LoaderSection(client)+".save_path")); err != nil {
		if raw.FullSeason && c.packInUse(item.Key, title) {
			return Handle{}, errPackInUse
		}
		if errors.Is(err, clients.ErrLater) {
			return Handle{}, &FetchWait{DownloadError{err.Error()}}
		}
		return Handle{}, awayOr(c.LoaderName(client), err)
	}
	hash, err := q.WaitHash(tag, listedWait)
	if err != nil {
		if raw.FullSeason && c.packInUse(item.Key, title) {
			return Handle{}, errPackInUse
		}
		if errors.Is(err, clients.ErrNotListed) && strings.HasPrefix(url, "http") { // its site, or Prowlarr, does not answer
			return Handle{}, &FetchWait{DownloadError{err.Error()}}
		}
		return Handle{}, awayOr(c.LoaderName(client), err)
	}
	c.wentWell(item.Key)
	h := Handle{Client: client, ID: hash}
	c.note(h, &item, title, raw, guid) // written down BEFORE the file list: a failure below cannot leave it unknown
	files, err := q.WaitFiles(hash, magnetWait)
	if errors.Is(err, clients.ErrNoFiles) { // a magnet link looking for its first peer: waitTorrent says how long it may
		return h, nil
	}
	if err != nil {
		return h, err
	}
	f, err := PickFile(files, item)
	if err != nil {
		return h, err
	}
	if err := q.OnlyFile(hash, files, f.Index); err != nil {
		return h, err
	}
	h.File = &DlFile{f.Index, f.Name, f.Size}
	return h, nil
}

// magnetWait is how long the list of files is waited for before the torrent counts as started (shortened by tests).
var magnetWait = 3 * time.Minute

// listedWait is how long a torrent just added may take to show up (shortened by tests).
var listedWait = 2 * time.Minute

// usenetTrouble: an error page or rubbish in place of an answer is only held against the version when the program answers
// the other questions. Otherwise each version of each film in line would be refused for good within seconds.
func (c *Ctx) usenetTrouble(id string, err error) error {
	name := c.LoaderName(id)
	if e := awayOr(name, err); AsAway(e) {
		return e
	}
	if errors.Is(err, clients.ErrRefused) {
		return err
	}
	if _, e := c.usenetFor(id).Speed(); e == nil { // (it may give its version to anybody, even with a wrong key)
		return err
	}
	return &Away{name, short(err.Error(), 160)}
}

// findUsenetByName looks in every Usenet program for the NZB Prowlarr has just sent.
func (c *Ctx) findUsenetByName(same func(string) bool, since float64, timeout time.Duration) (h Handle, err error) {
	list := UsenetLoaders(c.Config())
	if len(list) == 0 {
		return h, errNoUsenetClient
	}
	if len(list) == 1 {
		id, err := c.usenetFor(list[0].ID).FindByName(same, since, timeout)
		return Handle{Client: list[0].ID, ID: id}, err
	}
	for end := time.Now().Add(timeout); ; c.sleep(2 * time.Second) {
		for _, l := range list {
			id, e := c.usenetFor(l.ID).FindByName(same, since, time.Millisecond)
			if e == nil {
				return Handle{Client: l.ID, ID: id}, nil
			}
			err = e
		}
		if !time.Now().Before(end) {
			return h, err
		}
	}
}

func (c *Ctx) category(id string) string {
	return config.Str(c.Config(), LoaderSection(id)+".category")
}

// errPackInUse: the torrent program already has this season pack, for another episode, and only that episode's file is being
// downloaded. The pack is good: this episode asks for it again later.
var errPackInUse = errors.New("another episode is downloading the same season pack: no answer for this one yet")

// packInUse says whether another file of the library is using a torrent of this name.
func (c *Ctx) packInUse(key, title string) bool {
	for _, r := range c.DB.DlRows() {
		if !r.IsReleased && isTorrent(r.Client) && r.ItemKey != key && sameRelease(r.Title, title) {
			return true
		}
	}
	return false
}

// Reattach: after a restart, was this release already being downloaded (or finished) for this file? Looks in the
// written-down downloads, checks that the client still has the job, and returns a handle (nil: start a new download).
// Nothing is ever taken from another application's downloads.
func (c *Ctx) Reattach(item Item, guid string) *Handle {
	if guid == "" {
		return nil
	}
	row := c.DB.DlFind(item.Key, guid)
	if row == nil {
		return nil
	}
	cfg := c.Config()
	proto := "torrent"
	if isUsenet(row.Client) {
		proto = "usenet"
	}
	if Blocked(cfg, proto) {
		c.DeleteDownloads([]Handle{{Client: row.Client, ID: row.ID}}, "this protocol was turned off in the settings")
		return nil
	}
	if isUsenet(row.Client) {
		st, err := c.usenetFor(row.Client).Status(row.ID)
		if err != nil { // away, or an error page: the job is surely still there; the wait has the patience for it
			return &Handle{Client: row.Client, ID: row.ID}
		}
		if st.State == "gone" || st.State == "failed" {
			return nil
		}
		return &Handle{Client: row.Client, ID: row.ID}
	}
	clients := []string{row.Client}
	for _, o := range c.sameDownload(row.Client) { // the main and the backup client may have been swapped in the settings
		if o != row.Client {
			clients = append(clients, o)
		}
	}
	for _, client := range clients {
		if _, ok := loaderAt(cfg, client); !ok {
			continue
		}
		q := c.torrentFor(client)
		t, err := q.One(row.ID)
		if err != nil && AsAway(awayOr(c.LoaderName(client), err)) && client == row.Client { // it starts, perhaps: the torrent is surely still there
			return &Handle{Client: client, ID: row.ID}
		}
		if err != nil || t == nil {
			continue
		}
		files, err := q.Files(row.ID)
		if err != nil {
			continue
		}
		if len(files) == 0 { // a magnet link that has not received its list of files yet
			return &Handle{Client: client, ID: row.ID}
		}
		f, err := PickFile(files, item)
		if err != nil || q.OnlyFile(row.ID, files, f.Index) != nil {
			continue
		}
		if client != row.Client { // written down under its new place
			c.DB.DlAdd(client, row.ID, row.ItemKey, row.Title, row.SizeGB, row.GUID)
			c.DB.DlForget(row.Ref)
		}
		return &Handle{Client: client, ID: row.ID, File: &DlFile{f.Index, f.Name, f.Size}}
	}
	return nil
}

// DeleteDownloads removes downloads (and their files) from the client. Returns the ones that could not be removed: they
// stay written down, and the janitor tries again. Every removal is written in the History with its reason.
func (c *Ctx) DeleteDownloads(handles []Handle, why string) []Handle {
	var failed []Handle
	for _, h := range handles {
		if h.Client == libraryFile { // a file of the library that lends something is no download: it never goes this way
			continue
		}
		c.noteRemoval(h, why)
		var err error
		if h.Client == stashClient {
			err = c.removeStash(h.ID)
		} else if _, ok := loaderAt(c.Config(), h.Client); isUsenet(h.Client) && (ok || h.Client == sabMain) {
			err = c.usenetFor(h.Client).Delete(h.ID)
		} else if isTorrent(h.Client) && ok { // (a client removed from the settings has nothing to ask)
			err = c.torrentFor(h.Client).Delete(h.ID, !c.sharedFiles(h)) // the torrent AND its files: the disk must not fill up
		}
		if err != nil {
			failed = append(failed, h)
			continue
		}
		if row := c.DB.DlByID(h.Client, h.ID); row != nil && !row.IsReleased {
			c.noteFate(why, row.SizeGB)
		}
		c.DB.DlRelease(h.Client, h.ID)
		if isTorrent(h.Client) {
			c.DB.KVDel(clockKey + h.ID)
		}
	}
	return failed
}

func (c *Ctx) noteRemoval(h Handle, why string) {
	row := c.DB.DlByID(h.Client, h.ID)
	title, key := h.ID, ""
	if row != nil {
		title, key = row.Title, row.ItemKey
	}
	if why == "" {
		why = "no reason given"
	}
	c.DB.AddHistory(key, "download_removed", fmt.Sprintf("%s | %s | by engine", short(title, 90), why))
}

// clientPatience is how many questions in a row (5 s apart: two minutes) a download client may leave unanswered.
const clientPatience = 24

// WaitDone blocks until the file is fully on disk and returns its local path. progress(pct, text) is called while waiting.
func (c *Ctx) WaitDone(h Handle, item Item, progress func(pct float64, text string), stall, maxWait time.Duration) (string, error) {
	if !isUsenet(h.Client) {
		began := time.Now()
		p, err := c.waitTorrent(h, item, progress)
		if err == nil {
			mbs, took := 0.0, time.Since(began).Seconds()
			if h.File != nil && took > 60 {
				mbs = float64(h.File.Size) / 1e6 / took
			}
			c.noteLoader(h.Client, true, mbs)
		} else if _, cut := err.(*cutOff); cut || AsTooSlow(err) {
			c.noteLoader(h.Client, false, 0)
		}
		return p, err
	}
	began := time.Now()
	st, err := c.waitSab(h, item, progress, stall, maxWait)
	if err != nil {
		if !AsAway(err) && !AsNoSpace(err) && !AsFetchWait(err) {
			c.noteLoader(h.Client, false, 0)
		}
		return "", err
	}
	mbs := 0.0
	if row, took := c.DB.DlByID(h.Client, h.ID), time.Since(began).Seconds(); row != nil && took > 60 {
		mbs = row.SizeGB * 1073.7 / took
	}
	c.noteLoader(h.Client, true, mbs)
	return c.sabFile(h, item, st, progress)
}

// waitSab waits until a Usenet program has downloaded and unpacked a job.
func (c *Ctx) waitSab(h Handle, item Item, progress func(pct float64, text string), stall, maxWait time.Duration) (clients.JobStatus, error) {
	s, name, start := c.usenetFor(h.Client), c.LoaderName(h.Client), time.Now()
	lastMove, best := start, -1.0
	var st clients.JobStatus
	// a job SABnzbd cannot get the NZB of (the site says "wait", e.g. a grab limit) must not hold a download slot for hours
	fetchMax := time.Duration(config.Float(c.Config(), "download.fetch_wait_minutes") * float64(time.Minute))
	if fetchMax <= 0 {
		fetchMax = 6 * time.Minute
	}
	var fetchSince time.Time
	misses, lastPct, lastTxt, lost := 0, 0.0, StepQueued, 0
	var left heldJob
	for {
		var err error
		st, err = s.Status(h.ID)
		if err != nil {
			// SABnzbd restarting or a network hiccup is not a bad download: ask again for a while
			if misses++; misses > clientPatience {
				return st, awayOr(name, err)
			}
			progress(lastPct, lastTxt)
			lastMove = time.Now()
			c.sleep(5 * time.Second)
			continue
		}
		misses = 0
		if st.State == "gone" { // between the queue and the history a job can be missing from one answer: look again
			if lost++; lost < 3 {
				c.sleep(5 * time.Second)
				continue
			}
		} else {
			lost = 0
		}
		if st.State == "queued" || st.Behind { // its turn has not come (or SABnzbd is paused): it is neither stalled nor slow
			start, lastMove = time.Now(), time.Now()
			c.TouchStep(item.Key)
		}
		if st.Locked != "" {
			return st, dlErr("%s paused this download by itself: %s", name, st.Locked)
		}
		if e := left.resume(c, item.Key, h, st.Held); e != nil {
			return st, e
		}
		txt := st.State
		if st.State == "fetching" {
			if fetchSince.IsZero() {
				fetchSince = time.Now()
			}
			if time.Since(fetchSince) > fetchMax {
				why := s.FetchProblem(st.Name)
				if why == "" {
					why = "the site asked to wait (grab or API limit?)"
				}
				return st, &FetchWait{DownloadError{fmt.Sprintf("%s could not fetch the NZB after %d min: %s", name, int(fetchMax.Minutes()), why)}}
			}
			lastMove = time.Now() // not a stalled download: the NZB has not even arrived
		} else {
			fetchSince = time.Time{}
		}
		pct := st.Progress * 100
		switch st.State {
		case "fetching":
			txt = StepQueued
		case "queued":
			txt = StepQueued
		case "downloading":
			txt = StepUsenet
		case "post":
			txt = StepPost + "|" + PostSub(st.Msg+" "+st.Action)
			if pc, ok := PostPct(st.Action); ok {
				pct = pc
			}
		}
		progress(pct, txt)
		lastPct, lastTxt = pct, txt
		if st.State == "completed" {
			return st, nil
		}
		if st.State == "failed" {
			if free, full := s.Full(st.Msg); full {
				need := 0.0
				if row := c.DB.DlByID(h.Client, h.ID); row != nil {
					need = row.SizeGB
				}
				return st, &NoSpace{DownloadError{fmt.Sprintf("not enough disk space on the download drive (%.0f GB free, %.0f GB needed)", free, need)}}
			}
		}
		if st.State == "failed" || st.State == "gone" {
			return st, dlErr("%s: %s", name, st.Msg)
		}
		if st.Progress > best+0.001 || st.State == "post" {
			best, lastMove = st.Progress, time.Now()
		}
		if time.Since(lastMove) > stall {
			if !s.Downloading() && !c.wentWellSince(stall) { // nothing at all comes in, for anybody: the news server or the Internet
				return st, &Away{"the news server", "no download receives anything"}
			}
			return st, dlErr("Usenet download stalled")
		}
		if time.Since(start) > maxWait {
			return st, dlErr("download took too long")
		}
		c.sleep(5 * time.Second)
	}
}

// sabFile finds the film in what SABnzbd has just finished.
func (c *Ctx) sabFile(h Handle, item Item, st clients.JobStatus, progress func(pct float64, text string)) (string, error) {
	sp := ""
	if st.Path != nil {
		sp = *st.Path
	}
	for try := 0; try < 24 && strings.TrimSpace(sp) == ""; try++ { // "completed", but where the file is comes a moment later
		progress(100, "Waiting for the finished folder")
		c.sleep(5 * time.Second)
		if now, err := c.usenetFor(h.Client).Status(h.ID); err == nil && now.Path != nil {
			sp = *now.Path
		}
	}
	root := resolveFolder(c.DownloadLocal(sp))
	// For a single-file job SABnzbd can give the path of the FILE itself, not of a folder: that file is the answer.
	if isVideo(root) {
		if f, ok := waitStorageFile(root, 12, func() {
			progress(100, "Waiting for the finished file")
			c.sleep(5 * time.Second)
		}); ok {
			c.noteRoot(h, f)
			return f, nil
		}
		if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
			return "", dlErr("Audiograft cannot see the finished file '%s' (%s says '%s'): check the folder translation in Settings", root, c.LoaderName(h.Client), sp)
		}
		// a release whose name ends in ".mkv": SABnzbd made a FOLDER of that name
	}
	c.noteRoot(h, root)
	if fi, err := os.Stat(root); err == nil && !fi.IsDir() { // one single file, and it is not a video
		_, err := PickFile([]clients.File{{Name: root, Size: fi.Size()}}, item)
		return "", err
	}
	type file struct {
		name string
		size int64
	}
	var files []file
	for try := 0; try < 12; try++ { // SABnzbd may still be moving the folder when it says "completed"
		files = nil
		_ = filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
			if err == nil && !fi.IsDir() {
				rel, _ := filepath.Rel(root, p)
				files = append(files, file{rel, fi.Size()})
			}
			return nil
		})
		ok := false
		for _, f := range files {
			ok = ok || isVideo(f.name)
		}
		if ok {
			break
		}
		progress(100, "Waiting for the finished folder")
		c.sleep(5 * time.Second)
	}
	if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
		return "", dlErr("Audiograft cannot see the finished folder '%s' (%s says '%s'): check the folder translation in Settings", root, c.LoaderName(h.Client), sp)
	}
	var cf []clients.File
	for _, f := range files {
		cf = append(cf, clients.File{Name: f.name, Size: f.size})
	}
	pf, err := PickFile(cf, item)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, pf.Name), nil
}

// torrentRoom is the free space (GB) where a torrent is written, or nil when nobody can tell.
func (c *Ctx) torrentRoom(q clients.TorrentClient, t *clients.Torrent) *float64 {
	free := q.FreeGB() // (of its usual folder)
	if here, _, ok := statDrive(c.DownloadLocal(t.SavePath)); ok && (free == nil || here < *free) {
		free = &here
	}
	return free
}

// waitTorrent waits until the wanted file of a torrent is complete. Torrents are slow, often for days: torrentWatch says
// when one is given up.
func (c *Ctx) waitTorrent(h Handle, item Item, progress func(pct float64, text string)) (string, error) {
	start := time.Now()
	q := c.torrentFor(h.Client)
	watch, speed := c.torrentClock(h) // (after a restart or an update they go on from where they were)
	saved := time.Now()
	rules, slow, ruled := torrentRules{}, 0.0, time.Time{}
	misses, lastPct, began, silent := 0, 0.0, start, start
	var stopped struct {
		at      float64
		times   int
		checked bool
	}
	for {
		t, err := q.One(h.ID)
		var files []clients.File
		if err == nil && t != nil {
			files, err = q.Files(h.ID)
		}
		if err != nil {
			// same patience as for SABnzbd: qBittorrent may only be restarting
			if misses++; misses > clientPatience {
				e := awayOr(c.LoaderName(h.Client), err)
				if !AsAway(e) || misses%clientPatience == 1 && c.otherWorks(h.Client) == "" {
					return "", e
				}
				if off := time.Since(silent); off > gonePatience { // the other one works: it takes over
					return "", &cutOff{DownloadError{fmt.Sprintf("its torrent program has not answered for %.0f min", off.Minutes())}}
				}
			} else if misses == 1 {
				silent = time.Now()
			}
			progress(lastPct, StepTorrent)
			watch.last, speed.last = time.Time{}, time.Time{} // the time it does not answer is not counted against the torrent
			c.TouchStep(item.Key)
			c.sleep(5 * time.Second)
			continue
		}
		misses = 0
		if t == nil {
			return "", dlErr("torrent disappeared from %s", c.LoaderName(h.Client))
		}
		var fi *clients.File
		if h.File == nil && len(files) == 0 {
			fi = &clients.File{}
		} else if h.File == nil { // picked up before its list of files was known
			f, err := PickFile(files, item)
			if err != nil {
				return "", err
			}
			if err := q.OnlyFile(h.ID, files, f.Index); err != nil {
				return "", awayOr(c.LoaderName(h.Client), err)
			}
			h.File = &DlFile{f.Index, f.Name, f.Size}
		}
		for i := range files {
			if files[i].Index == h.File.Index {
				fi = &files[i]
			}
		}
		if fi == nil {
			return "", dlErr("the wanted file is no longer in the torrent")
		}
		lastPct = fi.Progress * 100
		progress(lastPct, StepTorrent)
		if fi.Progress >= 1 && t.State != "checkingDL" && t.State != "checkingResumeData" && t.State != "moving" {
			break
		}
		if t.State == "error" || t.State == "missingFiles" { // its drive is full, or a disk or a network share was away
			if free := c.torrentRoom(q, t); free != nil && *free < 2 {
				return "", &NoSpace{DownloadError{fmt.Sprintf("not enough disk space on the download drive (%.0f GB free, %.0f GB needed)", *free, float64(fi.Size)*(1-fi.Progress)/GB)}}
			}
			if fi.Progress > stopped.at {
				stopped.at, stopped.times = fi.Progress, 0
			}
			if stopped.times++; stopped.times > 3 {
				if stopped.checked || !c.recheck(item.Key, q, t) {
					return "", dlErr("%s error (%s)", c.LoaderName(h.Client), t.State)
				}
				stopped.checked, stopped.times = true, 1 // what is good stays, only the damaged pieces are downloaded again
			}
			_ = q.Resume(h.ID)
			c.TouchStep(item.Key)
			c.sleep(time.Minute)
			continue
		}
		added := start
		if t.AddedOn > 0 {
			added = time.Unix(int64(t.AddedOn), 0)
			began = added // (it may have been under way before a restart)
		}
		connected := c.torrentsConnected(h.Client)
		if !connected && t.Downloaded <= watch.bytes {
			if e := c.cutTooLong(&watch, h.Client); e != nil {
				return "", e
			}
		}
		waiting := notItsTurn(t.State) || c.usenetBusy() || !connected
		if time.Since(ruled) > time.Minute { // they follow the drive
			ruled = time.Now()
			rules, slow = c.torrentRules(fi.Progress)
		}
		if h := watch.idle.Hours(); rescues(c.Config()) && h >= minSilence && t.Downloaded > watch.bytes { // it had stopped, and starts again
			stage := map[bool]string{true: "end", false: "start"}[fi.Progress >= 0.9]
			c.teach(func(l *Learned) { l.silence(stage, h, true) })
		}
		if left := speed.see(time.Now(), fi.Progress, waiting); slow > 0 && left > slow {
			return "", &TooSlow{DownloadError{fmt.Sprintf("torrent too slow: about %.0f h left, more than %.0f h is not worth it", left, slow)}, false}
		}
		if why := watch.see(rules, time.Now(), added, fi.Progress, t.Downloaded, waiting); why != "" {
			if h := watch.idle.Hours(); rescues(c.Config()) && watch.bytes > 0 {
				stage := map[bool]string{true: "end", false: "start"}[watch.progress >= 0.9]
				c.teach(func(l *Learned) { l.silence(stage, h, false) })
			}
			return "", &TooSlow{DownloadError{why}, watch.progress <= 0 && watch.bytes <= 0}
		}
		if c.dropped(h.ID) && t.Downloaded <= watch.bytes {
			return "", &TooSlow{DownloadError{fmt.Sprintf("blocked for %.1f h while others wait for room on the drive", (watch.idle + watch.cut).Hours())}, watch.bytes <= 0}
		}
		if time.Since(saved) > time.Minute {
			saved = time.Now()
			c.keepTorrentClock(h, watch, speed)
		}
		c.TouchStep(item.Key) // a slow torrent is not a stuck file
		c.sleep(10 * time.Second)
	}
	c.DB.KVDel(clockKey + h.ID)
	if took := time.Since(began); rescues(c.Config()) && took > time.Minute {
		c.teach(func(l *Learned) { l.Took = keepLast(append(l.Took, took.Hours())) })
	}
	if t, _ := q.One(h.ID); t != nil && t.ContentPath != "" {
		c.noteRoot(h, c.DownloadLocal(t.ContentPath))
	}
	return c.qbitPath(q, h.ID, h.File.Name, false), nil
}

// recheck asks qBittorrent to compare what it received with what the torrent announces, before the torrent is given up. Not
// when its files are out of sight: everything would be downloaded again. false = it was not asked.
func (c *Ctx) recheck(key string, q clients.TorrentClient, t *clients.Torrent) bool {
	if t.Progress <= 0 || t.State == "missingFiles" && (t.ContentPath == "" || !exists(c.DownloadLocal(t.ContentPath))) {
		return false
	}
	if q.Recheck(t.Hash) != nil {
		return false
	}
	c.Logf(key, "'%s' stopped on an error: what was received is checked before it is given up", short(t.Name, 80))
	return true
}

// ProbeTorrentHeader fetches just the first bytes of a torrent's video file so ffprobe can read its header. The caller
// must delete the returned handle afterwards.
func (c *Ctx) ProbeTorrentHeader(raw Rel, item Item, title, tag string, needBytes int64, timeout time.Duration) (string, Handle, error) {
	h, err := c.StartDownload(raw, item, title, tag, "")
	if err != nil {
		if h.ID != "" {
			c.DeleteDownloads([]Handle{h}, "header look failed")
		}
		return "", Handle{}, err
	}
	if h.File == nil {
		c.DeleteDownloads([]Handle{h}, "header look is only for torrents")
		return "", Handle{}, dlErr("a quick look needs a torrent")
	}
	q := c.torrentFor(h.Client)
	end := time.Now().Add(timeout)
	for time.Now().Before(end) {
		files, err := q.Files(h.ID)
		if err == nil {
			for _, f := range files {
				if f.Index == h.File.Index && int64(f.Progress*float64(f.Size)) >= needBytes {
					return c.qbitPath(q, h.ID, h.File.Name, true), h, nil
				}
			}
		}
		c.sleep(4 * time.Second)
	}
	c.DeleteDownloads([]Handle{h}, "not enough data for a quick look")
	return "", Handle{}, dlErr("not enough data received for a quick look")
}

// waitStorageFile waits a little for a file that SABnzbd announced (it may still be moving it) and says if it is there.
func waitStorageFile(p string, tries int, wait func()) (string, bool) {
	for i := 0; i < tries; i++ {
		if fi, err := os.Stat(p); err == nil {
			return p, !fi.IsDir()
		}
		if i < tries-1 {
			wait()
		}
	}
	return p, false
}

// resolveFolder finds a finished download folder that SABnzbd names slightly differently from the one on disk (a trailing
// dot or space cut off, a name shortened): when the exact folder is missing, the folder next to it whose name starts the
// same way is taken, if there is exactly one.
func resolveFolder(root string) string {
	if _, err := os.Stat(root); err == nil || root == "" {
		return root
	}
	trim := strings.TrimRight(root, ". ")
	if trim != root {
		if _, err := os.Stat(trim); err == nil {
			return trim
		}
	}
	parent, name := filepath.Dir(root), strings.ToLower(strings.TrimRight(filepath.Base(root), ". "))
	ents, err := os.ReadDir(parent)
	if err != nil || name == "" {
		return root
	}
	var hit []string
	for _, e := range ents {
		n := strings.ToLower(e.Name())
		short := strings.TrimRight(n, ". ")
		longer, shorter := name, short
		if len(n) > len(name) {
			longer, shorter = n, name
		}
		// "X.1" is SABnzbd's name for ANOTHER job called X: never one for the other
		if e.IsDir() && len(shorter) >= 20 && !dupSuffix.MatchString(strings.TrimPrefix(longer, shorter)) && (strings.HasPrefix(n, name) || strings.HasPrefix(name, short)) {
			hit = append(hit, e.Name())
		}
	}
	if len(hit) == 1 {
		return filepath.Join(parent, hit[0])
	}
	return root
}

// An indexer that makes SABnzbd wait (grab / API limit) is set aside for a while: its versions are not chosen meanwhile,
// so the files go on with the other indexers instead of waiting in the queue.
var (
	coolMu  sync.Mutex
	cooling = map[string]float64{}
)

// CoolIndexer sets an indexer aside after a fetch wait (download.indexer_cooldown_minutes, 60 by default).
func (c *Ctx) CoolIndexer(name string) {
	if name == "" {
		return
	}
	mins := config.Float(c.Config(), "download.indexer_cooldown_minutes")
	if mins <= 0 {
		mins = 60
	}
	coolMu.Lock()
	defer coolMu.Unlock()
	if cooling[name] < Now() {
		c.Logf("", "Indexer %q made the Usenet program wait for the NZB: its versions are set aside for %d min", name, int(mins))
		c.DB.AddHistory("", "indexer_cooling", fmt.Sprintf("%s set aside for %d min (it asked to wait)", name, int(mins)))
	}
	cooling[name] = Now() + mins*60
}

// IndexerCooling tells whether an indexer is set aside right now: by Audiograft (it made SABnzbd wait) or by Prowlarr
// itself (its own limits: the indexer is disabled until a given time).
func (c *Ctx) IndexerCooling(name string) bool {
	coolMu.Lock()
	defer coolMu.Unlock()
	return name != "" && cooling[name] > Now()
}

// IndexerBlocked is IndexerCooling plus what Prowlarr says (asked at most once a minute).
func (c *Ctx) IndexerBlocked(r Rel) bool {
	if c.IndexerCooling(r.Indexer) {
		return true
	}
	if r.IndexerID == nil {
		return false
	}
	t, off := c.prowlarrDisabled()[*r.IndexerID]
	return off && t.After(time.Now())
}

// prowlarrDisabled are the indexers Prowlarr has switched off for now, and until when (asked at most once a minute; the
// map is never changed after it is returned).
func (c *Ctx) prowlarrDisabled() map[int]time.Time {
	cfg := c.Config()
	if !(config.Bool(cfg, "prowlarr.enabled") && config.Str(cfg, "prowlarr.url") != "") {
		return nil
	}
	coolMu.Lock()
	if Now()-prowlarrAsked > 60 {
		prowlarrAsked = Now()
		coolMu.Unlock()
		off, err := c.Prowlarr().DisabledTill()
		coolMu.Lock()
		if err == nil {
			prowlarrOff = off
		}
	}
	defer coolMu.Unlock()
	return prowlarrOff
}

var (
	prowlarrAsked float64
	prowlarrOff   = map[int]time.Time{}
)

// kvSabPaused remembers which Usenet programs an update paused (true = the only one there was, until 2.81).
const kvSabPaused = "sab_paused_for_update"

// sabResumeEvery is the pause between two tries to start them again (shortened by tests).
var sabResumeEvery = 30 * time.Second

// PauseSabForUpdate pauses the Usenet queues before an update that interrupts the downloads, and remembers it, so that
// the next start (or a failed update) puts them back. It returns false when none was paused.
func (c *Ctx) PauseSabForUpdate() bool {
	var done []string
	for _, l := range UsenetLoaders(c.Config()) {
		if err := c.usenetFor(l.ID).Pause(); err != nil {
			c.Warn("update", "%s could not be paused before the update: %v", l.Name, err)
			continue
		}
		done = append(done, l.ID)
		c.Logf("update", "%s paused during the update: it starts again by itself afterwards", l.Name)
	}
	if len(done) > 0 {
		c.DB.KVSet(kvSabPaused, done)
	}
	return len(done) > 0
}

// ResumeSabAfterUpdate starts the Usenet queues again when an update paused them. It tries for a few minutes, because a
// program may not be ready yet right after a restart.
func (c *Ctx) ResumeSabAfterUpdate() {
	var ids []string
	if !c.DB.KVGet(kvSabPaused, &ids) {
		var old bool
		if !c.DB.KVGet(kvSabPaused, &old) || !old {
			return
		}
		ids = []string{sabMain}
	}
	try := func() (err error) {
		var left []string
		for _, id := range ids {
			if e := c.usenetFor(id).Resume(); e != nil {
				err, left = e, append(left, id)
			} else {
				c.Logf("update", "%s starts downloading again after the update", c.LoaderName(id))
			}
		}
		ids = left
		c.DB.KVSet(kvSabPaused, left)
		return err
	}
	if len(ids) == 0 {
		return
	}
	for i := 0; i < 20; i++ {
		if err := try(); err == nil {
			return
		} else if i == 19 {
			c.Log("update", c.LoaderName(ids[0])+" could not be started again yet, it will be asked again: "+err.Error(), "warn")
			every := 10 * sabResumeEvery
			go func() {
				for try() != nil {
					time.Sleep(every)
				}
			}()
		}
		time.Sleep(sabResumeEvery)
	}
}
