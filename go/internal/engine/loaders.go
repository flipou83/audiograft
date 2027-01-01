//go:build cgo

package engine

import (
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
)

// The download programs, as many as one wants of each kind. The first ones keep the names they always had in the database
// and in the settings ("qbit" in the section "qbittorrent", "qbit2", "sab"); those added later have a name of their own,
// "t_..." or "u_...", and their settings are under "clients".

const sabMain = "sab"

var usualAddress = config.Str(config.Defaults(), "qbittorrent.url")

// Loader is a download program that is set up.
type Loader struct {
	ID       string `json:"id"` // Handle.Client
	Section  string `json:"-"`  // where its settings are
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	URL      string `json:"url"`
	Category string `json:"category"`
	Rest     bool   `json:"rest"` // it only finishes what it has
}

func isTorrent(client string) bool {
	return client == torrentMain || client == torrentBackup || strings.HasPrefix(client, "t_")
}

func isUsenet(client string) bool { return client == sabMain || strings.HasPrefix(client, "u_") }

// LoaderSection is where the settings of a download program are.
func LoaderSection(id string) string {
	switch id {
	case torrentMain:
		return "qbittorrent"
	case torrentBackup:
		return "qbittorrent2"
	case sabMain:
		return "sabnzbd"
	}
	return "clients." + id
}

func loaderAt(cfg config.Map, id string) (l Loader, ok bool) {
	s := LoaderSection(id)
	at := func(k string) string { return strings.TrimSpace(config.Str(cfg, s+"."+k)) }
	usual := "qbittorrent"
	if isUsenet(id) {
		usual = "sabnzbd"
	}
	l = Loader{ID: id, Section: s, Kind: or(at("kind"), usual), Name: at("name"), URL: at("url"), Category: at("category"), Rest: config.Bool(cfg, s+".rest")}
	if l.Name == "" {
		l.Name = clients.KindNames[l.Kind]
		if id == torrentBackup {
			l.Name += " (backup)"
		}
	}
	ok = l.URL != "" && clients.KindNames[l.Kind] != ""
	if id == torrentMain && l.URL == usualAddress && at("username")+at("password") == "" && !config.Bool(cfg, s+".enabled") {
		ok = false // the address every new installation begins with: nobody typed it
	}
	if isUsenet(id) {
		ok = ok && (id != sabMain || config.Bool(cfg, s+".enabled")) && (l.Kind != "sabnzbd" || at("api_key") != "")
	}
	return l, ok
}

// loaders are the programs of one kind of download, in the order the person gave them.
func loaders(cfg config.Map, torrents bool) (out []Loader) {
	ids, order := []string{sabMain}, "usenet_order"
	if torrents {
		ids, order = []string{torrentMain, torrentBackup}, "torrent_order"
	}
	more, _ := cfg["clients"].(config.Map)
	var added []string
	for id := range more {
		if torrents && strings.HasPrefix(id, "t_") || !torrents && strings.HasPrefix(id, "u_") {
			added = append(added, id)
		}
	}
	slices.Sort(added)
	ids = append(ids, added...)
	given, _ := config.At(cfg, "download."+order).([]any)
	place := func(id string) int {
		if i := slices.Index(given, any(id)); i >= 0 {
			return i
		}
		return len(given)
	}
	slices.SortStableFunc(ids, func(a, b string) int { return place(a) - place(b) })
	seen := map[string]bool{}
	for _, id := range ids {
		l, ok := loaderAt(cfg, id)
		if !ok {
			continue
		}
		at := loaderClient(cfg, l).Address()
		if seen[at] { // twice the same one
			continue
		}
		seen[at] = true
		out = append(out, l)
	}
	return out
}

// TorrentLoaders and UsenetLoaders are the programs that are set up.
func TorrentLoaders(cfg config.Map) []Loader { return loaders(cfg, true) }

// UsenetLoaders are those of Usenet.
func UsenetLoaders(cfg config.Map) []Loader { return loaders(cfg, false) }

func loaderIDs(l []Loader) (out []string) {
	for _, x := range l {
		out = append(out, x.ID)
	}
	return out
}

// TorrentClients lists the torrent programs that are set up.
func TorrentClients(cfg config.Map) []string { return loaderIDs(TorrentLoaders(cfg)) }

