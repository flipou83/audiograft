//go:build cgo

package engine

import (
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/flipou83/audiograft/internal/arr"
	"github.com/flipou83/audiograft/internal/clients"
)

// Rel is a release found by a search (Prowlarr, or Radarr/Sonarr themselves). It is also what is written in the release
// database (raw column), so a download can be started again after a restart.
type Rel struct {
	GUID          string   `json:"guid"`
	Title         string   `json:"title"`
	Indexer       string   `json:"indexer"`
	IndexerID     *int     `json:"indexerId"`
	Protocol      string   `json:"protocol"`
	Size          int64    `json:"size"`
	Seeders       int      `json:"seeders"`
	CFScore       int      `json:"customFormatScore"`
	DownloadURL   string   `json:"downloadUrl"`
	MagnetURL     string   `json:"magnetUrl"`
	InfoHash      string   `json:"infoHash"`
	Languages     []string `json:"languages"`
	CustomFormats []string `json:"customFormats"`
	Rejections    []string `json:"rejections"`
	FullSeason    bool     `json:"fullSeason"`
	Prowlarr      bool     `json:"prowlarr"`

	notIn string // the torrent client that must not take it (it has just received nothing there)
}

// Skip is not an error: nothing to do, nothing suitable, or a refusal. Space is true when the disk is full (not the
// fault of one version).
type Skip struct {
	Msg   string
	Space bool
	Later bool // the indexer asked to wait: the version is good, it is asked for again another day
	None  bool // nothing (left) that would do: the other kind of download may be tried
}

func (s *Skip) Error() string { return s.Msg }

func skipf(format string, a ...any) *Skip { return &Skip{Msg: fmt.Sprintf(format, a...)} }

// Prepared means the preparation found something better and everything needed is written down: the file waits in the
// 'ready' pool for a free download slot.
type Prepared struct{ Msg string }

func (p *Prepared) Error() string { return p.Msg }

// UpToDate means the name-level check found nothing better (nothing was downloaded).
type UpToDate struct{ Msg string }

func (u *UpToDate) Error() string { return u.Msg }

// Cancelled is panicked by Step when you pressed Cancel; RunGuarded recovers it.
type Cancelled struct{}

// IsCancelled says whether a recovered panic value is a cancellation.
func IsCancelled(v any) bool { _, ok := v.(Cancelled); return ok }

// DownloadError: a download could not be started, or failed, or stalled.
type DownloadError struct{ Msg string }

func (e *DownloadError) Error() string { return e.Msg }

func dlErr(format string, a ...any) error { return &DownloadError{fmt.Sprintf(format, a...)} }

// TooSlow: a torrent would take too long, it is dropped and not started again.
type TooSlow struct {
	DownloadError
	Nothing bool // not one byte was ever received
}

// FetchWait: SABnzbd could not get the NZB (the indexer asked to wait: a grab or API limit, for example).
type FetchWait struct{ DownloadError }

// NoSpace: the download drive has no room (and waiting did not help).
type NoSpace struct{ DownloadError }

// Away: a service (SABnzbd, qBittorrent, Prowlarr, Radarr, Sonarr) does not answer. No release and no film is to blame:
// nothing is written down against them, and the work waits until the service is back.
type Away struct{ Service, Why string }

func (e *Away) Error() string { return e.Service + " does not answer: " + e.Why }

// AsAway tests the error kind.
func AsAway(err error) bool { var t *Away; return errors.As(err, &t) }

// awayOr turns the error of a client into Away when the service could not be reached; any other error stays as it is.
func awayOr(service string, err error) error {
	var a *arr.Error // Radarr and Sonarr: no answer at all, or the one of a program that is starting
	if errors.Is(err, clients.ErrAway) || errors.As(err, &a) && (a.Code == 0 || a.Code >= 502 && a.Code <= 504) {
		return &Away{service, short(err.Error(), 160)}
	}
	return err
}

// AsTooSlow / AsNoSpace test the error kinds.
func AsTooSlow(err error) bool   { var t *TooSlow; return errors.As(err, &t) }
func AsNoSpace(err error) bool   { var t *NoSpace; return errors.As(err, &t) }
func AsFetchWait(err error) bool { var t *FetchWait; return errors.As(err, &t) }

// Handle points at a download in a client.
type Handle struct {
	Client string  `json:"client"` // sab | qbit
	ID     string  `json:"id"`
	File   *DlFile `json:"file,omitempty"`
}

// DlFile is the video file of a torrent that is wanted.
type DlFile struct {
	Index int    `json:"index"`
	Name  string `json:"name"`
	Size  int64  `json:"size"`
}

// BoundedMap forgets its oldest entries past a limit: caches must never grow forever.
type BoundedMap[K comparable, V any] struct {
	mu    sync.Mutex
	limit int
	m     map[K]V
	order []K
}

// NewBounded makes a bounded map.
func NewBounded[K comparable, V any](limit int) *BoundedMap[K, V] {
	return &BoundedMap[K, V]{limit: limit, m: map[K]V{}}
}

// Get reads a value.
func (b *BoundedMap[K, V]) Get(k K) (V, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	v, ok := b.m[k]
	return v, ok
}

// Set stores a value, dropping the oldest ones past the limit.
func (b *BoundedMap[K, V]) Set(k K, v V) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.m[k]; !ok {
		b.order = append(b.order, k)
	}
	b.m[k] = v
	for len(b.m) > b.limit && len(b.order) > 0 {
		delete(b.m, b.order[0])
		b.order = b.order[1:]
	}
}

// Delete forgets a key.
func (b *BoundedMap[K, V]) Delete(k K) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.m, k)
	for i, x := range b.order {
		if x == k {
			b.order = append(b.order[:i], b.order[i+1:]...)
			break
		}
	}
}

func short(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func capital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

const GB = 1024 * 1024 * 1024
