//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/planner"
)

// WantAgain puts a file back in line from its first try, as if it had just arrived. more is what else changes with it.
func (c *Ctx) WantAgain(key, note string, more ...F) {
	f := F{"status": "wanted", "checked": 0, "fail_count": 0, "available": nil, "step": "", "progress": 0, "note": note}
	for _, m := range more {
		for k, v := range m {
			f[k] = v
		}
	}
	c.DB.UpdateItem(key, f)
}

// RetryForLanguages puts back in line every file that ended without a result (error, no source, nothing better) while
// its sound still lacks a wanted language. Returns how many files were put back.
func (c *Ctx) RetryForLanguages() int {
	var P planner.Prefs
	b, _ := json.Marshal(config.At(c.Config(), "preferences"))
	_ = json.Unmarshal(b, &P)
	n := 0
	for _, it := range c.DB.ItemsWithStatus("failed", "no_source", "skipped", "up_to_date") {
		if it.Current == "" || LeftByOwner(it) {
			continue
		}
		var cur media.Info
		var raw struct {
			Audio []media.AudioTrack `json:"audio"`
		}
		if json.Unmarshal([]byte(it.Current), &raw) != nil || len(raw.Audio) == 0 {
			continue
		}
		cur.Audio = raw.Audio
		need := NeededLanguages(P, &cur, it.OrigLang)
		if len(need) == 0 {
			continue
		}
		c.WantAgain(it.Key, fmt.Sprintf("searched again for the missing language (%v)", need))
		c.DB.AddHistory(it.Key, "language_retry", fmt.Sprintf("looking again for: %v", need))
		n++
	}
	if n > 0 {
		c.Logf("", "%d files that still lack a wanted language are searched again", n)
	}
	return n
}
