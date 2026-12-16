//go:build cgo

package engine

import (
	"sort"
	"strings"
)

// Bilan is what Audiograft did over a period: files changed, space before/after, codecs before/after, sound added.
type Bilan struct {
	Files      int            `json:"files"`
	Before     int64          `json:"size_before"`
	After      int64          `json:"size_after"`
	Gained     int64          `json:"gained"`
	Lost       int64          `json:"lost"`
	Bigger     int            `json:"bigger"` // files that became bigger
	VideoFrom  map[string]int `json:"video_from"`
	VideoTo    map[string]int `json:"video_to"`
	AudioKinds map[string]int `json:"audio_added"`
	Languages  map[string]int `json:"languages_added"`
	Failed     int            `json:"failed"`
	Nothing    int            `json:"nothing"`
}

var audioKinds = []string{"Atmos", "TrueHD", "DTS-HD", "DTS:X", "DD+", "DTS", "FLAC", "AAC", "AC3"}

// Bilan totals the applied changes made since the given time (0 = since the beginning).
func (d *DB) Bilan(since float64) Bilan {
	b := Bilan{VideoFrom: map[string]int{}, VideoTo: map[string]int{}, AudioKinds: map[string]int{}, Languages: map[string]int{}}
	_, rows := d.Changes("applied", "", 1000000, 0)
	first := func(s string) string {
		if f := strings.Fields(s); len(f) > 0 {
			return strings.ToUpper(f[0])
		}
		return ""
	}
	for _, c := range rows {
		if c.TS < since {
			continue
		}
		b.Files++
		if c.SizeBefore != nil && c.SizeAfter != nil {
			b.Before += *c.SizeBefore
			b.After += *c.SizeAfter
			if x := *c.SizeAfter - *c.SizeBefore; x < 0 {
				b.Gained -= x
			} else if x > 0 {
				b.Lost += x
				b.Bigger++
			}
		}
		if a, v := first(c.VideoBefore), first(c.VideoAfter); a != "" && v != "" {
			b.VideoFrom[a]++
			b.VideoTo[v]++
		}
		for _, a := range c.Added {
			u := strings.ToUpper(a)
			for _, k := range audioKinds {
				if strings.Contains(u, strings.ToUpper(k)) {
					b.AudioKinds[k]++
					break
				}
			}
			for _, w := range strings.FieldsFunc(strings.ToLower(a), func(r rune) bool {
				return r == ' ' || r == '-' || r == '·' || r == '(' || r == ')' || r == ',' || r == '/'
			}) {
				switch w {
				case "fr", "fra", "fre", "french", "français", "francais":
					b.Languages["fr"]++
				case "en", "eng", "english":
					b.Languages["en"]++
				}
			}
		}
	}
	counts := d.ChangeCounts()
	b.Failed, b.Nothing = counts["failed"], counts["nothing"]
	return b
}

// RepairRow is a file whose new version did not pass the checks and that Audiograft is repairing by itself.
type RepairRow struct {
	Key     string  `json:"key"`
	Title   string  `json:"title"`
	Cause   string  `json:"cause"`
	Tries   int     `json:"tries"`
	Max     int     `json:"max"`
	Next    float64 `json:"next"` // when the next try happens (0 = right away)
	Status  string  `json:"status"`
	Note    string  `json:"note"`
	GaveUp  bool    `json:"gave_up"`
	Current string  `json:"current,omitempty"`
}

// VerifyRepairs lists the files whose last attempt failed its verification, with the cause and the next try.
func (c *Ctx) VerifyRepairs() []RepairRow {
	var out []RepairRow
	for _, it := range c.DB.ItemsWithStatus("wanted", "failed", "no_source", "queued", "running", "ready") {
		if !strings.Contains(it.Note, "verification failed") {
			continue
		}
		r := RepairRow{Key: it.Key, Title: it.Title, Cause: VerifyCause(it.Note), Tries: it.FailCount, Max: MaxTries("verify"),
			Status: it.Status, Note: it.Note, Current: it.Current}
		if it.Status == "failed" {
			r.Next = NextTry(it, Now())
			r.GaveUp = r.Next == 0
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Title < out[j].Title })
	return out
}

// RetryVerifications puts every file that failed its verification back in line at once, from the first try.
func (c *Ctx) RetryVerifications() int {
	n := 0
	for _, r := range c.VerifyRepairs() {
		if r.Status != "failed" && r.Status != "wanted" && r.Status != "no_source" {
			continue
		}
		c.DB.UpdateItem(r.Key, F{"status": "wanted", "checked": 0, "fail_count": 0, "step": "", "progress": 0, "note": "verification retried by you"})
		c.DB.UnfailReleases(r.Key)
		c.DB.AddHistory(r.Key, "verify_retry", "retried by you")
		n++
	}
	return n
}
