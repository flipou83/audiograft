package engine

import (
	"encoding/json"
	"math"
	"path/filepath"
	"strconv"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/planner"
)

// Look adds to a line of the library what gives its colours and its flags: the video bit rate as a share of the Remux of the
// same film, and which French tracks are the ones of Québec.
func (c *Ctx) Look(it *Item, row map[string]any) {
	name, _ := row["path"].(string)
	list, _ := row["audio"].([]any)
	tracks := make([]media.AudioTrack, len(list))
	for i, x := range list {
		m, _ := x.(map[string]any)
		tracks[i].Lang, _ = m["lang"].(string)
		tracks[i].Title, _ = m["title"].(string)
	}
	for i, t := range media.MarkFrench(filepath.Base(name), tracks) {
		if m, ok := list[i].(map[string]any); ok && t.IsVFQ() {
			m["quebec"] = true
		}
	}
	v, _ := row["video"].(map[string]any)
	kbps, _ := v["kbps"].(float64)
	res, _ := v["res"].(string)
	length, _ := row["duration"].(float64)
	if kbps <= 0 || res == "" {
		return
	}
	if n := c.remuxShare(it, res, kbps, length); n > 0 {
		row["share"] = n
	}
}

// remuxShare is remembered: the versions of a film are read again only after another look at it.
func (c *Ctx) remuxShare(it *Item, res string, kbps, length float64) float64 {
	id := it.Key + "|" + res + "|" + strconv.FormatFloat(it.Checked, 'f', 0, 64)
	ref, ok := c.remuxOf.Load(id)
	if !ok {
		ref = c.remuxRates(it.Key, &planner.Source{Duration: length}, c.EffectivePrefs(*it), c.Config())[res].Ref
		c.remuxOf.Store(id, ref)
	}
	if r, _ := ref.(float64); r > 0 {
		return math.Round(kbps / r * 100)
	}
	return 0
}

// lookAgainAtHeavy puts back in line, once, the files whose own picture goes over the share of the Remux: until 2.23 they
// were left as they were, and would only have been looked at again months later.
func (c *Ctx) lookAgainAtHeavy(cfg config.Map) {
	const done = "heavy_looked_at"
	var was bool
	if c.DB.KVGet(done, &was) && was || !config.Bool(cfg, "preferences.video.remux_cap.enabled") {
		return
	}
	n := 0
	for _, it := range c.DB.DueItems(Now() + 1) {
		var cur struct {
			Duration float64 `json:"duration"`
			Video    struct {
				Kbps float64 `json:"kbps"`
				Res  string  `json:"res"`
			} `json:"video"`
		}
		if it.Checked == 0 || json.Unmarshal([]byte(it.Current), &cur) != nil || cur.Video.Kbps <= 0 {
			continue
		}
		if c.remuxShare(&it, cur.Video.Res, cur.Video.Kbps, cur.Duration) > 1.02*c.remuxLimit() {
			c.DB.UpdateItem(it.Key, F{"checked": 0, "last_names": 0})
			n++
		}
	}
	c.DB.KVSet(done, true)
	if n > 0 {
		c.Logf("", "%d files have a picture over your share of the Remux: a lighter one is looked for", n)
	}
}
