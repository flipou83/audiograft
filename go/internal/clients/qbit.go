package clients

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ErrQbit is anything that went wrong talking to qBittorrent (the message is meant to be read by the user).
var ErrQbit = errors.New("qBittorrent")

func qerr(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrQbit}, a...)...)
}

// ErrLater: the indexer asked to wait, or its site does not answer now. The torrent itself is not to blame.
var ErrLater = errors.New("the torrent cannot be fetched for now")

type laterError struct{ error }

func (laterError) Is(target error) bool { return target == ErrLater }
func (e laterError) Unwrap() error      { return e.error }

const refusedLink = "the torrent link gave HTTP %d (the indexer or Prowlarr refused it): %s"

// FetchTorrent returns ("file", bytes), ("magnet", link) or ("url", link). Redirects are followed by hand because
// Prowlarr often answers with a magnet link. If the link cannot be reached from here, qBittorrent is asked to fetch
// it itself.
func FetchTorrent(link string) (string, []byte, error) {
	c := &http.Client{Transport: newTransport(), Timeout: 60 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	cur := link
	for i := 0; i < 6; i++ {
		resp, err := c.Get(cur)
		if err != nil {
			return "url", []byte(cur), nil
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20)) // a .torrent file is far smaller
		resp.Body.Close()
		loc := resp.Header.Get("Location")
		switch resp.StatusCode {
		case 301, 302, 303, 307, 308:
			if loc != "" {
				if strings.HasPrefix(strings.ToLower(loc), "magnet:") {
					return "magnet", []byte(loc), nil
				}
				base, _ := url.Parse(cur)
				ref, err := url.Parse(loc)
				if err != nil || base == nil {
					return "", nil, qerr("the torrent link redirected to an unreadable address")
				}
				cur = base.ResolveReference(ref).String()
				continue
			}
		}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			return "", nil, laterError{qerr(refusedLink, resp.StatusCode, strings.SplitN(cur, "?", 2)[0])}
		}
		if resp.StatusCode >= 400 {
			return "", nil, qerr(refusedLink, resp.StatusCode, strings.SplitN(cur, "?", 2)[0])
		}
		head := body
		if len(head) > 4000 {
			head = head[:4000]
		}
		tail := body
		if len(tail) > 4000 {
			tail = tail[len(tail)-4000:]
		}
		if len(body) > 0 && body[0] == 'd' && (bytes.Contains(append(append([]byte{}, head...), tail...), []byte("announce")) || bytes.Contains(head, []byte("info"))) {
			return "file", body, nil
		}
		if len(body) >= 7 && strings.ToLower(string(body[:7])) == "magnet:" {
			return "magnet", []byte(strings.TrimSpace(string(body))), nil
		}
		show := body
		if len(show) > 80 {
			show = show[:80]
		}
		return "", nil, qerr("the torrent link did not give a torrent file (the indexer may have sent a web page, for example a login or quota message): %q", show)
	}
	return "", nil, qerr("the torrent link redirected too many times")
}

// QBit is a minimal qBittorrent Web API client.
type QBit struct {
	Base, User, PW string
	s              *qbitSession
	Every          time.Duration // pause between two looks (2 s; shortened by tests)
}

// qbitSession is one login to qBittorrent (its cookie and its connections). Every QBit made with the same address, name
// and password shares it: otherwise each look at a torrent would open a new connection and log in again.
type qbitSession struct {
	c      *http.Client
	logged atomic.Bool
	mu     sync.Mutex // one login at a time
	// a refused password is remembered for a moment: qBittorrent bans an address after a few failed logins
	refused   error
	refusedAt time.Time
}

// refusedPause is how long a refused password is not tried again (shortened by tests).
var refusedPause = 30 * time.Second

var (
	sessionsMu sync.Mutex
	sessions   = map[[3]string]*qbitSession{}
)

func sessionFor(base, user, password string) *qbitSession {
	sessionsMu.Lock()
	defer sessionsMu.Unlock()
	k := [3]string{base, user, password}
	s := sessions[k]
	if s == nil {
		s = &qbitSession{c: withCookies()}
		s.c.Timeout = 60 * time.Second
		sessions[k] = s
	}
	return s
}

