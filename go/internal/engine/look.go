package engine

import (
	"bytes"
	"crypto/tls"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/releases"
	"github.com/flipou83/audiograft/internal/usenet"
)

// A look at the start of a Usenet version: about 10 MB instead of 5 to 80 GB, to know its real picture and its real
// sound tracks (languages, Atmos). It needs the person's Usenet account, typed once in the settings; without it, or at
// the slightest doubt, everything goes on as before: the version is downloaded and measured.

const lookMB = 10

// lookGate: two looks at a time, each on one connection, next to the ones SABnzbd uses.
var lookGate = make(chan struct{}, 2)

type newsAccount struct {
	addr, user, pass string
	tls              bool
	servers          int // how many news servers SABnzbd has (0 = unknown)
}

// lookOff: after a refusal of the account nothing is asked for a while (a wrong password repeated can lock an account).
var lookOff struct {
	sync.Mutex
	until time.Time
}

// looksOn tells whether the versions can be looked at without downloading them.
func (c *Ctx) looksOn() bool {
	cfg := c.Config()
	if !config.Bool(cfg, "usenet.enabled") || config.Str(cfg, "usenet.password") == "" {
		return false
	}
	lookOff.Lock()
	defer lookOff.Unlock()
	return time.Now().After(lookOff.until)
}

// newsAccountFor completes what was typed with what SABnzbd knows (its server, its user name; never its password).
func (c *Ctx) newsAccountFor(addr, user, pass string) (newsAccount, error) {
	a := newsAccount{user: strings.TrimSpace(user), pass: pass}
	addr = strings.TrimSpace(addr)
	if i := strings.Index(addr, "://"); i >= 0 {
		addr = addr[i+3:]
	}
	list, err := c.sab().NewsServers()
	if err == nil {
		a.servers = len(list)
	}
	host, port := addr, 0
	if h, p, e := net.SplitHostPort(addr); e == nil {
		host = h
		port, _ = strconv.Atoi(p)
	}
	for _, s := range list {
		if host == "" || strings.EqualFold(host, s.Host) {
			host, a.tls = s.Host, s.SSL
			if port == 0 {
				port = s.Port
			}
			if a.user == "" {
				a.user = s.User
			}
			break
		}
	}
	if host == "" {
		if err != nil {
			return a, fmt.Errorf("SABnzbd did not give the address of its news server (%v): type it", err)
		}
		return a, errors.New("SABnzbd has no news server: type the address of yours")
	}
	if port == 0 {
		port = 563
	}
	if port == 563 || port == 443 {
		a.tls = true
	}
	a.addr = net.JoinHostPort(host, strconv.Itoa(port))
	return a, nil
}

