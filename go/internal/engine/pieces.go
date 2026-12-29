//go:build cgo

package engine

import (
	"fmt"
	"slices"

	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/planner"
)

// PlanPart is one piece of the result, for the page: a picture or a sound, what happens to it, and where it comes from.
type PlanPart struct {
	Act   string     `json:"act"` // kept | added | removed
	Video *PartVideo `json:"video,omitempty"`
	Audio *PartAudio `json:"audio,omitempty"`
	From  string     `json:"from,omitempty"` // the name of the release; empty: your own file
	Why   string     `json:"why,omitempty"`  // of what is removed: better | commentary | language
	Note  string     `json:"note,omitempty"` // why the picture gives its place, when it is not simply a better one
}

// PartVideo is a picture as the page draws it.
type PartVideo struct {
	Codec string `json:"codec"`
	Res   string `json:"res"`
	HDR   string `json:"hdr"`
	Kbps  int    `json:"kbps"`
}

// PartAudio is a sound as the page draws it.
type PartAudio struct {
	Cls      string `json:"cls"`
	Channels int    `json:"channels"`
	Lang     string `json:"lang"`
	Quebec   bool   `json:"quebec,omitempty"`
}

func partVideo(v *media.Video) *PartVideo {
	if v == nil {
		return nil
	}
	return &PartVideo{v.Codec, v.Res, v.HDR, v.Kbps}
}

// planParts lists the pieces of a plan: the picture, the sounds that stay, the ones that are added, then what your own file
// loses. tracksOf gives the sounds of a version, with the French ones marked.
func planParts(cur, base *media.Info, baseID string, keep []int, donors []PlanDonor, tracksOf func(id string) []media.AudioTrack, nameOf func(id string) string) []PlanPart {
	var out []PlanPart
	stays := map[int]bool{} // the sounds of your own file that are still there
	langs := map[string]bool{}
	add := func(id string, o int) {
		l := tracksOf(id)
		if o < 0 || o >= len(l) {
			return
		}
		t := l[o]
		langs[t.Lang] = true
		p := PlanPart{Act: "added", Audio: &PartAudio{t.Cls, t.Channels, t.Lang, t.IsVFQ()}, From: nameOf(id)}
		if id == "existing" {
			p.Act, p.From, stays[o] = "kept", "", true
		}
		out = append(out, p)
	}
	own := baseID == "existing"
	if v := partVideo(base.Video); v != nil && own {
		out = append(out, PlanPart{Act: "kept", Video: v})
	} else if v != nil {
		out = append(out, PlanPart{Act: "added", Video: v, From: nameOf(baseID)})
	}
	for _, o := range keep {
		add(baseID, o)
	}
	for _, d := range donors {
		for _, t := range d.Tracks {
			add(d.ID, t.Ordinal)
		}
	}
	if v := partVideo(cur.Video); v != nil && !own {
		out = append(out, PlanPart{Act: "removed", Video: v, Why: "better"})
	}
	for o, t := range tracksOf("existing") {
		if stays[o] {
			continue
		}
		why := "language"
		if planner.IsCommentary(&t) {
			why = "commentary"
		} else if langs[t.Lang] {
			why = "better"
		}
		out = append(out, PlanPart{Act: "removed", Audio: &PartAudio{t.Cls, t.Channels, t.Lang, t.IsVFQ()}, Why: why})
	}
	slices.SortStableFunc(out, func(a, b PlanPart) int { return partRank(a) - partRank(b) })
	return out
}

// tooHeavyNote says that the picture of the file was over the share of the Remux allowed, or under the least one ("" = neither).
func (c *Ctx) tooHeavyNote(item Item, was, now *media.Video, length float64) string {
	if was == nil || now == nil || was.Kbps == 0 {
		return ""
	}
	ci, ok := c.RemuxCaps(item.Key, &planner.Source{Duration: length}, c.EffectivePrefs(item), c.Config())[was.Res]
	limit := c.remuxLimit(item, was)
	if !ok || ci.Ref <= 0 {
		return ""
	}
	share := float64(was.Kbps) / ci.Ref * 100
	least := planner.LeastShare(c.EffectivePrefs(item).Video.RemuxCap, planner.Vid{Codec: was.Codec, Res: was.Res, HDR: was.HDR})
	thin := share < least && now.Kbps > was.Kbps
	if share <= 1.02*limit && !thin {
		return ""
	}
	how := "worked out from the size of the file"
	if ci.Measured {
		how = "read in the file itself"
	}
	s := fmt.Sprintf("Your video was refused: at %.1f Mbps it is at %.0f %% of the Remux, over your limit of %.0f %%.", float64(was.Kbps)/1000, float64(was.Kbps)/ci.Ref*100, limit)
	if thin {
		s = fmt.Sprintf("Your video was too light: at %.1f Mbps it is at %.0f %% of the Remux, under your minimum of %.0f %% for this codec.", float64(was.Kbps)/1000, share, least)
	}
	s += fmt.Sprintf("\nThe largest Remux found: %.1f Mbps (%s).", ci.Ref/1000, how)
	if now.Kbps > 0 && now.Res == was.Res {
		s += fmt.Sprintf("\nThe new one is at %.0f %%.", float64(now.Kbps)/ci.Ref*100)
	}
	return s
}

// partRank: your file first, what stays of it then what goes away, and below what is added.
func partRank(p PlanPart) int {
	n := map[string]int{"kept": 0, "removed": 2, "added": 4}[p.Act]
	if p.Video == nil {
		n++
	}
	return n
}