// NewQBit accepts "192.168.1.5:8080" and strips "/api/v2", "/api" or "/index.html" from the end.
func NewQBit(u, user, password string) *QBit {
	u = strings.TrimSpace(u)
	if u != "" && !strings.Contains(u, "://") {
		u = "http://" + u
	}
	for _, tail := range []string{"/api/v2", "/api", "/index.html"} {
		if strings.HasSuffix(strings.TrimRight(u, "/"), tail) {
			u = strings.TrimRight(u, "/")
			u = u[:len(u)-len(tail)]
		}
	}
	base, user := strings.TrimRight(u, "/"), strings.TrimSpace(user)
	return &QBit{Base: base, User: user, PW: password, s: sessionFor(base, user, password), Every: 2 * time.Second}
}

func (q *QBit) post(path string, form url.Values, hdr map[string]string) (*http.Response, string, error) {
	r, err := http.NewRequest("POST", q.Base+path, strings.NewReader(form.Encode()))
	if err != nil { // an address with a space or another typing mistake
		return nil, "", err
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	resp, err := q.s.c.Do(r)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b), nil
}

// ensureLogin logs in once, however many goroutines ask at the same time.
func (q *QBit) ensureLogin() error {
	if q.User == "" && q.PW == "" {
		return nil
	}
	s := q.s
	if s.logged.Load() {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.logged.Load() {
		return nil
	}
	if s.refused != nil && time.Since(s.refusedAt) < refusedPause {
		return s.refused
	}
	err := q.login()
	s.refused = nil
	if errors.Is(err, errRefused) {
		s.refused, s.refusedAt = err, time.Now()
	}
	return err
}

// errRefused marks a login that counts against the ban: asking again at once would only make it worse.
var errRefused = errors.New("login refused")

type refusedError struct{ error }

func (e refusedError) Is(target error) bool { return target == errRefused }
func (e refusedError) Unwrap() error        { return e.error }

func (q *QBit) login() error {
	var last *http.Response
	var lastBody string
	for _, hdrs := range []map[string]string{{"Referer": q.Base + "/", "Origin": q.Base}, {}} {
		resp, body, err := q.post("/api/v2/auth/login", url.Values{"username": {q.User}, "password": {q.PW}}, hdrs)
		if err != nil {
			return away(qerr("not reachable at %s: %v", q.Base, err))
		}
		body = strings.TrimSpace(body)
		if body == "Ok." {
			q.s.logged.Store(true)
			return nil
		}
		last, lastBody = resp, body
		if resp.StatusCode < 400 || resp.StatusCode == 401 {
			if v, err := q.s.c.Get(q.Base + "/api/v2/app/version"); err == nil {
				vb, _ := io.ReadAll(v.Body)
				v.Body.Close()
				if v.StatusCode == 200 && strings.TrimSpace(string(vb)) != "" {
					q.s.logged.Store(true)
					return nil
				}
				if resp.StatusCode == 401 && v.StatusCode == 403 { // since 5.2: it lets us in up to here, so the password is wrong
					body, lastBody = "Fails.", "Fails."
				}
			}
		}
		if strings.Contains(strings.ToLower(body), "banned") || body == "Fails." {
			break
		}
	}
	body := lastBody
	switch {
	case strings.Contains(strings.ToLower(body), "banned"):
		return refusedError{away(qerr("qBittorrent has BANNED Audiograft's address after too many failed logins (restart qBittorrent to lift the ban, or wait about an hour, then test again)"))}
	case body == "Fails.":
		return refusedError{away(qerr("qBittorrent refused the user name or password (user '%s', password of %d characters): retype them; the address itself is correct since qBittorrent answered", q.User, len([]rune(q.PW))))}
	case last.StatusCode == 401 || last.StatusCode == 403:
		return away(qerr("qBittorrent answered HTTP %d at %s: in qBittorrent, Options > Web UI, untick 'Enable Cross-Site Request Forgery (CSRF) protection' and 'Enable Host header validation', or tick 'Bypass authentication for clients in whitelisted IP subnets' and add Audiograft's address", last.StatusCode, q.Base))
	case last.StatusCode == 404:
		return away(qerr("qBittorrent answered HTTP 404 at %s: check the address (http://IP:port) and that the Web UI is on", q.Base))
	}
	if body == "" {
		body = "empty answer"
	}
	return away(qerr("qBittorrent login refused (HTTP %d: %s) at %s", last.StatusCode, trunc(body, 80), q.Base))
}

type fileUpload struct {
	name string
	data []byte
}

// call is one API call with automatic login and one retry after a 403 (expired session).
func (q *QBit) call(method, path string, params url.Values, form url.Values, file *fileUpload, retry bool) ([]byte, error) {
	if err := q.ensureLogin(); err != nil {
		return nil, err
	}
	u := q.Base + "/api/v2/" + path
	if len(params) > 0 {
		u += "?" + params.Encode()
	}
	var body io.Reader
	ctype := ""
	if file != nil {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		for k, vs := range form {
			for _, v := range vs {
				_ = mw.WriteField(k, v)
			}
		}
		h := make(map[string][]string)
		h["Content-Disposition"] = []string{fmt.Sprintf(`form-data; name="torrents"; filename="%s"`, file.name)}
		h["Content-Type"] = []string{"application/x-bittorrent"}
		pw, _ := mw.CreatePart(h)
		pw.Write(file.data)
		mw.Close()
		body, ctype = &buf, mw.FormDataContentType()
	} else if form != nil {
		body, ctype = strings.NewReader(form.Encode()), "application/x-www-form-urlencoded"
	}
	r, err := http.NewRequest(method, u, body)
	if err != nil {
		return nil, qerr("the address '%s' is not valid: check it in Settings", q.Base)
	}
	if ctype != "" {
		r.Header.Set("Content-Type", ctype)
	}
	resp, err := q.s.c.Do(r)
	if err != nil {
		return nil, away(qerr("%v", err))
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == 403 && retry {
		q.s.logged.Store(false)
		return q.call(method, path, params, form, file, false)
	}
	if (resp.StatusCode == 401 || resp.StatusCode == 403) && q.User == "" && q.PW == "" {
		return nil, away(qerr("qBittorrent asks for a login but no user name / password is filled in: fill both in (or enable 'Bypass authentication for clients in whitelisted IP subnets' in qBittorrent)"))
	}
	if resp.StatusCode >= 400 {
		err := qerr("qBittorrent %s: HTTP %d", path, resp.StatusCode)
		if awayStatus(resp.StatusCode) || resp.StatusCode == 403 {
			err = away(err)
		}
		return nil, err
	}
	return b, nil
}

func (q *QBit) get(path string, params url.Values) ([]byte, error) {
	return q.call("GET", path, params, nil, nil, true)
}
func (q *QBit) postForm(path string, form url.Values) ([]byte, error) {
	return q.call("POST", path, nil, form, nil, true)
}

// Torrent is the part of qBittorrent's torrent record that Audiograft reads.
type Torrent struct {
	Hash     string  `json:"hash"`
	Name     string  `json:"name"`
	AddedOn  float64 `json:"added_on"`
	Progress float64 `json:"progress"`
	State    string  `json:"state"`
	SavePath string  `json:"save_path"`
	Category string  `json:"category"`
	Tags     string  `json:"tags"`
	Size     int64   `json:"size"`
	// Downloaded is the number of bytes received so far.
	Downloaded int64 `json:"downloaded"`
	// CompletionOn is when the torrent finished (seconds since 1970; 0 or -1 = not finished).
	CompletionOn float64 `json:"completion_on"`
	ContentPath  string  `json:"content_path"`
	Tracker      string  `json:"tracker"`
	Seeds        int     `json:"num_seeds"`    // connected now
	Swarm        int     `json:"num_complete"` // known by the tracker
	Available    float64 `json:"availability"` // copies among the peers (below 1: it cannot be completed; -1: not known)
}

func (q *QBit) torrentList(params url.Values) ([]Torrent, error) {
	b, err := q.get("torrents/info", params)
	if err != nil {
		return nil, err
	}
	var l []Torrent
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, qerr("unreadable answer: %v", err)
	}
	return l, nil
}

// Version is qBittorrent's version string.
func (q *QBit) Version() (string, error) {
	b, err := q.get("app/version", nil)
	return string(b), err
}

// Add gives the torrent to qBittorrent: for a web link the .torrent is downloaded here first (Audiograft just reached
// that link to search, while qBittorrent may not be able to), and the file or the magnet is handed over.
func (q *QBit) Add(link, category, tag, savePath string) error {
	form := addForm(category, tag, savePath)
	var file *fileUpload
	if strings.HasPrefix(strings.ToLower(link), "http") {
		kind, payload, err := FetchTorrent(link)
		if err != nil {
			return err
		}
		if kind == "file" {
			file = &fileUpload{"audiograft.torrent", payload}
		} else {
			form.Set("urls", string(payload))
		}
	} else {
		form.Set("urls", link)
	}
	return q.add(form, file)
}

func addForm(category, tag, savePath string) url.Values {
	form := url.Values{"category": {category}, "tags": {tag}, "firstLastPiecePrio": {"true"}, "sequentialDownload": {"true"},
		"paused": {"false"}, "stopped": {"false"}, "stopCondition": {"None"}} // its own habit may be to leave them stopped ("paused" until version 4)
	if savePath != "" {
		form.Set("savepath", savePath)
		form.Set("autoTMM", "false")
	}
	return form
}

// Export is the .torrent file of a torrent it has (an error while its list of files is not known).
func (q *QBit) Export(h string) ([]byte, error) {
	b, err := q.get("torrents/export", url.Values{"hash": {h}})
	if err == nil && (len(b) == 0 || b[0] != 'd') {
		err = ErrNoFiles
	}
	return b, err
}

// AddFile gives it a .torrent file. What is already in savePath (or in its folder of unfinished files) is checked and kept.
func (q *QBit) AddFile(torrent []byte, category, tag, savePath string) error {
	return q.add(addForm(category, tag, savePath), &fileUpload{"audiograft.torrent", torrent})
}

func (q *QBit) add(form url.Values, file *fileUpload) error {
	b, err := q.call("POST", "torrents/add", nil, form, file, true)
	if err != nil && !strings.HasSuffix(err.Error(), "HTTP 409") { // (409: its "Fails." since 5.2)
		return err
	}
	if err != nil || strings.Contains(string(b), "Fails") {
		return qerr("qBittorrent refused the torrent (it may already be in qBittorrent, or the file is not a valid torrent)")
	}
	return nil
}

// Info lists the torrents carrying a tag.
func (q *QBit) Info(tag string) ([]Torrent, error) {
	if tag == "" { // an empty tag would mean "every torrent without a tag": never what is asked
		return nil, nil
	}
	return q.torrentList(url.Values{"tag": {tag}})
}

// ErrNotListed: qBittorrent accepted the torrent and does not show it. It may have been given a link that nobody can reach.
var ErrNotListed = qerr("torrent did not appear in qBittorrent after 2 minutes (it was accepted but never listed: check qBittorrent's own log, and that it is the same qBittorrent as in Settings)")

// WaitHash waits until the torrent just added shows up (by its tag) and returns its hash.
func (q *QBit) WaitHash(tag string, timeout time.Duration) (string, error) {
	end := time.Now().Add(timeout)
	for time.Now().Before(end) {
		t, err := q.Info(tag)
		if err != nil {
			return "", err
		}
		if len(t) > 0 {
			return t[0].Hash, nil
		}
		time.Sleep(q.Every)
	}
	return "", ErrNotListed
}

// FindByName finds the torrent Prowlarr just sent: newest first, added after `since`, name matches.
func (q *QBit) FindByName(same func(string) bool, since float64, timeout time.Duration) (string, error) {
	end := time.Now().Add(timeout)
	for time.Now().Before(end) {
		l, err := q.torrentList(url.Values{"sort": {"added_on"}, "reverse": {"true"}, "limit": {"40"}})
		if err != nil {
			return "", err
		}
		for _, t := range l {
			if t.AddedOn >= since-15 && same(t.Name) {
				return t.Hash, nil
			}
		}
		time.Sleep(q.Every)
	}
	return "", qerr("the torrent sent by Prowlarr did not show up in qBittorrent (is it the same qBittorrent?)")
}

// File is one file of a torrent.
type File struct {
	Index    int     `json:"index"`
	Name     string  `json:"name"`
	Size     int64   `json:"size"`
	Priority int     `json:"priority"`
	Progress float64 `json:"progress"`
}

// Files is the file list of a torrent.
func (q *QBit) Files(h string) ([]File, error) {
	b, err := q.get("torrents/files", url.Values{"hash": {h}})
	if err != nil {
		return nil, err
	}
	var l []File
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, qerr("unreadable answer: %v", err)
	}
	return l, nil
}

