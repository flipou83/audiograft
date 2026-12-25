//go:build cgo

package engine

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// Which indexers are worth asking? Two sources: the past (every version that ended up in a file, and which indexers
// also had the very same one), and what is measured from now on (time of the answers, number of results).

// IndexerRow is one line of the report.
type IndexerRow struct {
	Name    string  `json:"name"`
	Asked   int     `json:"asked"`   // searches measured
	Fails   int     `json:"fails"`   //
	Secs    float64 `json:"secs"`    // average time of an answer
	Results float64 `json:"results"` // average number of results
	Had     int     `json:"had"`     // versions really used that it had too
	Pct     int     `json:"pct"`     // the same, in percent of all of them
	Only    int     `json:"only"`    // versions that it alone had
	Gave    int     `json:"gave"`    // versions taken from it
}

// IndexerReport is the whole table.
type IndexerReport struct {
	Used int          `json:"used"` // versions used that could be compared
	Rows []IndexerRow `json:"rows"`
	// Best: the smallest group of indexers that had (nearly) all of them, in the order they add the most
	Best    []string `json:"best"`
	BestPct int      `json:"best_pct"`
	Looks   LookStat `json:"looks"`
}

type ixSpeed struct {
	N, Fails, Results int
	Secs              float64
}

const speedKey = "indexer_speed"

func (c *Ctx) noteAnswer(name string, d time.Duration, results int, failed bool) {
	c.health.mu.Lock()
	defer c.health.mu.Unlock()
	if c.health.speeds == nil {
		c.health.speeds = map[string]*ixSpeed{}
		c.DB.KVGet(speedKey, &c.health.speeds)
	}
	s := c.health.speeds[name]
	if s == nil {
		s = &ixSpeed{}
		c.health.speeds[name] = s
	}
	s.N++
	s.Secs += d.Seconds()
	s.Results += results
	if failed {
		s.Fails++
	}
}

func (c *Ctx) saveSpeeds() {
	c.health.mu.Lock()
	defer c.health.mu.Unlock()
	if c.health.speeds != nil {
		c.DB.KVSet(speedKey, c.health.speeds)
	}
}

// Indexers builds the report from the database.
func (c *Ctx) Indexers() IndexerReport {
	rep := IndexerReport{Rows: []IndexerRow{}, Best: []string{}, Looks: c.lookStat()}
	rows := map[string]*IndexerRow{}
	row := func(n string) *IndexerRow {
		if rows[n] == nil {
			rows[n] = &IndexerRow{Name: n}
		}
		return rows[n]
	}
	type used struct {
		title, from string
		gb          float64
	}
	byItem := map[string][]used{}
	seen := map[string]bool{}
	for _, r := range c.DB.q("SELECT item_key,release,indexer,size_gb FROM sources_used WHERE outcome='applied' AND protocol='usenet'") {
		k, t := r.Str(0), r.Str(1)
		if t == "" || seen[k+"|"+t] {
			continue
		}
		seen[k+"|"+t] = true
		byItem[k] = append(byItem[k], used{t, r.Str(2), r.Float(3)})
	}
	var holders []map[string]bool // for each version used, who had it
	for k, l := range byItem {
		have := make([]map[string]bool, len(l))
		for i, u := range l {
			have[i] = map[string]bool{}
			if u.from != "" {
				have[i][u.from] = true
			}
		}
		for _, r := range c.DB.q("SELECT title,indexer,size FROM releases WHERE item_key=? AND protocol='usenet'", k) {
			for i, u := range l {
				if n := r.Str(1); n != "" && sameFiles(r.Str(0), r.Float(2)/GB, u.title, u.gb) {
					have[i][n] = true
				}
			}
		}
		for i, u := range l {
			if len(have[i]) == 0 {
				continue
			}
			rep.Used++
			holders = append(holders, have[i])
			if u.from != "" {
				row(u.from).Gave++
			}
			for n := range have[i] {
				row(n).Had++
				if len(have[i]) == 1 {
					row(n).Only++
				}
			}
		}
	}
	c.health.mu.Lock()
	if c.health.speeds == nil {
		c.health.speeds = map[string]*ixSpeed{}
		c.DB.KVGet(speedKey, &c.health.speeds)
	}
	for n, s := range c.health.speeds {
		if s.N > 0 {
			x := row(n)
			x.Asked, x.Fails, x.Secs, x.Results = s.N, s.Fails, s.Secs/float64(s.N), float64(s.Results)/float64(s.N)
		}
	}
	c.health.mu.Unlock()
	for _, x := range rows {
		if rep.Used > 0 {
			x.Pct = x.Had * 100 / rep.Used
		}
		rep.Rows = append(rep.Rows, *x)
	}
	sort.Slice(rep.Rows, func(i, j int) bool {
		a, b := rep.Rows[i], rep.Rows[j]
		if a.Had != b.Had {
			return a.Had > b.Had
		}
		return a.Name < b.Name
	})
	// the smallest group, by adding each time the one that covers the most of what is left
	left := holders
	for len(left) > 0 && len(rep.Best) < 6 && (rep.Used-len(left))*100 < 98*rep.Used {
		count, best := map[string]int{}, ""
		for _, h := range left {
			for n := range h {
				count[n]++
			}
		}
		for n, k := range count {
			if best == "" || k > count[best] || (k == count[best] && n < best) {
				best = n
			}
		}
		var rest []map[string]bool
		for _, h := range left {
			if !h[best] {
				rest = append(rest, h)
			}
		}
		rep.Best, left = append(rep.Best, best), rest
	}
	if rep.Used > 0 {
		rep.BestPct = (rep.Used - len(left)) * 100 / rep.Used
	}
	return rep
}

