//go:build cgo

package engine

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
)

// Parts of the journal that say what happened since the one before: what the other programs complain about, where the time
// went, and every warning, not only those of the last minutes.

// heap puts together the lines that only differ by a name or a number.
type heap struct {
	n           int
	first, last time.Time
	example     string
	who         map[string]bool
}

type heaps map[string]*heap

var (
	reAnyName = regexp.MustCompile(`'[^']{3,}'|"[^"]{3,}"|\[[^\]]{12,}\]|https?://\S+`)
	reCount   = regexp.MustCompile(`[0-9a-f]{12,}|\d+(?:[.,:]\d+)*`)
	reIPv4    = regexp.MustCompile(`\b\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3}\b`)
)

func (h heaps) add(at time.Time, who, text string) {
	text = strings.Join(strings.Fields(text), " ")
	k := short(reCount.ReplaceAllString(reAnyName.ReplaceAllString(text, "'…'"), "N"), 110)
	x := h[k]
	if x == nil {
		x = &heap{first: at, example: text, who: map[string]bool{}}
		h[k] = x
	}
	x.n++
	x.who[who] = true
	if at.Before(x.first) {
		x.first = at
	}
	if !at.Before(x.last) {
		x.last, x.example = at, text
	}
}

// text lists them, the most frequent first.
func (h heaps) text(indent string, most int, films bool) string {
	var l []*heap
	for _, x := range h {
		l = append(l, x)
	}
	sort.Slice(l, func(i, j int) bool {
		if l[i].n != l[j].n {
			return l[i].n > l[j].n
		}
		return l[i].last.After(l[j].last)
	})
	var b strings.Builder
	for i, x := range l {
		if i == most {
			fmt.Fprintf(&b, "%s(and %d other kinds)\n", indent, len(l)-i)
			break
		}
		when := x.last.Format("01-02 15:04")
		if x.n > 1 {
			when = x.first.Format("01-02 15:04") + " to " + when
		}
		files := ""
		if films {
			files = fmt.Sprintf(", %d files", len(x.who))
		}
		fmt.Fprintf(&b, "%s%d times%s, %s: %s\n", indent, x.n, files, when, short(x.example, 330))
	}
	return b.String()
}

// hideAddresses blanks the public addresses (the one of the house, the one of the VPN).
func hideAddresses(s string) string {
	return reIPv4.ReplaceAllStringFunc(s, func(a string) string {
		if ip := net.ParseIP(a); ip == nil || ip.IsPrivate() || ip.IsLoopback() || ip.IsUnspecified() {
			return a
		}
		return "(an address)"
	})
}

