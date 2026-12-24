//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/planner"
)

// langRetryVersion goes up each time the way languages are looked for gets better: every file that still lacks a
// wanted language is then searched again once, by itself.
const langRetryVersion = 1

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
		c.DB.UpdateItem(it.Key, F{"status": "wanted", "checked": 0, "fail_count": 0, "available": nil, "step": "", "progress": 0,
			"note": fmt.Sprintf("searched again for the missing language (%v)", need)})
		c.DB.AddHistory(it.Key, "language_retry", fmt.Sprintf("looking again for: %v", need))
		n++
	}
	if n > 0 {
		c.Logf("", "%d files that still lack a wanted language are searched again", n)
	}
	return n
}

// retryLanguagesOnce runs the retry one time for each version of the language search.
func (c *Ctx) retryLanguagesOnce() {
	var v int
	c.DB.KVGet("lang_retry_v", &v)
	if v >= langRetryVersion {
		return
	}
	c.DB.KVSet("lang_retry_v", langRetryVersion)
	c.RetryForLanguages()
}

// verifyFixVersion goes up each time the check of the new file is found to have refused a good one.
const verifyFixVersion = 1

// RetryFalseFailures forgives the refusals that older versions made by mistake (video or sound said "not identical"):
// the versions set aside for that are allowed again and the files still waiting are searched again. Returns how many.
func (c *Ctx) RetryFalseFailures() int {
	n := 0
	for _, it := range c.DB.ListItems() {
		bad := 0
		for _, a := range c.DB.Attempts(it.Key) {
			r, _ := a["reason"].(string)
			g, _ := a["guid"].(string)
			if strings.Contains(r, "video data is not identical") || (strings.Contains(r, "added audio") && strings.Contains(r, "not identical")) {
				c.DB.ForgiveRelease(it.Key, g)
				bad++
			}
		}
		if bad == 0 || LeftByOwner(it) {
			continue
		}
		switch it.Status {
		case "failed", "no_source", "skipped", "up_to_date":
			c.DB.UpdateItem(it.Key, F{"status": "wanted", "checked": 0, "fail_count": 0, "available": nil, "step": "", "progress": 0,
				"note": "searched again: an earlier check had refused a good file by mistake"})
			c.DB.AddHistory(it.Key, "check_retry", "an earlier check was wrong: trying again")
			n++
		}
	}
	if n > 0 {
		c.Logf("", "%d files refused by mistake by the old check are searched again", n)
	}
	return n
}

func (c *Ctx) retryFalseFailuresOnce() {
	var v int
	c.DB.KVGet("verify_fix_v", &v)
	if v >= verifyFixVersion {
		return
	}
	c.DB.KVSet("verify_fix_v", verifyFixVersion)
	c.RetryFalseFailures()
}