// usenetOn and torrentsOn: one of them at least may be given something new.
func usenetOn(cfg config.Map) bool   { return slices.ContainsFunc(UsenetLoaders(cfg), takes) }
func torrentsOn(cfg config.Map) bool { return slices.ContainsFunc(TorrentLoaders(cfg), takes) }
func takes(l Loader) bool            { return !l.Rest }

// LoaderName is how a program is called on the page and in the journal.
func (c *Ctx) LoaderName(id string) string {
	l, _ := loaderAt(c.Config(), id)
	return or(l.Name, id)
}

// addressed is the part that torrents and Usenet have in common.
type addressed interface {
	Address() string
	Version() (string, error)
	Speed() (float64, error)
}

func torrentAt(cfg config.Map, section, kind string) clients.TorrentClient {
	return clients.NewTorrent(kind, config.Str(cfg, section+".url"), config.Str(cfg, section+".username"), config.Str(cfg, section+".password"))
}

func usenetAt(cfg config.Map, section, kind string) clients.UsenetClient {
	return clients.NewUsenet(kind, config.Str(cfg, section+".url"), config.Str(cfg, section+".api_key"), config.Str(cfg, section+".username"), config.Str(cfg, section+".password"))
}

func loaderClient(cfg config.Map, l Loader) addressed {
	if isTorrent(l.ID) {
		return torrentAt(cfg, l.Section, l.Kind)
	}
	return usenetAt(cfg, l.Section, l.Kind)
}

// LoaderVersion asks a program for its version, with the name and the key that are set up.
func LoaderVersion(cfg config.Map, l Loader) (string, error) {
	q := loaderClient(cfg, l)
	v, err := q.Version()
	if err == nil && isUsenet(l.ID) { // (SABnzbd gives its version to anybody: only another question says whether the key is right)
		_, err = q.Speed()
	}
	return clients.KindNames[l.Kind] + " " + strings.TrimPrefix(v, "v"), err
}

// LoaderFolder is where a program puts what is finished, as it writes it itself.
func LoaderFolder(cfg config.Map, l Loader) (string, error) {
	if isTorrent(l.ID) {
		return torrentAt(cfg, l.Section, l.Kind).DefaultSavePath()
	}
	_, done, err := usenetAt(cfg, l.Section, l.Kind).Folders()
	return done, err
}

// LoaderAt is a program that is being set up: what is missing is taken from the settings.
func LoaderAt(cfg config.Map, id string) (Loader, bool) { return loaderAt(cfg, id) }

// torrentFor is the program a torrent lives in.
func (c *Ctx) torrentFor(id string) clients.TorrentClient {
	cfg := c.Config()
	l, _ := loaderAt(cfg, id)
	t := torrentAt(cfg, l.Section, l.Kind)
	if r, ok := t.(*clients.RTorrent); ok {
		r.Erase = c.eraseDownload
	}
	return t
}

// usenetFor is the program an NZB lives in.
func (c *Ctx) usenetFor(id string) clients.UsenetClient {
	cfg := c.Config()
	l, _ := loaderAt(cfg, id)
	u := usenetAt(cfg, l.Section, l.Kind)
	if n, ok := u.(*clients.NZBGet); ok {
		n.Erase = c.eraseDownload
	}
	return u
}

// sab is the first Usenet program: the one asked about what they share (the news servers, for example).
func (c *Ctx) sab() clients.UsenetClient {
	if l := UsenetLoaders(c.Config()); len(l) > 0 {
		return c.usenetFor(l[0].ID)
	}
	return c.usenetFor(sabMain)
}

// eraseDownload deletes what a download left, for the programs that leave it there. Never a folder of the library, nor one
// that is too close to the top.
func (c *Ctx) eraseDownload(p string) error {
	p = c.DownloadLocal(p)
	if !safeRoot(p, c.libraryPaths(c.Config())) {
		return fmt.Errorf("'%s' is not a folder that may be deleted", p)
	}
	return os.RemoveAll(p)
}