// ProgramsText asks each program what it complains about. clean takes the passwords out, before the lines are cut.
func (c *Ctx) ProgramsText(since time.Time, clean func(string) string) string {
	cfg := c.Config()
	type logPage struct {
		Records []struct {
			Time      time.Time `json:"time"`
			Level     string    `json:"level"`
			Logger    string    `json:"logger"`
			Message   string    `json:"message"`
			Exception string    `json:"exceptionType"`
		} `json:"records"`
	}
	type health []struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	}
	logs := url.Values{"page": {"1"}, "pageSize": {"300"}, "sortKey": {"time"}, "sortDirection": {"descending"}, "level": {"warn"}}
	servarr := func(status func() (string, error), get func(path string, q url.Values, out any) error) func() (string, []string, []clients.Trouble, error) {
		return func() (string, []string, []clients.Trouble, error) {
			v, err := status()
			if err != nil {
				return "", nil, nil, err
			}
			var h health
			var p logPage
			var says []string
			err = get("health", nil, &h)
			for _, x := range h {
				says = append(says, "["+x.Type+"] "+x.Message)
			}
			var t []clients.Trouble
			if e := get("log", logs, &p); e != nil {
				err = e
			}
			for _, r := range p.Records {
				if l := strings.ToLower(r.Level); l == "warn" || l == "error" || l == "fatal" {
					t = append(t, clients.Trouble{At: r.Time, Text: strings.TrimSpace("[" + l + "] " + r.Logger + ": " + r.Message + " " + r.Exception)})
				}
			}
			return v, says, t, err
		}
	}
	const wait = 15 * time.Second
	asks, names := map[string]func() (string, []string, []clients.Trouble, error){}, []string{}
	add := func(name string, f func() (string, []string, []clients.Trouble, error)) {
		names = append(names, name)
		asks[name] = f
	}
	for _, app := range []string{"radarr", "sonarr"} {
		if config.Bool(cfg, app+".enabled") && config.Str(cfg, app+".url") != "" {
			a := c.Arr(app)
			add(capital(app), servarr(a.Status, func(p string, q url.Values, out any) error { return a.Req("GET", p, q, nil, wait, out) }))
		}
	}
	if hasProwlarr(cfg) {
		p := c.Prowlarr()
		add("Prowlarr", servarr(p.Status, func(path string, q url.Values, out any) error { return p.Raw("GET", path, q, nil, wait, out) }))
	}
	if usenetOn(cfg) {
		add("SABnzbd", func() (string, []string, []clients.Trouble, error) {
			v, err := c.sab().Version()
			if err != nil {
				return "", nil, nil, err
			}
			t, err := c.sab().Troubles()
			return v, nil, t, err
		})
	}
	for _, q := range TorrentClients(cfg) {
		name := "qBittorrent"
		if q == torrentBackup {
			name += " (backup)"
		}
		add(name, func() (string, []string, []clients.Trouble, error) {
			v, err := c.qbitFor(q).Version()
			if err != nil {
				return "", nil, nil, err
			}
			t, err := c.qbitFor(q).Troubles()
			var says []string
			if !c.qbitFor(q).Connected() {
				says = append(says, "not connected to the Internet (its VPN?)")
			}
			return v, says, t, err
		})
	}
	if config.Bool(cfg, "bazarr.enabled") && config.Str(cfg, "bazarr.url") != "" {
		add("Bazarr", c.askBazarr)
	}
	out := make([]string, len(names))
	var wg sync.WaitGroup
	for i, n := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, says, l, err := asks[n]()
			var b strings.Builder
			fmt.Fprintf(&b, "  %s %s", n, strings.TrimPrefix(v, n+" "))
			if err != nil {
				fmt.Fprintf(&b, " · cannot be asked: %s", short(clean(err.Error()), 160))
			}
			b.WriteString("\n")
			for _, s := range says {
				fmt.Fprintf(&b, "    says: %s\n", short(strings.Join(strings.Fields(clean(s)), " "), 300))
			}
			h, total := heaps{}, 0
			for _, x := range l {
				if x.At.After(since) {
					h.add(x.At.Local(), "", clean(x.Text))
					total++
				}
			}
			if total == 0 && err == nil && len(says) == 0 {
				b.WriteString("    nothing to say\n")
			}
			b.WriteString(h.text("    ", 15, false))
			out[i] = b.String()
		}()
	}
	wg.Wait()
	return "WHAT THE PROGRAMS SAY (since " + since.Format("01-02 15:04") + "):\n" + hideAddresses(strings.Join(out, ""))
}