// ErrNoFiles: the torrent is there, its list of files is not.
var ErrNoFiles = qerr("could not get the file list (no peers / metadata?)")

// WaitFiles waits until qBittorrent knows the file list (a magnet link needs time to fetch its metadata).
func (q *QBit) WaitFiles(h string, timeout time.Duration) ([]File, error) {
	end := time.Now().Add(timeout)
	for time.Now().Before(end) {
		f, err := q.Files(h)
		if err != nil {
			return nil, err
		}
		if len(f) > 0 {
			return f, nil
		}
		time.Sleep(q.Every)
	}
	return nil, ErrNoFiles
}

// OnlyFile sets every file of the torrent to "do not download" except the one needed.
func (q *QBit) OnlyFile(h string, files []File, keep int) error {
	var others []string
	for _, f := range files {
		if f.Index != keep {
			others = append(others, strconv.Itoa(f.Index))
		}
	}
	if len(others) > 0 {
		if _, err := q.postForm("torrents/filePrio", url.Values{"hash": {h}, "id": {strings.Join(others, "|")}, "priority": {"0"}}); err != nil {
			return err
		}
	}
	_, err := q.postForm("torrents/filePrio", url.Values{"hash": {h}, "id": {strconv.Itoa(keep)}, "priority": {"7"}})
	return err
}