func dialNews(a newsAccount, limit time.Duration) (*usenet.Conn, net.Conn, error) {
	d := &net.Dialer{Timeout: 15 * time.Second}
	var nc net.Conn
	var err error
	if a.tls {
		host, _, _ := net.SplitHostPort(a.addr)
		nc, err = tls.DialWithDialer(d, "tcp", a.addr, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
	} else {
		nc, err = d.Dial("tcp", a.addr)
	}
	if err != nil {
		return nil, nil, err
	}
	_ = nc.SetDeadline(time.Now().Add(limit))
	n, err := usenet.Dial(nc, a.user, a.pass)
	if err != nil {
		nc.Close()
		return nil, nil, err
	}
	return n, nc, nil
}

// TestUsenet is the "Test" button of the settings.
func (c *Ctx) TestUsenet(addr, user, pass string) (string, error) {
	if pass == "" {
		return "", errors.New("Type the password of your Usenet account first.")
	}
	a, err := c.newsAccountFor(addr, user, pass)
	if err != nil {
		return "", err
	}
	_, nc, err := dialNews(a, 30*time.Second)
	if err != nil {
		return "", err
	}
	nc.Close()
	lookOff.Lock()
	lookOff.until = time.Time{}
	lookOff.Unlock()
	return "The account answers (" + a.addr + ")", nil
}

// The NZB files fetched for a look, kept a moment: the version that is chosen is then handed to SABnzbd without asking
// the indexer a second time (most of them count the files taken each day).
var nzbs = struct {
	sync.Mutex
	m map[string]keptNZB
}{m: map[string]keptNZB{}}

type keptNZB struct {
	b  []byte
	at time.Time
}

func keepNZB(url string, b []byte) {
	nzbs.Lock()
	defer nzbs.Unlock()
	size := len(b)
	for u, x := range nzbs.m {
		if time.Since(x.at) > 2*time.Hour {
			delete(nzbs.m, u)
			continue
		}
		size += len(x.b)
	}
	if size < 100<<20 {
		nzbs.m[url] = keptNZB{b, time.Now()}
	}
}

func getNZB(url string) []byte {
	nzbs.Lock()
	defer nzbs.Unlock()
	if x, ok := nzbs.m[url]; ok && time.Since(x.at) < 2*time.Hour {
		return x.b
	}
	return nil
}

func takeNZB(url string) []byte {
	b := getNZB(url)
	nzbs.Lock()
	delete(nzbs.m, url)
	nzbs.Unlock()
	return b
}

func fetchNZB(url string) ([]byte, error) {
	if b := getNZB(url); b != nil {
		return b, nil
	}
	h := http.Client{Timeout: 60 * time.Second}
	resp, err := h.Get(url)
	if err != nil {
		return nil, errors.New(clients.Redact(err.Error()))
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("the indexer answered %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, errors.New(clients.Redact(err.Error()))
	}
	return withPassword(b, resp.Header), nil
}

var (
	reNamePW = regexp.MustCompile(`\{\{(.+?)\}\}`)
	reNZBTag = regexp.MustCompile(`<nzb[^>]*>`)
)

// withPassword writes in the NZB the password that the site gives beside it (a header, or the name of the file).
// SABnzbd reads it there; the headers do not reach it when the NZB is handed over.
func withPassword(b []byte, h http.Header) []byte {
	pw := h.Get("X-DNZB-Password")
	if m := reNamePW.FindStringSubmatch(h.Get("Content-Disposition")); pw == "" && m != nil {
		pw = m[1]
	}
	at := reNZBTag.FindIndex(b)
	if pw == "" || at == nil {
		return b
	}
	var x bytes.Buffer
	x.Write(b[:at[1]])
	x.WriteString(`<head><meta type="password">`)
	_ = xml.EscapeText(&x, []byte(pw))
	x.WriteString(`</meta></head>`)
	x.Write(b[at[1]:])
	return x.Bytes()
}

// uselessVersion: it cannot be used, no need to download it.
type uselessVersion struct{ why string }

func (u *uselessVersion) Error() string { return u.why }

// LookUsenet reads the start of a version. A *uselessVersion error means "do not download it"; any other error, "unknown".
func (c *Ctx) LookUsenet(key string, row Release) (view releases.View, err error) {
	defer func() {
		var u *uselessVersion
		c.noteLook(func(s *LookStat) {
			switch {
			case err == nil:
				s.OK++
			case errors.As(err, &u):
				s.Useless++
				s.SavedGB += float64(row.Size) / GB
			default:
				s.Failed++
				s.Why[lookReason(err)]++
			}
		})
	}()
	defer func() { // a damaged post must never stop the work: it is only "unknown"
		if r := recover(); r != nil {
			if IsCancelled(r) {
				panic(r)
			}
			view, err = releases.View{}, fmt.Errorf("the start of the post is damaged (%v)", r)
		}
	}()
	none := releases.View{}
	raw := relOf(row)
	if raw.Protocol != "usenet" || raw.DownloadURL == "" {
		return none, errors.New("not a Usenet version")
	}
	lookGate <- struct{}{}
	defer func() { <-lookGate }()
	cfg := c.Config()
	a, err := c.newsAccountFor(config.Str(cfg, "usenet.url"), config.Str(cfg, "usenet.username"), config.Str(cfg, "usenet.password"))
	if err != nil {
		return none, err
	}
	b, err := fetchNZB(raw.DownloadURL)
	if err != nil {
		return none, err
	}
	z, err := usenet.ParseNZB(b)
	if err != nil {
		return none, err
	}
	keepNZB(raw.DownloadURL, b)
	n, nc, err := dialNews(a, 90*time.Second)
	if err != nil {
		var r *usenet.Refusal
		if errors.As(err, &r) && (strings.HasPrefix(r.Line, "48") || strings.HasPrefix(r.Line, "50") || strings.HasPrefix(r.Line, "400")) { // the account is refused, or has no connection left
			lookOff.Lock()
			wait := time.Hour
			if l := strings.ToLower(r.Line); strings.Contains(l, "simultaneous") || strings.Contains(l, "too many") || strings.Contains(l, "connection") {
				wait = 10 * time.Minute // only busy: nothing is wrong with the password
			}
			lookOff.until = time.Now().Add(wait)
			lookOff.Unlock()
			c.Warn("", "Usenet account: %v. The versions are downloaded to be measured, as before; next try in %.0f min", err, wait.Minutes())
		}
		return none, err
	}
	defer nc.Close()
	// articles missing for good: the download would end in "cannot be completed". Only said when SABnzbd has this one
	// server (another one could have what is missing here).
	if a.servers == 1 {
		if gone, repair, e := usenet.Holes(n, z, 60); e == nil && gone > max(repair, 0.10)+0.15 {
			return none, &uselessVersion{fmt.Sprintf("about %.0f %% of it is no longer on the news server, more than it can repair", gone*100)}
		}
	}
	in, head, err := usenet.Head(n, z, lookMB<<20, usenet.MaxTry)
	if err != nil {
		if in.Encrypted && !z.Password() {
			return none, &uselessVersion{"it is locked with a password nobody gives"}
		}
		if no := (*usenet.NotUsable)(nil); errors.As(err, &no) {
			return none, &uselessVersion{no.Error()}
		}
		return none, err
	}
	if e := strings.ToLower(filepath.Ext(in.Name)); e != "" && c.sabRefuses(e) {
		return none, &uselessVersion{"it is a " + e + " file, and SABnzbd is set to refuse those"}
	}
	dir, err := os.MkdirTemp("", "ag-look-")
	if err != nil {
		return none, err
	}
	defer os.RemoveAll(dir)
	ext := strings.ToLower(filepath.Ext(in.Name))
	if ext == "" {
		ext = ".mkv"
	}
	p := filepath.Join(dir, "start"+ext)
	if err := os.WriteFile(p, head, 0o600); err != nil {
		return none, err
	}
	mi, err := media.Probe(p, media.DefaultOptions)
	if err != nil {
		return none, err
	}
	if marks, e := media.Chapters(p); e == nil { // (kept even when the version is not taken: another one may need them)
		long := mi.Duration
		if !usenet.SaysLength(head) {
			long = 0
		}
		c.noteChapters(key, row.Title, row.Guid, long, marks)
	}
	view, err = viewOfStart(row, mi)
	if !usenet.SaysLength(head) {
		view.Length = 0
	}
	return view, err
}

// sabRefuses says whether SABnzbd is set to stop the downloads that hold this type of file (".avi").
func (c *Ctx) sabRefuses(ext string) bool {
	refused.Lock()
	defer refused.Unlock()
	if time.Since(refused.at) > time.Hour {
		if l, err := c.sab().RefusedTypes(); err == nil {
			refused.l, refused.at = l, time.Now()
		}
	}
	return slices.Contains(refused.l, ext)
}

var refused struct {
	sync.Mutex
	l  []string
	at time.Time
}

// viewOfStart turns what the start of a file says into what is known of the version. All of it must be there: half an
// answer is no answer.
func viewOfStart(row Release, mi *media.Info) (releases.View, error) {
	if mi.Video == nil || mi.Video.Codec == "" || mi.Video.Height == 0 || len(mi.Audio) == 0 {
		return releases.View{}, errors.New("the start of the file does not say enough")
	}
	for _, t := range mi.Audio {
		if t.Channels == 0 || t.Cls == "" {
			return releases.View{}, errors.New("the start of the file does not say enough about its sound")
		}
	}
	v := releases.ApplyProbe(viewOf(row), mi, true)
	v.Video.Exact = false
	v.Video.Kbps = nil // the start does not give the average of the film: it stays estimated from the size
	return v, nil
}

// measure tells what a version really holds: from its start when that is possible, else by downloading it all.
func (c *Ctx) measure(key string, item Item, row Release) (releases.View, error) {
	if c.looksOn() && relOf(row).Protocol == "usenet" && c.Reattach(item, row.Guid) == nil {
		t0 := time.Now()
		v, err := c.LookUsenet(key, row)
		c.DB.AddTiming("dl:look", time.Since(t0).Seconds())
		var u *uselessVersion
		if err == nil {
			c.noteLook(func(s *LookStat) { s.SavedGB += float64(row.Size) / GB })
			c.Logf(key, "  read at the start only (%d MB instead of %.1f GB): '%s'", lookMB, float64(row.Size)/GB, short(row.Title, 70))
			return v, nil
		}
		if errors.As(err, &u) {
			return releases.View{}, err
		}
		c.Logf(key, "  the start of '%s' could not be read (%v): downloading it to know", short(row.Title, 60), err)
	}
	return c.ScanReleaseFull(key, item, row)
}

// tracksText: what matters in a list of tracks, to see whether two lists say the same.
func tracksText(ts []media.AudioTrack) string {
	var l []string
	for _, t := range ts {
		l = append(l, t.Lang+" "+t.Cls)
	}
	sort.Strings(l)
	return strings.Join(l, ",")
}

// lookBefore reads the start of the versions about to be downloaded, once each. true: one of them is not what its name
// says (or cannot be used), so the plan must be made again before anything is downloaded.
func (c *Ctx) lookBefore(key string, item Item, cands []*Cand, need []string, looked, failed map[string]bool, duration float64) bool {
	if !c.looksOn() {
		return false
	}
	rows := map[string]Release{}
	type one struct {
		g   string
		cd  *Cand
		row Release
		v   releases.View
		err error
	}
	var todo []*one
	for _, g := range need {
		cd := findCand(cands, g)
		if cd == nil || looked[g] || cd.Cached || cd.Raw.Protocol != "usenet" {
			continue
		}
		looked[g] = true
		if len(rows) == 0 {
			for _, r := range c.DB.ListReleases(key) {
				rows[r.Guid] = r
			}
		}
		row, ok := rows[g]
		if !ok || measuredLevel(row.Probed, viewOf(row)) >= reallyRead || c.Reattach(item, g) != nil {
			continue
		}
		todo = append(todo, &one{g: g, cd: cd, row: row})
	}
	if len(todo) == 0 {
		return false
	}
	c.Step(key, "Reading the start of the version before downloading it", 0)
	var wg sync.WaitGroup
	for _, x := range todo { // two at a time (see lookGate)
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					x.err = fmt.Errorf("%v", r) // unknown: downloaded as before
				}
			}()
			x.v, x.err = c.LookUsenet(key, x.row)
		}()
	}
	wg.Wait()
	again := false
	for _, x := range todo {
		g, cd, row, v, err := x.g, x.cd, x.row, x.v, x.err
		var u *uselessVersion
		if errors.As(err, &u) {
			c.Logf(key, "Not downloaded: '%s': %s", short(row.Title, 70), u.why)
			c.DB.AddAttempt(key, g, row.Title, "failed", u.why)
			c.DB.MarkRelease(key, g, "failed")
			failed[g] = true
			again = true
			continue
		}
		if err != nil {
			continue // unknown: downloaded as before
		}
		by := viewOf(row)
		c.DB.SetReleaseInfo(key, g, v, 2)
		why := c.refusedCut(key, v.Length)
		if !c.unreadable(item) && wrongLength(duration, v.Length) { // (an unreadable file has only a rough length)
			why = fmt.Sprintf("durations too different (%.0fs vs %.0fs): another cut?", duration, v.Length)
		}
		if why != "" {
			c.Logf(key, "Not downloaded: '%s': %s", short(row.Title, 70), why)
			c.noteLook(func(s *LookStat) { s.OtherCut++; s.SavedGB += float64(row.Size) / GB })
			failed[g] = true
			again = true
			continue
		}
		nv := vidOfGuess(v.Video)
		perhaps := cd.S.Perhaps
		cd.S.Perhaps = false
		if !perhaps && len(releases.Mismatch(by, v)) == 0 && tracksText(cd.S.Tracks) == tracksText(v.Audio) {
			continue
		}
		c.Logf(key, "Read before downloading: '%s' really has: %s %s %s, %s", short(row.Title, 70), v.Video.Codec, v.Video.Res, v.Video.HDR, tracksText(v.Audio))
		cd.S.Video, cd.S.Tracks = nv, v.Audio
		if e := estimateKbps(row.Size, duration, v.Audio); e != nil {
			cd.S.EstKBPS = *e
		}
		again = true
	}
	return again
}