func (c *Ctx) askBazarr() (string, []string, []clients.Trouble, error) {
	b := c.bazarr()
	v, err := b.Version()
	if err != nil {
		return "", nil, nil, err
	}
	var h struct {
		Data []struct {
			Object string `json:"object"`
			Issue  string `json:"issue"`
		} `json:"data"`
	}
	var says []string
	err = b.Do("GET", "system/health", nil, nil, 15*time.Second, &h)
	for _, x := range h.Data {
		says = append(says, x.Object+": "+x.Issue)
	}
	var l struct {
		Data []struct {
			At      string `json:"timestamp"`
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"data"`
	}
	if e := b.Do("GET", "system/logs", nil, nil, 15*time.Second, &l); e != nil {
		err = e
	}
	var t []clients.Trouble
	for _, x := range l.Data {
		if !slices.Contains([]string{"WARNING", "ERROR", "CRITICAL"}, strings.TrimSpace(x.Type)) {
			continue
		}
		at, _, _ := strings.Cut(x.At, ",") // "2026-12-25 02:00:00,123"
		if d, e := time.ParseInLocation("2006-01-02 15:04:05", strings.TrimSpace(at), time.Local); e == nil {
			t = append(t, clients.Trouble{At: d, Text: "[" + strings.ToLower(strings.TrimSpace(x.Type)) + "] " + x.Message})
		}
	}
	return v, says, t, err
}

// TroublesText is every warning and error since a moment, those of the same kind together.
func (c *Ctx) TroublesText(since time.Time, clean func(string) string) string {
	h, n := heaps{}, 0
	for _, l := range c.DB.Troubles(float64(since.Unix()), 20000) {
		h.add(time.Unix(int64(l.TS), 0), l.Key, "["+l.Level+"] "+clean(l.Msg))
		n++
	}
	return fmt.Sprintf("\nALL THE WARNINGS AND ERRORS SINCE %s (%d):\n%s", since.Format("01-02 15:04"), n, h.text("  ", 60, true))
}

type spent struct {
	N    int     `json:"n"`
	Secs float64 `json:"secs"`
}

type timesNote struct {
	At float64          `json:"at"`
	By map[string]spent `json:"by"`
}

const timesKey = "journal_times"

// MarkTimes: a journal has just left, the next one counts from here.
func (c *Ctx) MarkTimes() {
	n := timesNote{Now(), map[string]spent{}}
	for _, t := range c.DB.Timings() {
		n.By[t.Phase] = spent{t.N, t.Total}
	}
	c.DB.KVSet(timesKey, n)
}

// TimesText says where the time went since the last journal.
func (c *Ctx) TimesText() string {
	var was timesNote
	if !c.DB.KVGet(timesKey, &was) {
		return "TIMES SINCE THE LAST JOURNAL: known from the next one on\n"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "TIMES SINCE THE LAST JOURNAL (%.1f h; several files at once, so the sum can be longer): %d improved, %d nothing better, %d failed\n", (Now()-was.At)/3600,
		c.DB.CountSince("applied", was.At), c.DB.CountSince("nothing", was.At), c.DB.CountSince("failed", was.At))
	for _, t := range c.DB.Timings() { // the longest in all first
		if n, s := t.N-was.By[t.Phase].N, t.Total-was.By[t.Phase].Secs; n > 0 {
			fmt.Fprintf(&b, "  %s %d times, %.0f s each, %.1f h in all\n", t.Phase, n, s/float64(n), s/3600)
		}
	}
	return b.String()
}

// AgainText names the files that keep failing, with what they say now.
func (c *Ctx) AgainText(days float64) string {
	var b strings.Builder
	rows := c.DB.q("SELECT item_key,MAX(title),COUNT(*),MAX(ts) FROM changes WHERE outcome='failed' AND ts>=? GROUP BY item_key HAVING COUNT(*)>=2 ORDER BY COUNT(*) DESC, MAX(ts) DESC LIMIT 20", Now()-days*86400)
	b.WriteString(c.headwayLines())
	fmt.Fprintf(&b, "FILES THAT FAILED SEVERAL TIMES (%.0f days):\n", days)
	for _, r := range rows {
		state, note := "gone", ""
		if it := c.DB.GetItem(r.Str(0)); it != nil {
			state, note = it.Status, it.Note
		}
		fmt.Fprintf(&b, "  %s (%s): %d times, the last on %s; now %s %s\n", r.Str(1), r.Str(0), r.Int(2), time.Unix(int64(r.Float(3)), 0).Format("01-02 15:04"), state, short(strings.Join(strings.Fields(note), " "), 160))
	}
	if len(rows) == 0 {
		b.WriteString("  none\n")
	}
	return b.String()
}