// StrangeLoaders are, among the download programs of Radarr or Sonarr, those Audiograft is not connected to. The host may
// be written in another way there: the port says more, and one that is alone of its kind on both sides is that one.
func StrangeLoaders(l []clients.DownloadClient, mine []Loader) (out []clients.DownloadClient) {
	for _, x := range l {
		if !x.Enabled {
			continue
		}
		here, there, known := 0, map[string]bool{}, false
		for _, m := range mine {
			if m.Kind == x.Kind {
				here++
				_, port, _ := net.SplitHostPort(hostPort(m.URL))
				known = known || port == fmt.Sprint(x.Port)
			}
		}
		for _, y := range l {
			if y.Kind == x.Kind && y.Enabled {
				there[fmt.Sprint(y.Host, y.Port)] = true
			}
		}
		if !known && (here != 1 || len(there) != 1) {
			out = append(out, x)
		}
	}
	return out
}

// ---- which one takes the next download

// What is known of a program: how much of its time it is without Internet (see watchClients), what it did with the
// downloads it was given, and how fast it was in the trial where each of them downloads the same torrent.
const (
	loaderScore = "loader_score:"
	loaderOrder = "loader_order:"
)

type loaderNote struct {
	Good  float64 `json:"good"` // downloads finished, and given up (they fade: what happened long ago counts less)
	Bad   float64 `json:"bad"`
	MBs   float64 `json:"mbs"`   // usual speed of a finished download
	Trial float64 `json:"trial"` // speed in the trial, MB/s (-1 = it received nothing)
	First float64 `json:"first"` // seconds before the first byte, in the trial
	At    float64 `json:"at"`    // when the trial was
}

func (c *Ctx) loaderNote(id string) (n loaderNote) {
	c.DB.KVGet(loaderScore+id, &n)
	return n
}

// noteLoader writes down how a download ended. mbs = its speed (0 = not known).
func (c *Ctx) noteLoader(id string, good bool, mbs float64) {
	c.loaderMu.Lock()
	defer c.loaderMu.Unlock()
	n := c.loaderNote(id)
	n.Good, n.Bad = n.Good*.97, n.Bad*.97
	if good {
		n.Good++
		if mbs > 0 {
			if n.MBs == 0 {
				n.MBs = mbs
			}
			n.MBs += (mbs - n.MBs) * .15
		}
	} else {
		n.Bad++
	}
	c.DB.KVSet(loaderScore+id, n)
}

func (c *Ctx) offShare(id string) float64 {
	var h health
	c.DB.KVGet(clientHealth+id, &h)
	return h.Off
}

// worth is how good a program is, compared with the others of the list (the best speed among them is fast).
func (c *Ctx) worth(id string, fast float64) float64 {
	n, up := c.loaderNote(id), 1-c.offShare(id)
	ends := (n.Good + 4) / (n.Good + n.Bad + 4) // (a few failures among the first ones prove nothing)
	speed := .6                                 // not known: neither praised nor punished
	if v := n.speed(); v != 0 && fast > 0 {
		speed = math.Sqrt(max(0, v) / fast)
	}
	return up * up * ends * (.3 + .7*speed)
}

// speed mixes the trial, where all had the same torrent, with what it usually does.
func (n loaderNote) speed() float64 {
	switch {
	case n.Trial != 0 && n.MBs > 0:
		return .5*max(0, n.Trial) + .5*n.MBs
	case n.Trial != 0:
		return n.Trial
	}
	return n.MBs
}

// RankLoaders puts programs in the order in which they are given the downloads. By itself ("auto"), the one that is best
// comes first; one only passes before another when it is clearly better, so that they do not change places all the time.
func (c *Ctx) RankLoaders(l []string, torrents bool) []string {
	l = slices.Clone(l)
	if len(l) < 2 || c.sharing(torrents) == "order" {
		return l
	}
	kv := loaderOrder + map[bool]string{false: "usenet", true: "torrent"}[torrents]
	var was []string
	c.DB.KVGet(kv, &was)
	place := func(id string) int {
		if i := slices.Index(was, id); i >= 0 {
			return i
		}
		return len(was) + slices.Index(l, id)
	}
	given := slices.Clone(l)
	slices.SortStableFunc(l, func(a, b string) int { return place(a) - place(b) })
	fast := 0.0
	for _, id := range l {
		fast = max(fast, c.loaderNote(id).speed())
	}
	w := map[string]float64{}
	for _, id := range l {
		w[id] = c.worth(id, fast)
	}
	for range l { // (a few at most: bubbles are enough)
		for i := 1; i < len(l); i++ {
			if w[l[i]] > 1.15*w[l[i-1]] {
				l[i], l[i-1] = l[i-1], l[i]
			}
		}
	}
	if !slices.Equal(l, given) || len(was) > 0 {
		if keep := slices.Concat(l, slices.DeleteFunc(was, func(id string) bool { return slices.Contains(l, id) })); !slices.Equal(keep, was) {
			c.DB.KVSet(kv, keep)
		}
	}
	return l
}

