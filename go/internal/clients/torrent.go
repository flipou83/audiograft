package clients

import (
	"crypto/sha1"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// TorrentClient is a program that downloads torrents. The words are those of qBittorrent, the first one Audiograft knew:
// the others translate theirs (a State is always one of qBittorrent's, a file that is not wanted has priority 0).
type TorrentClient interface {
	Kind() string // qbittorrent | transmission | deluge | rtorrent
	Address() string
	Version() (string, error)
	Settings() (map[string]any, error)
	Troubles() ([]Trouble, error)
	Connected() bool
	Slowed() bool
	Speed() (float64, error) // MB/s received now
	FreeGB() *float64
	DefaultSavePath() (string, error)
	Categories() ([]string, error)

	Add(link, category, tag, savePath string) error
	AddFile(torrent []byte, category, tag, savePath string) error
	WaitHash(tag string, timeout time.Duration) (string, error)
	FindByName(same func(string) bool, since float64, timeout time.Duration) (string, error)
	Export(hash string) ([]byte, error)

	All() ([]Torrent, error)
	Torrents(category string) ([]Torrent, error)
	One(hash string) (*Torrent, error)
	Files(hash string) ([]File, error)
	WaitFiles(hash string, timeout time.Duration) ([]File, error)
	OnlyFile(hash string, files []File, keep int) error
	Pause(hashes []string) error
	Resume(hash string) error
	Recheck(hash string) error
	Delete(hash string, files bool) error
}

// TorrentKinds are the programs that download torrents, and TorrentNames how they are written.
var TorrentKinds = []string{"qbittorrent", "transmission", "deluge", "rtorrent"}

// KindNames are the names of the download programs.
var KindNames = map[string]string{"qbittorrent": "qBittorrent", "transmission": "Transmission", "deluge": "Deluge", "rtorrent": "rTorrent", "sabnzbd": "SABnzbd", "nzbget": "NZBGet"}

// NewTorrent is the client of a program ("" = qBittorrent).
func NewTorrent(kind, u, user, password string) TorrentClient {
	switch kind {
	case "transmission":
		return NewTransmission(u, user, password)
	case "deluge":
		return NewDeluge(u, password)
	case "rtorrent":
		return NewRTorrent(u, user, password)
	}
	return NewQBit(u, user, password)
}

func (q *QBit) Kind() string    { return "qbittorrent" }
func (q *QBit) Address() string { return q.Base }

// address adds what is missing in front and takes away what people copy behind.
func address(u string, tails ...string) string {
	u = strings.TrimRight(strings.TrimSpace(u), "/")
	if u != "" && !strings.Contains(u, "://") {
		u = "http://" + u
	}
	for _, t := range tails {
		u = strings.TrimRight(strings.TrimSuffix(u, t), "/")
	}
	return u
}

// torrentBase is what the clients other than qBittorrent share. They give the number of the torrent at once when it is
// added: it is kept under the tag that qBittorrent would have put on it.
type torrentBase struct {
	name string
	all  func() ([]Torrent, error)
	file func(string) ([]File, error)
}

var tagged sync.Map // tag -> hash

func (b torrentBase) err(format string, a ...any) error {
	return fmt.Errorf(b.name+": "+format, a...)
}

// WaitHash is the torrent added with that tag.
func (b torrentBase) WaitHash(tag string, _ time.Duration) (string, error) {
	if h, ok := tagged.LoadAndDelete(tag); ok {
		return h.(string), nil
	}
	return "", b.err("the torrent did not appear")
}

// FindByName finds the torrent Prowlarr just sent: the newest first.
func (b torrentBase) FindByName(same func(string) bool, since float64, timeout time.Duration) (string, error) {
	for end := time.Now().Add(timeout); ; time.Sleep(2 * time.Second) {
		l, err := b.all()
		if err != nil {
			return "", err
		}
		slices.SortFunc(l, func(x, y Torrent) int { return int(y.AddedOn - x.AddedOn) })
		for _, t := range l {
			if t.AddedOn >= since-15 && same(t.Name) {
				return t.Hash, nil
			}
		}
		if !time.Now().Add(2 * time.Second).Before(end) {
			return "", b.err("the torrent sent by Prowlarr did not show up (is it the same program?)")
		}
	}
}

// WaitFiles waits until the list of files is known (a magnet link needs time to fetch it).
func (b torrentBase) WaitFiles(h string, timeout time.Duration) ([]File, error) {
	for end := time.Now().Add(timeout); ; time.Sleep(2 * time.Second) {
		l, err := b.file(h)
		if err != nil || len(l) > 0 {
			return l, err
		}
		if !time.Now().Add(2 * time.Second).Before(end) {
			return nil, ErrNoFiles
		}
	}
}

// One is a torrent by its number (nil = it is not there).
func (b torrentBase) One(h string) (*Torrent, error) {
	if h == "" {
		return nil, nil
	}
	l, err := b.all()
	for i := range l {
		if strings.EqualFold(l[i].Hash, h) {
			return &l[i], nil
		}
	}
	return nil, err
}

// fetched is what a link gives: the .torrent file, or the magnet or web link the program must follow itself.
func (b torrentBase) fetched(link string) (file []byte, other string, err error) {
	if !strings.HasPrefix(strings.ToLower(link), "http") {
		return nil, link, nil
	}
	kind, payload, err := FetchTorrent(link)
	if err != nil {
		return nil, "", renamed{err, strings.Replace(err.Error(), "qBittorrent", b.name, 1)}
	}
	if kind == "file" {
		return payload, "", nil
	}
	return nil, string(payload), nil
}

// renamed is the same error, said of another program.
type renamed struct {
	error
	text string
}

func (r renamed) Error() string { return r.text }
func (r renamed) Unwrap() error { return r.error }

func someHashes(hashes []string) []string {
	return slices.DeleteFunc(slices.Clone(hashes), func(h string) bool { return h == "" || h == "all" })
}

func ofCategory(l []Torrent, category string) []Torrent {
	return slices.DeleteFunc(l, func(t Torrent) bool { return !strings.EqualFold(t.Category, category) })
}

// TorrentHash is the number of a torrent, from its .torrent file ("" = it cannot be read).
func TorrentHash(torrent []byte) string {
	if len(torrent) == 0 || torrent[0] != 'd' {
		return ""
	}
	for i := 1; i < len(torrent) && torrent[i] != 'e'; {
		key := bencEnd(torrent, i, 0)
		if key < 0 {
			return ""
		}
		val := bencEnd(torrent, key, 0)
		if val < 0 {
			return ""
		}
		if string(torrent[i:key]) == "4:info" {
			s := sha1.Sum(torrent[key:val])
			return hex.EncodeToString(s[:])
		}
		i = val
	}
	return ""
}

// bencEnd is where the value that begins at i ends (-1 = it is broken).
func bencEnd(b []byte, i, depth int) int {
	if i >= len(b) || depth > 64 {
		return -1
	}
	switch c := b[i]; {
	case c == 'i':
		for j := i + 1; j < len(b); j++ {
			if b[j] == 'e' {
				return j + 1
			}
		}
	case c == 'l' || c == 'd':
		for i++; i < len(b); {
			if b[i] == 'e' {
				return i + 1
			}
			if i = bencEnd(b, i, depth+1); i < 0 {
				return -1
			}
		}
	case c >= '0' && c <= '9':
		for j := i; j < len(b) && j < i+12; j++ {
			if b[j] == ':' {
				n, err := strconv.Atoi(string(b[i:j]))
				if err != nil || n < 0 || n > len(b)-j-1 {
					return -1
				}
				return j + 1 + n
			}
		}
	}
	return -1
}

// MagnetHash is the number of the torrent a magnet link names.
func MagnetHash(link string) string {
	u, err := url.Parse(link)
	if err != nil {
		return ""
	}
	for _, x := range u.Query()["xt"] {
		h, ok := strings.CutPrefix(strings.ToLower(x), "urn:btih:")
		if !ok {
			continue
		}
		if len(h) == 32 {
			if b, err := base32.StdEncoding.DecodeString(strings.ToUpper(h)); err == nil {
				return hex.EncodeToString(b)
			}
		}
		if _, err := hex.DecodeString(h); err == nil && len(h) == 40 {
			return h
		}
	}
	return ""
}

// Speed is what qBittorrent receives now, in MB/s.
func (q *QBit) Speed() (float64, error) {
	var j struct {
		Down float64 `json:"dl_info_speed"`
	}
	b, err := q.get("transfer/info", nil)
	if err != nil {
		return 0, err
	}
	err = json.Unmarshal(b, &j)
	return j.Down / 1e6, err
}

// DebianTorrent finds, in the page that lists them, the .torrent of the smallest installation disc of Debian.
func DebianTorrent(page string) (string, error) {
	c := http.Client{Transport: newTransport(), Timeout: 30 * time.Second}
	resp, err := c.Get(page)
	if err != nil {
		return "", fmt.Errorf("the torrent of the trial cannot be fetched: %w", cause(err))
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	m := reDebian.FindSubmatch(b)
	if resp.StatusCode != http.StatusOK || m == nil {
		return "", fmt.Errorf("the torrent of the trial cannot be found (HTTP %d)", resp.StatusCode)
	}
	return strings.TrimRight(page, "/") + "/" + string(m[1]), nil
}

var reDebian = regexp.MustCompile(`href="(debian-[0-9.]+-amd64-netinst\.iso\.torrent)"`)
