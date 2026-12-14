// Package inflight shows which calls to other services are waiting right now, where every goroutine is, and where the
// memory goes: open /api/diagnostics when something looks stuck.
package inflight

import (
	"bytes"
	"net/http"
	"os"
	"runtime/pprof"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type call struct {
	Service, What string
	Start         time.Time
}

var (
	mu    sync.Mutex
	calls = map[int]call{}
	n     int
)

// Track records that a call is waiting; call the returned function when it ends.
func Track(service, what string) func() {
	mu.Lock()
	n++
	id := n
	calls[id] = call{service, what, time.Now()}
	mu.Unlock()
	return func() { mu.Lock(); delete(calls, id); mu.Unlock() }
}

// Waiting is one call that has been waiting for a while.
type Waiting struct {
	Service string `json:"service"`
	What    string `json:"what"`
	Seconds int    `json:"seconds"`
}

// WaitingCalls are the calls waiting at least minSeconds, longest first.
func WaitingCalls(minSeconds int) []Waiting {
	mu.Lock()
	defer mu.Unlock()
	out := []Waiting{}
	for _, c := range calls {
		if s := int(time.Since(c.Start).Seconds()); s >= minSeconds {
			out = append(out, Waiting{c.Service, c.What, s})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Seconds > out[j].Seconds })
	return out
}

type transport struct {
	service string
	base    http.RoundTripper
}

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) {
	done := Track(t.service, r.Method+" "+r.URL.Path)
	defer done()
	return t.base.RoundTrip(r)
}

// Wrap makes an HTTP client's calls visible under a service name.
func Wrap(c *http.Client, service string) {
	if c == nil {
		return
	}
	base := c.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	if _, ok := base.(transport); ok {
		return
	}
	c.Transport = transport{service, base}
}

// Stacks is where every goroutine is right now.
func Stacks() string {
	var b bytes.Buffer
	_ = pprof.Lookup("goroutine").WriteTo(&b, 1)
	s := b.String()
	if len(s) > 60000 {
		s = s[:60000] + "\n…"
	}
	return s
}

// Memory is where the memory goes, in MB: the program itself vs the file cache of the system, which TrueNAS counts as
// the app's RAM but which is given back by itself when something needs it.
func Memory() map[string]int {
	out := map[string]int{}
	if b, err := os.ReadFile("/proc/self/statm"); err == nil {
		if f := strings.Fields(string(b)); len(f) > 1 {
			if v, err := strconv.Atoi(f[1]); err == nil {
				out["program"] = v * 4096 >> 20
			}
		}
	}
	for _, p := range []string{"/sys/fs/cgroup/memory.stat", "/sys/fs/cgroup/memory/memory.stat"} {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		d := map[string]int{}
		for _, l := range strings.Split(string(b), "\n") {
			if f := strings.Fields(l); len(f) == 2 {
				d[f[0]], _ = strconv.Atoi(f[1])
			}
		}
		if v, ok := d["anon"]; ok {
			out["program"] = v >> 20
		} else if v, ok := d["rss"]; ok {
			out["program"] = v >> 20
		}
		if v, ok := d["file"]; ok {
			out["cache"] = v >> 20
		} else {
			out["cache"] = d["cache"] >> 20
		}
		break
	}
	return out
}