// sharing: "auto" (Audiograft puts them in order), "order" (the person does) or "share" (each one in turn).
func (c *Ctx) sharing(torrents bool) string {
	k := "download.usenet_share"
	if torrents {
		k = "download.torrent_share"
	}
	if v := config.Str(c.Config(), k); v == "order" || v == "share" {
		return v
	}
	return "auto"
}

// takers are the programs that may be given something new, the one to ask first at the head.
func (c *Ctx) takers(torrents bool) []string {
	var l []string
	for _, x := range loaders(c.Config(), torrents) {
		if !x.Rest {
			l = append(l, x.ID)
		}
	}
	l = c.RankLoaders(l, torrents)
	if c.sharing(torrents) == "share" && len(l) > 1 {
		has := map[string]int{}
		for _, d := range c.DB.DlRows() {
			if !d.IsReleased && d.Root == "" {
				has[d.Client]++
			}
		}
		slices.SortStableFunc(l, func(a, b string) int { return has[a] - has[b] })
	}
	return l
}

var errNoUsenetClient = errors.New("no Usenet program receives new downloads")

// pickUsenet is the program a new NZB goes to: the first that answers.
func (c *Ctx) pickUsenet() (string, error) {
	l := c.takers(false)
	if len(l) == 0 {
		return "", errNoUsenetClient
	}
	for i, id := range l {
		if i == len(l)-1 && i == 0 {
			break // nothing to choose: its own error message will tell what is wrong
		}
		if _, err := c.usenetFor(id).Speed(); err == nil {
			return id, nil
		}
	}
	return l[0], nil
}

