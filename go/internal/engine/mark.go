//go:build cgo

package engine

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/flipou83/audiograft/internal/config"
)

// The mark of Audiograft in a file name, and the custom format that gives it points.
//
// Radarr/Sonarr read the score from the NAME. Audiograft puts a short tag in the name of every file it makes, creates a
// custom format that recognises the tag, and gives it points in the quality profiles it works with: enough that the
// file is not replaced by an ordinary release, never so much that a really better one could not beat it. The score is
// also kept high enough that a processed file is never rated below zero. Everything is kept in place: if the format
// is deleted or its score lowered, it is put back.

const markFormatName = "Audiograft (processed)"

// MarkTag is the tag put in names ("off" = none).
func MarkTag(cfg config.Map) string {
	t := strings.TrimSpace(config.Str(cfg, "after.name_tag"))
	if t == "" {
		return "AudioGraft"
	}
	return t
}

// MarkManaged is true when Audiograft creates and maintains the custom format itself.
func MarkManaged(cfg config.Map) bool {
	return MarkTag(cfg) != "off" && config.At(cfg, "after.tag_manage") != false
}

// MarkScore is the base score of the tag (settings, default 1000).
func MarkScore(cfg config.Map) int {
	switch v := config.At(cfg, "after.tag_score").(type) {
	case float64:
		return int(v)
	case string:
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return 1000
}

var markMu sync.Mutex

// EnsureMark creates the custom format when missing and makes sure the profile gives it at least `atLeast` points
// (the configured score when atLeast is lower). Returns the score in force.
func (c *Ctx) EnsureMark(app string, profileID, atLeast int) (int, error) {
	markMu.Lock()
	defer markMu.Unlock()
	cfg := c.Config()
	tag := MarkTag(cfg)
	floorKey := fmt.Sprintf("%s_%d", app, profileID)
	floors, _ := config.At(cfg, "after.tag_floor").(config.Map)
	want := max(MarkScore(cfg), atLeast, int(toF(floors[floorKey]))) // what a file once needed is never given up
	if atLeast > int(toF(floors[floorKey])) {
		nf := config.Map{}
		for k, v := range floors {
			nf[k] = v
		}
		nf[floorKey] = float64(atLeast)
		_ = c.Cfg.Update(config.Map{"after": config.Map{"tag_floor": nf}})
	}
	a := c.Arr(app)
	var formats []map[string]any
	if err := a.Req("GET", "customformat", nil, nil, 0, &formats); err != nil {
		return 0, err
	}
	id := 0
	for _, f := range formats {
		if f["name"] == markFormatName {
			id = int(f["id"].(float64))
			// the rule must still match the tag (renamed in settings)
			if sp, ok := f["specifications"].([]any); ok && len(sp) > 0 {
				if m, ok := sp[0].(map[string]any); ok {
					if fl, ok := m["fields"].([]any); ok && len(fl) > 0 {
						if fm, ok := fl[0].(map[string]any); ok && fm["value"] != `\b`+tag+`\b` {
							fm["value"] = `\b` + tag + `\b`
							if err := a.Req("PUT", "customformat/"+strconv.Itoa(id), nil, f, 0, nil); err != nil {
								return 0, fmt.Errorf("cannot update the custom format: %w", err)
							}
						}
					}
				}
			}
		}
	}
	if id == 0 {
		body := map[string]any{"name": markFormatName, "includeCustomFormatWhenRenaming": false, "specifications": []any{map[string]any{
			"name": "Audiograft tag", "implementation": "ReleaseTitleSpecification", "negate": false, "required": false,
			"fields": []any{map[string]any{"name": "value", "value": `\b` + tag + `\b`}}}}}
		var made map[string]any
		if err := a.Req("POST", "customformat", nil, body, 0, &made); err != nil {
			return 0, fmt.Errorf("cannot create the custom format: %w", err)
		}
		id = int(made["id"].(float64))
		c.Logf("", "Created the custom format '%s' in %s", markFormatName, capital(app))
	}
	var prof map[string]any
	if err := a.Req("GET", "qualityprofile/"+strconv.Itoa(profileID), nil, nil, 0, &prof); err != nil {
		return 0, err
	}
	items, _ := prof["formatItems"].([]any)
	found := false
	cur := 0
	for _, it := range items {
		m, _ := it.(map[string]any)
		if m != nil && int(toF(m["format"])) == id {
			found, cur = true, int(toF(m["score"]))
			if cur < want {
				m["score"] = want
			}
		}
	}
	if !found {
		items = append(items, map[string]any{"format": id, "name": markFormatName, "score": want})
		prof["formatItems"] = items
	}
	if !found || cur < want {
		if err := a.Req("PUT", "qualityprofile/"+strconv.Itoa(profileID), nil, prof, 0, nil); err != nil {
			return 0, fmt.Errorf("cannot set the score of the tag: %w", err)
		}
		c.Logf("", "%s profile %d: the Audiograft tag is worth %+d points", capital(app), profileID, want)
		cur = want
	}
	return cur, nil
}

func toF(v any) float64 { f, _ := v.(float64); return f }

// EnsureMarkAll keeps the custom format in place in every profile that has files (run at start and every few hours).
func (c *Ctx) EnsureMarkAll() {
	cfg := c.Config()
	if !MarkManaged(cfg) {
		return
	}
	seen := map[string]bool{}
	for _, it := range c.DB.ListItems() {
		k := fmt.Sprintf("%s|%d", it.App, it.ProfileID)
		if it.ProfileID == 0 || seen[k] || !config.Bool(cfg, it.App+".enabled") {
			continue
		}
		seen[k] = true
		if _, err := c.EnsureMark(it.App, it.ProfileID, 0); err != nil {
			c.Warn("", "Audiograft tag in %s: %v", it.App, err)
		}
	}
}

// markedScore rates a tagged name and makes sure it cannot be negative: when the same name WITHOUT the tag is rated
// below zero, the tag's score is raised to cover it (plus a margin), then the name is rated again.
func (c *Ctx) markedScore(item Item, name string) *int {
	cfg := c.Config()
	tag := MarkTag(cfg)
	if !MarkManaged(cfg) || item.ProfileID == 0 || !strings.Contains(name, "."+tag) {
		return nil
	}
	pts, err := c.EnsureMark(item.App, item.ProfileID, 0)
	if err != nil {
		c.Warn(item.Key, "Audiograft tag: %v", err)
		return nil
	}
	a := c.Arr(item.App)
	plain, err := a.Parse(strings.Replace(name, "."+tag, "", 1))
	if err == nil && plain != nil && plain.Score != nil && *plain.Score+pts < 0 {
		need := -*plain.Score + 100
		c.Logf(item.Key, "Without the tag this name is rated %d: raising the tag to %+d so the score is never negative", *plain.Score, need)
		if _, err := c.EnsureMark(item.App, item.ProfileID, need); err != nil {
			c.Warn(item.Key, "Audiograft tag: %v", err)
		}
	}
	p, err := a.Parse(name)
	if err != nil || p == nil {
		return nil
	}
	return p.Score
}

// ZeroFormats puts the custom formats of after.zero_formats at 0 in the profiles of Radarr/Sonarr that punish them. Once
// per profile and format: if the owner gives it a score again afterwards, his choice stays.
func (c *Ctx) ZeroFormats() {
	cfg := c.Config()
	names := penaltySettings(cfg).Zero
	if len(names) == 0 {
		return
	}
	for _, app := range []string{"radarr", "sonarr"} {
		if !config.Bool(cfg, app+".enabled") {
			continue
		}
		a := c.Arr(app)
		var profs []map[string]any
		if err := a.Req("GET", "qualityprofile", nil, nil, 0, &profs); err != nil {
			c.Warn("", "The profiles of %s could not be read: %v", capital(app), err)
			continue // tried again at the next round
		}
		for _, p := range profs {
			id := int(toF(p["id"]))
			var changed []string
			var marks []string
			items, _ := p["formatItems"].([]any)
			for _, x := range items {
				m, _ := x.(map[string]any)
				name, _ := m["name"].(string)
				if m == nil || !slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, name) }) {
					continue
				}
				mark := fmt.Sprintf("zeroed|%s|%d|%s", app, id, strings.ToLower(name))
				var done bool
				if toF(m["score"]) >= 0 || (c.DB.KVGet(mark, &done) && done) {
					continue
				}
				changed = append(changed, fmt.Sprintf("'%s' %d", name, int(toF(m["score"]))))
				marks = append(marks, mark)
				m["score"] = 0
			}
			if len(changed) == 0 {
				continue
			}
			if err := a.Req("PUT", "qualityprofile/"+strconv.Itoa(id), nil, p, 0, nil); err != nil {
				c.Warn("", "%s refused the change of its profile: %v", capital(app), err)
				continue
			}
			for _, m := range marks {
				c.DB.KVSet(m, true)
			}
			c.Logf("", "%s, profile '%v': put at 0 (before: %s)", capital(app), p["name"], strings.Join(changed, ", "))
		}
	}
}
