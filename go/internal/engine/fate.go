//go:build cgo

package engine

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// What became of the downloads: the journal says how much was fetched for nothing, and why, so that it can be reduced.

type fate struct {
	N  int     `json:"n"`
	GB float64 `json:"gb"`
}

const (
	fateKey  = "download_fate" // day -> reason -> how many, how big
	fateDays = 14
)

var reNumber = regexp.MustCompile(`\d+(?:[.,]\d+)?`)

// noteFate counts one download that leaves the disk.
func (c *Ctx) noteFate(why string, gb float64) {
	why = short(reNumber.ReplaceAllString(why, "N"), 70)
	c.health.mu.Lock()
	defer c.health.mu.Unlock()
	all := map[string]map[string]fate{}
	c.DB.KVGet(fateKey, &all)
	day := time.Now().Format("2006-01-02")
	if all[day] == nil {
		all[day] = map[string]fate{}
	}
	f := all[day][why]
	all[day][why] = fate{f.N + 1, f.GB + gb}
	for d := range all {
		if d < time.Now().AddDate(0, 0, -fateDays).Format("2006-01-02") {
			delete(all, d)
		}
	}
	c.DB.KVSet(fateKey, all)
}

// DownloadsText is the part of the journal about them.
func (c *Ctx) DownloadsText(days int) string {
	all := map[string]map[string]fate{}
	c.DB.KVGet(fateKey, &all)
	sum, total := map[string]fate{}, fate{}
	from := time.Now().AddDate(0, 0, -days+1).Format("2006-01-02")
	for d, l := range all {
		if d < from {
			continue
		}
		for why, f := range l {
			s := sum[why]
			sum[why] = fate{s.N + f.N, s.GB + f.GB}
			total = fate{total.N + f.N, total.GB + f.GB}
		}
	}
	var used fate
	films := 0
	since := Now() - float64(days)*86400
	for _, r := range c.DB.q("SELECT COUNT(*),COALESCE(SUM(size_gb),0),COUNT(DISTINCT item_key) FROM sources_used WHERE outcome='applied' AND ts>=?", since) {
		used, films = fate{int(r.Int(0)), r.Float(1)}, int(r.Int(2))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "DOWNLOADS (%d days): %d left the disk, %.0f GB; %d versions went into %d finished files (%.0f GB). Why they left:\n", days, total.N, total.GB, used.N, films, used.GB)
	var l []string
	for why := range sum {
		l = append(l, why)
	}
	sort.Slice(l, func(i, j int) bool {
		if sum[l[i]].GB != sum[l[j]].GB {
			return sum[l[i]].GB > sum[l[j]].GB
		}
		return l[i] < l[j]
	})
	for i, why := range l {
		if i == 25 {
			fmt.Fprintf(&b, "  (and %d other reasons)\n", len(l)-i)
			break
		}
		fmt.Fprintf(&b, "  %d · %.0f GB · %s\n", sum[why].N, sum[why].GB, why)
	}
	return b.String()
}