// sameDownload lists the programs a download may be written down under: a torrent has the same number whichever of them
// it was given to.
func (c *Ctx) sameDownload(client string) []string {
	if !isTorrent(client) {
		return []string{client}
	}
	out := []string{torrentMain, torrentBackup}
	for _, id := range append(TorrentClients(c.Config()), client) {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// ---- the trial

// LoaderTrial is a trial under way, or the last one.
type LoaderTrial struct {
	On    bool               `json:"on"`
	Now   string             `json:"now"` // the one that is being tried
	Error string             `json:"error"`
	MBs   map[string]float64 `json:"mbs"`
	At    float64            `json:"at"`
}

// trialPage lists the .torrent of the installation discs of Debian: free, small, and shared by thousands of people.
var trialPage = "https://cdimage.debian.org/debian-cd/current/amd64/bt-cd/"

// trialTime is how long each one may take: to find its first peer, and then to show what it can do.
var trialStart, trialRun, trialLook = 90 * time.Second, 30 * time.Second, time.Second

// Trial is the last trial.
func (c *Ctx) Trial() LoaderTrial {
	c.loaderMu.Lock()
	defer c.loaderMu.Unlock()
	return c.trial
}

func (c *Ctx) setTrial(f func(*LoaderTrial)) {
	c.loaderMu.Lock()
	defer c.loaderMu.Unlock()
	f(&c.trial)
}

// TryLoaders has each torrent program download the same torrent, one after the other, and notes how fast it was. What it
// downloaded is deleted at once.
func (c *Ctx) TryLoaders() error {
	list := c.takers(true)
	if len(list) == 0 {
		return errNoTorrentClient
	}
	busy := false
	c.setTrial(func(t *LoaderTrial) {
		if busy = t.On; !busy {
			*t = LoaderTrial{On: true, MBs: map[string]float64{}, At: Now()}
		}
	})
	if busy {
		return errors.New("a trial is already under way")
	}
	go func() {
		err := func() error {
			if gb, _, ok := c.room(); ok && gb < 10 {
				return errors.New("not enough room on the download drive for a trial")
			}
			link, err := clients.DebianTorrent(trialPage)
			if err != nil {
				return err
			}
			kind, file, err := clients.FetchTorrent(link)
			if err != nil || kind != "file" {
				return fmt.Errorf("the torrent of the trial cannot be fetched: %v", err)
			}
			var said []string
			for _, id := range list {
				c.setTrial(func(t *LoaderTrial) { t.Now = id })
				v, first, err := c.tryOne(id, file)
				if err != nil {
					said = append(said, c.LoaderName(id)+": "+short(err.Error(), 100))
					continue
				}
				c.loaderMu.Lock()
				n := c.loaderNote(id)
				n.Trial, n.First, n.At = v, first, Now()
				c.DB.KVSet(loaderScore+id, n)
				c.trial.MBs[id] = v
				c.loaderMu.Unlock()
				said = append(said, fmt.Sprintf("%s: %.1f MB/s", c.LoaderName(id), max(0, v)))
			}
			c.Logf("", "Trial of the torrent programs with the same torrent: %s", strings.Join(said, " · "))
			return nil
		}()
		c.setTrial(func(t *LoaderTrial) {
			t.On, t.Now = false, ""
			if err != nil {
				t.Error = err.Error()
			}
		})
	}()
	return nil
}

func (c *Ctx) tryOne(id string, file []byte) (mbs, first float64, err error) {
	l, _ := loaderAt(c.Config(), id)
	q, hash := c.torrentFor(id), clients.TorrentHash(file)
	if hash == "" {
		return 0, 0, errors.New("the torrent of the trial cannot be read")
	}
	if !q.Connected() {
		return 0, 0, errors.New("no connection to the Internet (VPN?)")
	}
	if t, err := q.One(hash); err != nil {
		return 0, 0, err
	} else if t != nil {
		return 0, 0, errors.New("it already has the torrent of the trial")
	}
	tag := fmt.Sprintf("audiograft-trial-%d", time.Now().UnixNano())
	if err := q.AddFile(file, or(l.Category, "audiograft"), tag, config.Str(c.Config(), l.Section+".save_path")); err != nil {
		return 0, 0, err
	}
	h := Handle{Client: id, ID: hash}
	c.DB.DlAdd(id, hash, "", "trial of the torrent programs", 1, "")
	defer func() {
		for range 3 {
			if len(c.DeleteDownloads([]Handle{h}, "trial of the torrent programs")) == 0 {
				return
			}
			c.sleep(2 * time.Second)
		}
	}()
	type look struct {
		at  time.Time
		got int64
	}
	var looks []look
	began := time.Now()
	for {
		c.sleep(trialLook)
		t, err := q.One(hash)
		if err != nil {
			return 0, 0, err
		}
		now := time.Now()
		if t == nil || t.Downloaded <= 0 {
			if now.Sub(began) > trialStart {
				return -1, 0, nil
			}
			continue
		}
		if len(looks) == 0 {
			first = now.Sub(began).Seconds()
		}
		looks = append(looks, look{now, t.Downloaded})
		// the best stretch of a third of the time: the first seconds are always slow
		for i := range looks {
			if d := now.Sub(looks[i].at); d >= trialRun/3 || t.Progress >= 1 && d >= trialLook {
				mbs = max(mbs, float64(t.Downloaded-looks[i].got)/1e6/d.Seconds())
			}
		}
		if t.Progress >= 1 || now.Sub(looks[0].at) >= trialRun {
			if mbs == 0 {
				mbs = float64(t.Downloaded) / 1e6 / max(1, now.Sub(began).Seconds())
			}
			return mbs, first, nil
		}
	}
}

// trialIsDue: every month, when Audiograft puts them in order itself and one of them has not been tried.
func (c *Ctx) trialIsDue() bool {
	l := c.takers(true)
	if len(l) < 2 || c.sharing(true) != "auto" || config.At(c.Config(), "download.trials") == false || c.Worker != nil && c.Worker.Draining() {
		return false
	}
	c.loaderMu.Lock()
	last := c.trial.At
	c.loaderMu.Unlock()
	if Now()-last < 86400 { // (one that failed: not again at once)
		return false
	}
	return slices.ContainsFunc(l, func(id string) bool { return Now()-c.loaderNote(id).At > 30*86400 })
}

// LoaderInfo is what the page shows of a program.
type LoaderInfo struct {
	Loader
	Group   string  `json:"group"` // torrent | usenet
	Off     float64 `json:"off"`   // share of the last hours without Internet
	Good    int     `json:"good"`
	Bad     int     `json:"bad"`
	MBs     float64 `json:"mbs"`
	Trial   float64 `json:"trial"`
	TrialAt float64 `json:"trial_at"`
	Held    int     `json:"held"` // downloads of Audiograft it has
}

// LoaderInfos lists the programs, in the order in which they are used.
func (c *Ctx) LoaderInfos(torrents bool) (out []LoaderInfo) {
	l := loaders(c.Config(), torrents)
	has := map[string]int{}
	for _, d := range c.DB.DlRows() {
		if !d.IsReleased {
			has[d.Client]++
		}
	}
	var ids []string
	for _, rest := range []bool{false, true} {
		var some []string
		for _, x := range l {
			if x.Rest == rest {
				some = append(some, x.ID)
			}
		}
		if !rest {
			some = c.RankLoaders(some, torrents)
		}
		ids = append(ids, some...)
	}
	for _, id := range ids {
		for _, x := range l {
			if x.ID == id {
				n := c.loaderNote(id)
				out = append(out, LoaderInfo{Loader: x, Group: map[bool]string{false: "usenet", true: "torrent"}[torrents], Off: c.offShare(id), Good: int(math.Round(n.Good)), Bad: int(math.Round(n.Bad)),
					MBs: n.MBs, Trial: n.Trial, TrialAt: n.At, Held: has[id]})
			}
		}
	}
	return out
}

// loaderLines is for the journal.
func (c *Ctx) loaderLines() string {
	var b strings.Builder
	for _, t := range []bool{true, false} {
		l := c.LoaderInfos(t)
		if len(l) == 0 {
			continue
		}
		fmt.Fprintf(&b, "DOWNLOAD PROGRAMS (%s, order: %s):\n", l[0].Group, c.sharing(t))
		for _, x := range l {
			fmt.Fprintf(&b, "  %s [%s, %s]%s: without Internet %.0f %% · %d finished, %d given up · usually %.1f MB/s · trial %.1f MB/s (%.0f days ago) · holds %d\n", x.Name, x.Kind, x.ID,
				map[bool]string{true: " finishes its own"}[x.Rest], 100*x.Off, x.Good, x.Bad, x.MBs, x.Trial, map[bool]float64{true: (Now() - x.TrialAt) / 86400}[x.TrialAt > 0], x.Held)
		}
	}
	return b.String()
}

// IsTorrentLoader tells a torrent program from one of Usenet.
func IsTorrentLoader(id string) bool { return isTorrent(id) }

// LoaderLive is what a program is doing now.
func (c *Ctx) LoaderLive(l Loader) (map[string]any, error) {
	cfg := c.Config()
	v, err := LoaderVersion(cfg, l)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"version": v}
	now, done := []string{}, 0
	if isTorrent(l.ID) {
		q := c.torrentFor(l.ID)
		list, err := q.Torrents(l.Category)
		if err != nil {
			return nil, err
		}
		for _, t := range list {
			if t.Progress >= 1 {
				done++
			} else {
				now = append(now, t.Name)
			}
		}
		out["network"], out["finished"] = q.Connected(), done
		if s, err := q.Speed(); err == nil {
			out["speed"] = s
		}
	} else {
		u := c.usenetFor(l.ID)
		jobs, err := u.Jobs(l.Category)
		if err != nil {
			return nil, err
		}
		for _, j := range jobs {
			if j.Where == "queue" {
				now = append(now, j.Name)
			}
		}
		if s, err := u.Speed(); err == nil {
			out["speed"] = s
		}
		if news, err := u.NewsServers(); err == nil {
			hosts := []string{}
			for _, x := range news {
				hosts = append(hosts, x.Host)
			}
			out["news"] = hosts
		}
	}
	out["now"] = now
	if f, err := LoaderFolder(cfg, l); err == nil {
		out["folder"] = f
	}
	return out, nil
}
