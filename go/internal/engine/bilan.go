//go:build cgo

package engine

import (
	"slices"
	"sort"
	"strings"
	"time"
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
	Pictures   map[string]int `json:"pictures"` // what the new pictures have that the old ones had not: 2160p, av1, dv...
	Days       []BilanDay     `json:"days"`     // the period in equal parts, oldest first
}

// BilanDay is one part of the period: an hour, a day, three days or a month.
type BilanDay struct {
	From  float64 `json:"from"`
	To    float64 `json:"to"`
	Files int     `json:"files"`
	Net   int64   `json:"net"` // what the files grew by (negative = space given back)
}

// Cut divides the applied changes between the moments given (n+1 moments make n parts).
func (d *DB) Cut(at []time.Time) []BilanDay {
	out := make([]BilanDay, 0, len(at))
	for i := 1; i < len(at); i++ {
		out = append(out, BilanDay{From: float64(at[i-1].Unix()), To: float64(at[i].Unix())})
	}
	if len(out) == 0 {
		return out
	}
	for _, r := range d.q("SELECT ts, size_after-size_before FROM changes WHERE outcome='applied' AND ts>=?", out[0].From) {
		ts := r.Float(0)
		i := sort.Search(len(out), func(i int) bool { return out[i].To > ts })
		if i == len(out) {
			continue
		}
		out[i].Files++
		if r[1] != nil {
			out[i].Net += r.Int(1)
		}
	}
	return out
}

// FirstApplied is when the first file was improved (0 = never).
func (d *DB) FirstApplied() float64 {
	if r := d.q("SELECT MIN(ts) FROM changes WHERE outcome='applied'"); len(r) > 0 && r[0][0] != nil {
		return r[0].Float(0)
	}
	return 0
}

var audioKinds = []string{"Atmos", "TrueHD", "DTS-HD", "DTS:X", "DD+", "DTS", "FLAC", "AAC", "AC3"}

// Bilan totals the applied changes made since the given time (0 = since the beginning).
func (d *DB) Bilan(since float64) Bilan {
	b := Bilan{VideoFrom: map[string]int{}, VideoTo: map[string]int{}, AudioKinds: map[string]int{}, Languages: map[string]int{}, Pictures: map[string]int{}}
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
		if c.VideoBefore != "" {
			had := strings.Fields(strings.ToLower(c.VideoBefore))
			for _, w := range strings.Fields(strings.ToLower(c.VideoAfter)) {
				if !slices.Contains(had, w) && !strings.HasPrefix(w, "~") && w != "mbps" {
					b.Pictures[w]++
				}
			}
		}
		for _, a := range c.Added {
			u := strings.ToUpper(a)
			if slices.Contains(strings.Fields(u), "DD") { // how the names of the tracks say AC3
				b.AudioKinds["AC3"]++
				u = ""
			}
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
	b.Failed, b.Nothing = d.CountSince("failed", since), d.CountSince("nothing", since)
	return b
}

// RepairRow is a file whose new version did not pass the checks and that Audiograft is repairing by itself.
type RepairRow struct {
	Key    string  `json:"key"`
	Title  string  `json:"title"`
	Cause  string  `json:"cause"`
	Tries  int     `json:"tries"`
	Max    int     `json:"max"`
	Next   float64 `json:"next"` // when the next try happens (0 = right away)
	Status string  `json:"status"`
	Note   string  `json:"note"`
	GaveUp bool    `json:"gave_up"`
}

// VerifyRepairs lists the files whose last attempt failed its verification, with the cause and the next try.
func (c *Ctx) VerifyRepairs() []RepairRow {
	var out []RepairRow
	for _, it := range c.DB.ItemsWithStatus("wanted", "failed", "no_source", "queued", "running", "ready") {
		if !strings.Contains(it.Note, "verification failed") {
			continue
		}
		r := RepairRow{Key: it.Key, Title: it.Title, Cause: VerifyCause(it.Note), Tries: it.FailCount, Max: MaxTries("verify"),
			Status: it.Status, Note: it.Note}
		if it.Status == "failed" {
			r.Next = NextTry(it, Now())
			r.GaveUp = r.Next == 0
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Title < out[j].Title })
	return out
}
