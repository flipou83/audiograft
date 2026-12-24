//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/penalties"
	"github.com/flipou83/audiograft/internal/planner"
)

// UpscaleRow is a file whose current video comes from a release whose name says "upscale".
type UpscaleRow struct {
	Key     string  `json:"key"`
	Title   string  `json:"title"`
	Release string  `json:"release"`
	When    float64 `json:"when"`
	Done    string  `json:"done,omitempty"`
}

// UpscaledApplied lists the files that Audiograft built from an upscaled release (its latest applied change decides).
func (c *Ctx) UpscaledApplied() []UpscaleRow {
	_, rows := c.DB.Changes("applied", "", 5000, 0) // newest first
	seen := map[string]bool{}
	out := []UpscaleRow{}
	for _, ch := range rows {
		if seen[ch.Key] {
			continue
		}
		seen[ch.Key] = true
		arr, _ := ch.Sources.([]any)
		for _, a := range arr {
			m, _ := a.(map[string]any)
			rel, _ := m["release"].(string)
			if rel != "" && penalties.LooksUpscaled(rel) && givesVideo(m) {
				// only when the file is still the one that was built then
				if it := c.DB.GetItem(ch.Key); it != nil && (ch.SizeAfter == nil || it.Size == 0 || *ch.SizeAfter == it.Size) {
					out = append(out, UpscaleRow{Key: ch.Key, Title: ch.Title, Release: rel, When: ch.TS})
				}
				break
			}
		}
	}
	return out
}

// givesVideo says whether a source lent its picture: the sound of an upscale is as good as any other.
func givesVideo(source map[string]any) bool {
	l, _ := source["gives"].([]any)
	for _, g := range l {
		if s, _ := g.(string); strings.HasPrefix(s, "video") {
			return true
		}
	}
	return false
}

// FixUpscaled deletes, in Radarr/Sonarr, the files built from an upscale and asks them to search again, from zero.
// The original file was replaced when the change was applied: there is nothing to put back, so the file is searched again.
func (c *Ctx) FixUpscaled(keys []string) []UpscaleRow {
	want := map[string]bool{}
	for _, k := range keys {
		want[k] = true
	}
	out := []UpscaleRow{}
	for _, r := range c.UpscaledApplied() {
		if !want[r.Key] {
			continue
		}
		it := c.DB.GetItem(r.Key)
		if it == nil {
			continue // removed while we were working on the list
		}
		cl := c.Arr(it.App)
		rec, err := cl.FileRecordOf(it.Arr())
		switch {
		case err != nil:
			r.Done = "failed: " + err.Error()
		case !rec.Exists:
			c.DB.DeleteItem(r.Key)
			r.Done = "the file was already gone"
		case !rec.SameName(it.Path):
			r.Done = "kept: another file has taken its place"
		default:
			if err := cl.DeleteFile(rec.ID); err != nil {
				r.Done = "failed: " + err.Error()
				break
			}
			c.DB.AddHistory(r.Key, "upscale_deleted", fmt.Sprintf("built from the upscale '%s': deleted in %s, searched again from zero", short(r.Release, 90), it.App))
			c.DB.DeleteItem(r.Key)
			if err := cl.SearchFor(it.Arr()); err != nil {
				r.Done = "deleted; the search could not start: " + err.Error()
			} else {
				r.Done = "deleted, new search started"
			}
		}
		out = append(out, r)
	}
	return out
}

// RetryAllFailed puts back in line every file that ended in error or without a source. Returns how many.
func (c *Ctx) RetryAllFailed() int {
	n := 0
	for _, it := range c.DB.ItemsWithStatus("failed", "no_source") {
		c.DB.UpdateItem(it.Key, F{"status": "wanted", "checked": 0, "fail_count": 0, "available": nil, "step": "", "progress": 0,
			"note": "searched again because you asked for all the failures"})
		n++
	}
	if n > 0 {
		c.DB.AddHistory("", "retry_all", fmt.Sprintf("you asked to try the %d failed files again", n))
		c.Logf("", "%d failed files are searched again on your request", n)
	}
	return n
}

// ReanalyseAll starts every analysis again from zero: failures, files with no source, skipped ones, "nothing better"
// and finished ones too. Only the files being worked on right now (queued, running, ready, awaiting approval) are left
// alone. The files are looked at again by the normal scan, with the current logic and wishes.
func (c *Ctx) ReanalyseAll() int {
	n := 0
	for _, it := range c.DB.ItemsWithStatus("failed", "no_source", "skipped", "up_to_date", "applied", "done", "satisfied", "wanted") {
		f := F{"checked": 0, "fail_count": 0, "available": nil, "step": "", "progress": 0}
		switch it.Status {
		case "failed", "no_source", "skipped", "up_to_date":
			f["status"] = "wanted"
			f["note"] = "analysed again because you asked for everything to be redone"
		}
		c.DB.UpdateItem(it.Key, f)
		n++
	}
	if n > 0 {
		c.DB.AddHistory("", "reanalyse_all", fmt.Sprintf("you asked to analyse all the %d files again", n))
		c.Logf("", "all the analyses start again on your request (%d files)", n)
	}
	return n
}

// RetryForUnwantedLanguages puts back in line the files whose sound holds languages you did not ask for: the planner
// takes them out (the same work as the other files, no download needed when nothing else changes).
func (c *Ctx) RetryForUnwantedLanguages() []string {
	var out []string
	for _, it := range c.DB.ItemsWithStatus("up_to_date", "skipped", "no_source", "failed", "applied") {
		var raw struct {
			Audio []media.AudioTrack `json:"audio"`
		}
		if LeftByOwner(it) || it.Current == "" || json.Unmarshal([]byte(it.Current), &raw) != nil || len(raw.Audio) == 0 {
			continue
		}
		P := c.EffectivePrefs(it)
		if len(planner.UnwantedLanguages(P, it.OrigLang, raw.Audio)) == 0 {
			continue
		}
		c.DB.UpdateItem(it.Key, F{"status": "wanted", "checked": 0, "fail_count": 0, "available": nil, "step": "", "progress": 0,
			"note": "searched again to remove languages you did not ask for"})
		c.DB.AddHistory(it.Key, "unwanted_languages", "this file holds languages you did not ask for: it will be cleaned")
		out = append(out, it.Title)
	}
	if len(out) > 0 {
		c.Logf("", "%d files with unwanted languages are put back in line", len(out))
	}
	return out
}
