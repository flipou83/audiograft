//go:build cgo

package engine

import (
	"path/filepath"
	"strings"
)

// Radarr/Sonarr rate a file by the name it was released under ("scene name") when they know one, and by its name on the
// disk otherwise. Renaming the files changes the second, never the first. So the name that carries the points is written
// there too: the files may then be renamed as often as one likes.

type anchor struct {
	Name  string `json:"name"`  // the scene name that was given
	Score int    `json:"score"` // what it is worth; 0 = it was not taken
}

const anchorKey = "anchor|"

// sceneName is a name the way releases are written: Radarr/Sonarr take no other.
func sceneName(stem string) string {
	s := strings.Join(strings.Fields(stem), ".")
	for strings.Contains(s, "..") {
		s = strings.ReplaceAll(s, "..", ".")
	}
	return s
}

// anchored: the points hold without the name of the file.
func (c *Ctx) anchored(it Item) bool {
	var a anchor
	return c.DB.KVGet(anchorKey+it.Key, &a) && a.Score > 0 && it.ArrScore != nil && *it.ArrScore >= a.Score
}

// anchorAll does it for the finished files whose name carries the points, some at each round.
func (c *Ctx) anchorAll(items []Item, ready map[string]bool) {
	cfg, n := c.Config(), 0
	for _, it := range items {
		if n >= 60 {
			return
		}
		if it.Status != "done" || !ready[it.App] || !pointed(cfg, it.Path) || !c.builtHere(it) {
			continue
		}
		stem := strings.TrimSuffix(filepath.Base(it.Path), filepath.Ext(it.Path))
		var was anchor
		if c.DB.KVGet(anchorKey+it.Key, &was) && was.Name == sceneName(stem) {
			continue
		}
		n++
		if a, ok := c.anchorOne(it, stem); ok {
			c.DB.KVSet(anchorKey+it.Key, a)
		}
	}
}

// anchorOne: ok = false when the program did not answer (another time).
func (c *Ctx) anchorOne(it Item, stem string) (out anchor, ok bool) {
	a := c.Arr(it.App)
	out.Name = sceneName(stem)
	now, err := a.Parse(stem)
	if err != nil || now == nil || now.Score == nil {
		return out, false
	}
	as, err := a.Parse(out.Name)
	if err != nil {
		return out, false
	}
	if as == nil || as.Score == nil || *as.Score < *now.Score { // it can never be taken back: only when it is worth as much
		return out, true
	}
	taken, err := a.SetSceneName(it.Arr(), it.Path, out.Name)
	if err != nil {
		return out, false
	}
	if !taken {
		return out, true
	}
	fs := a.FileScoreOf(it.Arr(), it.Path)
	if fs.Score == nil {
		return out, false
	}
	out.Score = *fs.Score
	c.DB.UpdateItem(it.Key, F{"arr_score": out.Score})
	return out, true
}