// Pause stops torrents without removing anything.
func (q *QBit) Pause(hashes []string) error {
	hashes = slices.DeleteFunc(slices.Clone(hashes), func(h string) bool { return h == "" || h == "all" })
	if len(hashes) == 0 {
		return nil
	}
	v := url.Values{"hashes": {strings.Join(hashes, "|")}}
	_, err := q.postForm("torrents/stop", v) // qBittorrent 5
	if err != nil {
		_, err = q.postForm("torrents/pause", v) // 4
	}
	return err
}

// Resume starts again a torrent that stopped on an error (a disk or a network share that was away).
func (q *QBit) Resume(h string) error {
	if h == "" || h == "all" {
		return nil
	}
	_, err := q.postForm("torrents/start", url.Values{"hashes": {h}}) // qBittorrent 5
	if err != nil {
		_, err = q.postForm("torrents/resume", url.Values{"hashes": {h}}) // 4
	}
	return err
}

// Slowed says whether the alternative speed limits are on: the torrents are slow on purpose.
func (q *QBit) Slowed() bool {
	b, err := q.get("transfer/speedLimitsMode", nil)
	return err == nil && strings.TrimSpace(string(b)) == "1"
}

// All lists every torrent, whatever its category (an empty category would mean "those without one").
func (q *QBit) All() ([]Torrent, error) { return q.torrentList(nil) }

