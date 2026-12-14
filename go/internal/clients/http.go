// Package clients talks to Prowlarr, SABnzbd and qBittorrent. Ports of prowlarr.py, sab.py and qbit.py. Like the Python
// version it connects over IPv4 only (a name that also resolves to an unreachable IPv6 address once cost 8 seconds per
// attempt) and reuses connections.
package clients

import (
	"context"
	"github.com/flipou83/audiograft/internal/inflight"
	"net"
	"net/http"
	"net/http/cookiejar"
	"strconv"
	"strings"
	"sync"
	"time"
)

const connectTimeout = 4 * time.Second

func newTransport() *http.Transport {
	d := &net.Dialer{Timeout: connectTimeout}
	return &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return d.DialContext(ctx, "tcp4", addr)
		},
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     90 * time.Second,
	}
}

var (
	mu      sync.Mutex
	clients = map[string]*http.Client{}
)

// shared is one HTTP client per service address.
func shared(base string) *http.Client {
	mu.Lock()
	defer mu.Unlock()
	c := clients[base]
	if c == nil {
		c = &http.Client{Transport: newTransport()}
		inflight.Wrap(c, base)
		clients[base] = c
	}
	return c
}

// withCookies is a client of its own that keeps cookies (qBittorrent's session).
func withCookies() *http.Client {
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Transport: newTransport(), Jar: jar}
	inflight.Wrap(c, "qBittorrent")
	return c
}

// trunc cuts a string to n characters (not bytes), like Python's s[:n].
func trunc(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

func toFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		if err != nil {
			return 0
		}
		return f
	}
	return 0
}
