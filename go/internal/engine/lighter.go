//go:build cgo

package engine

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// LighterText lists, for the journal, the films whose picture was replaced by one of the same codec and resolution with a
// much lower bit rate. Before 2.57 a better kind of HDR was enough for that; the others were over the share of the Remux.
func (c *Ctx) LighterText() string {
	var b strings.Builder
	n := 0
	for _, r := range c.DB.q("SELECT title,ts,video_before,video_after,remux FROM changes WHERE outcome='applied' AND video_before<>video_after ORDER BY ts DESC") {
		was, now := reVideoSaid.FindStringSubmatch(r.Str(2)), reVideoSaid.FindStringSubmatch(r.Str(3))
		if was == nil || now == nil || was[1] != now[1] || was[2] != now[2] {
			continue
		}
		x, _ := strconv.ParseFloat(was[4], 64)
		y, _ := strconv.ParseFloat(now[4], 64)
		if y <= 0 || x <= 1.25*y {
			continue
		}
		if n++; n <= 60 {
			fmt.Fprintf(&b, "  %s %s: %s -> %s; Remux %s\n", time.Unix(int64(r.Float(1)), 0).Format("01-02"), r.Str(0), r.Str(2), r.Str(3), or(short(r.Str(4), 120), "not known"))
		}
	}
	thin, heavy, left, list := 0, 0, 0, ""
	for _, it := range c.DB.ListItems() {
		x := c.shareOf(&it)
		if !x.thin() && !x.heavy() {
			continue
		}
		if x.thin() {
			thin++
		} else {
			heavy++
		}
		if it.Checked == 0 {
			left++
		}
		if thin+heavy <= 60 {
			list += fmt.Sprintf("  %s: %s %s at %.0f %% (%.0f to %.0f %%), %s\n", it.Title, x.v.Codec, x.v.Res, x.share, x.least, x.most, it.Status)
		}
	}
	return fmt.Sprintf("OUTSIDE THE SHARES OF THE REMUX: %d under, %d over; %d still to be looked at\n%s", thin, heavy, left, list) + fmt.Sprintf("LIGHTER PICTURES (same codec and resolution, bit rate more than 20 %% lower): %d\n%s", n, b.String())
}

var reVideoSaid = regexp.MustCompile(`^(\S+) (\d+p)\s*(.*?)\s*~?([\d.]+) Mbps`)
