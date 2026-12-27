//go:build cgo

package engine

import (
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

// partRank: your file first, what stays of it then what goes away, and below what is added.
func partRank(p PlanPart) int {
	n := map[string]int{"kept": 0, "removed": 2, "added": 4}[p.Act]
	if p.Video == nil {
		n++
	}
	return n
}