// Torrents lists every torrent of a category.
func (q *QBit) Torrents(category string) ([]Torrent, error) {
	return q.torrentList(url.Values{"category": {category}})
}

// FreeGB is the free space (GB) on qBittorrent's download drive, or nil if it cannot be read.
func (q *QBit) FreeGB() *float64 {
	b, err := q.get("sync/maindata", nil)
	if err != nil {
		return nil
	}
	var j struct {
		ServerState struct {
			Free *float64 `json:"free_space_on_disk"`
		} `json:"server_state"`
	}
	if json.Unmarshal(b, &j) != nil || j.ServerState.Free == nil {
		return nil
	}
	v := *j.ServerState.Free / 1073741824
	return &v
}

// One returns a torrent by hash, or nil if qBittorrent no longer has it.
func (q *QBit) One(h string) (*Torrent, error) {
	if h == "" { // an empty hash would answer with somebody else's torrent
		return nil, nil
	}
	l, err := q.torrentList(url.Values{"hashes": {h}})
	if err != nil || len(l) == 0 {
		return nil, err
	}
	return &l[0], nil
}

// Delete deletes a torrent, and its downloaded files unless files is false.
func (q *QBit) Delete(h string, files bool) error {
	if h == "" || h == "all" { // "all" is qBittorrent's word for every torrent
		return nil
	}
	_, err := q.postForm("torrents/delete", url.Values{"hashes": {h}, "deleteFiles": {strconv.FormatBool(files)}})
	return err
}

// DefaultSavePath is the folder qBittorrent saves to by default.
func (q *QBit) DefaultSavePath() (string, error) {
	b, err := q.get("app/defaultSavePath", nil)
	return strings.TrimSpace(string(b)), err
}

// Categories are the names of its categories (each may have a folder of its own).
func (q *QBit) Categories() ([]string, error) {
	b, err := q.get("torrents/categories", nil)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out, nil
}

// Connected says whether qBittorrent has a working way out to the other peers ("connected" or "firewalled"). A client
// whose VPN is down answers normally and downloads nothing. An answer that cannot be read counts as connected.
func (q *QBit) Connected() bool {
	b, err := q.get("transfer/info", nil)
	if err != nil {
		return true
	}
	var j struct {
		Status string `json:"connection_status"`
	}
	return json.Unmarshal(b, &j) != nil || j.Status != "disconnected"
}