// Text is the same for the journal.
func (r IndexerReport) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "INDEXERS (%d versions used and compared; smallest group: %s = %d %%):\n", r.Used, strings.Join(r.Best, " + "), r.BestPct)
	for i, x := range r.Rows {
		if i >= 25 {
			break
		}
		fmt.Fprintf(&b, "  %s: had %d (%d %%), alone %d, taken %d · %d searches, %.1f s, %.0f results, %d failures\n", x.Name, x.Had, x.Pct, x.Only, x.Gave, x.Asked, x.Secs, x.Results, x.Fails)
	}
	l := r.Looks
	fmt.Fprintf(&b, "USENET LOOKS: %d read, %d useless versions avoided, %d of another length, %d not readable (%v), %.0f GB not downloaded; compared with the real file afterwards: %d right, %d wrong\n",
		l.OK, l.Useless, l.OtherCut, l.Failed, l.Why, l.SavedGB, l.Right, l.Wrong)
	return b.String()
}

// ---- how well the reading of the start of the versions works

// LookStat counts it.
type LookStat struct {
	OK      int            `json:"ok"`
	Useless int            `json:"useless"`
	Failed  int            `json:"failed"`
	Why     map[string]int `json:"why"`
	SavedGB float64        `json:"saved_gb"`
	Right   int            `json:"right"` // the real file, once downloaded, had the same tracks
	Wrong   int            `json:"wrong"`
	// OtherCut: films of another length, seen before the download
	OtherCut int `json:"other_cut"`
}

const lookStatKey = "look_stat"

func (c *Ctx) lookStat() (s LookStat) {
	c.DB.KVGet(lookStatKey, &s)
	if s.Why == nil {
		s.Why = map[string]int{}
	}
	return s
}

func (c *Ctx) noteLook(f func(*LookStat)) {
	c.health.mu.Lock()
	defer c.health.mu.Unlock()
	s := c.lookStat()
	f(&s)
	c.DB.KVSet(lookStatKey, s)
}

// lookReason groups the failures.
func lookReason(err error) string {
	t := strings.ToLower(err.Error())
	for _, x := range []struct{ in, out string }{{"no video in the bytes read", "first volume not found"}, {"first volume", "first volume not found"}, {"not a start", "first volume not found"},
		{"compressed or encrypted", "compressed or locked archive"}, {"encrypted", "locked archive"}, {"news server says", "news server"},
		{"indexer answered", "indexer"}, {"nzb", "nzb"}, {"does not say enough", "start not clear enough"}, {"ffprobe", "start not clear enough"}, {"format", "unknown archive"}, {"timeout", "too slow"}} {
		if strings.Contains(t, x.in) {
			return x.out
		}
	}
	return "other: " + short(err.Error(), 60)
}
