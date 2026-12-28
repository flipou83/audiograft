//go:build cgo

package engine

import (
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Every list made here has a tag of its own in Radarr or Sonarr: the titles that it brings can be found, and deleted, all
// together. A title that one had before the list never gets it.

// tagLabel makes a tag from a name. Radarr and Sonarr take only a-z, 0-9 and "-" (and write it small).
func tagLabel(name string) string {
	var b strings.Builder
	for _, r := range foldAccents(strings.ToLower(name)) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else if s := b.String(); s != "" && !strings.HasSuffix(s, "-") {
			b.WriteByte('-')
		}
	}
	s := b.String()
	if len(s) > 40 {
		s = s[:40]
	}
	if s = strings.Trim(s, "-"); s == "" { // a name in another alphabet
		return "list"
	}
	return "list-" + s
}

type arrTag struct {
	ID    int    `json:"id"`
	Label string `json:"label"`
}

// ownTag gives a list its tag: made when there is none yet, renamed when the list was. One that somebody else uses is never
// taken.
func (c *Ctx) ownTag(app, name string, id int) (int, string, error) {
	var all []arrTag
	a := c.Arr(app)
	if err := a.Req("GET", "tag", nil, nil, accordWait, &all); err != nil {
		return 0, "", err
	}
	base := tagLabel(name)
	label := base
	for i := 2; slices.ContainsFunc(all, func(t arrTag) bool { return t.ID != id && strings.EqualFold(t.Label, label) }); i++ {
		label = fmt.Sprintf("%s-%d", base, i)
	}
	i := slices.IndexFunc(all, func(t arrTag) bool { return id > 0 && t.ID == id })
	if i >= 0 && all[i].Label == label {
		return id, label, nil
	}
	if i >= 0 {
		return id, label, a.Req("PUT", "tag/"+strconv.Itoa(id), nil, arrTag{id, label}, accordWait, nil)
	}
	var made arrTag
	if err := a.Req("POST", "tag", nil, map[string]any{"label": label}, accordWait, &made); err != nil {
		return 0, "", fmt.Errorf("the tag '%s' was refused by %s: %w", label, programNames[app], err)
	}
	return made.ID, label, nil
}

// dropTag takes back a tag that was made for nothing (the program refuses when something uses it).
func (c *Ctx) dropTag(app string, id int) {
	_ = c.Arr(app).Req("DELETE", "tag/"+strconv.Itoa(id), nil, nil, accordWait, nil)
}

// withTag adds a tag to those of a list, or takes it out; the others stay.
func withTag(have any, id int, on bool) []any {
	out := []any{}
	l, _ := have.([]any)
	for _, x := range l {
		if n, ok := x.(float64); !ok || int(n) != id {
			out = append(out, x)
		}
	}
	if on && id > 0 {
		out = append(out, id)
	}
	return out
}

// tagTitles puts a tag on titles that are there already (by their TMDB or TVDB numbers).
func (c *Ctx) tagTitles(app string, tag int, ids []int) error {
	kind, field := "movie", "movieIds"
	if app == "sonarr" {
		kind, field = "series", "seriesIds"
	}
	var rows []struct {
		ID   int `json:"id"`
		TMDB int `json:"tmdbId"`
		TVDB int `json:"tvdbId"`
	}
	a := c.Arr(app)
	if err := a.Req("GET", kind, nil, nil, 2*time.Minute, &rows); err != nil {
		return err
	}
	var hit []int
	for _, r := range rows {
		n := r.TMDB
		if app == "sonarr" {
			n = r.TVDB
		}
		if slices.Contains(ids, n) {
			hit = append(hit, r.ID)
		}
	}
	if len(hit) == 0 {
		return nil
	}
	return a.Req("PUT", kind+"/editor", nil, map[string]any{field: hit, "tags": []int{tag}, "applyTags": "add"}, 2*time.Minute, nil)
}

// tagOlder gives its tag to a list made before there were any.
func (c *Ctx) tagOlder(id string) {
	accordMu.Lock()
	defer accordMu.Unlock()
	r := c.ruleOf(id)
	if r == nil || r.NoTag || r.Tag > 0 || r.Arr == 0 {
		return
	}
	app := r.app()
	n, err := c.libraryNow(app, true)
	if err != nil {
		return
	}
	i := slices.IndexFunc(n.lists, func(x map[string]any) bool { return jint(x, "id") == r.Arr })
	if i < 0 {
		return
	}
	tag, label, err := c.ownTag(app, r.Name, 0)
	if err == nil {
		x := n.lists[i]
		x["tags"] = withTag(x["tags"], tag, true)
		err = c.Arr(app).Req("PUT", "importlist/"+strconv.Itoa(r.Arr), url.Values{"forceSave": {"true"}}, x, 2*time.Minute, nil)
	}
	if err == nil {
		err = c.tagTitles(app, tag, r.Given)
	}
	if err != nil {
		if tag > 0 {
			c.dropTag(app, tag)
		}
		c.Warn("", "the tag of the list '%s': %v", r.Name, err)
		return
	}
	c.changeRule(id, func(o *ListRule) *ListRule {
		if len(o.Lists) == 0 {
			return nil
		}
		o.Tag, o.Label = tag, label
		return o
	})
}
