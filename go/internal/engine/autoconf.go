//go:build cgo

package engine

import (
	"fmt"
	"sort"
	"strings"

	"github.com/flipou83/audiograft/internal/arr"
	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/releases"
)

var audioFeature = map[string]string{"truehd_atmos": "truehd_atmos", "ddp_atmos": "ddp_atmos", "dts_x": "dts_x", "truehd": "lossless",
	"dtshd_ma": "lossless", "flac": "lossless"}

// orderByUse is a preference order from usage scores: most used first, then the defaults.
func orderByUse(scores map[string]int, def []string) []string {
	type kv struct {
		k string
		v int
	}
	var l []kv
	for k, v := range scores {
		if v > 0 {
			l = append(l, kv{k, v})
		}
	}
	sort.SliceStable(l, func(i, j int) bool {
		if l[i].v != l[j].v {
			return l[i].v > l[j].v
		}
		return l[i].k < l[j].k
	})
	var out []string
	in := map[string]bool{}
	for _, x := range l {
		out = append(out, x.k)
		in[x.k] = true
	}
	for _, d := range def {
		if !in[d] {
			out = append(out, d)
		}
	}
	return out
}

func strList(v any) []string {
	var out []string
	switch l := v.(type) {
	case []string:
		return l
	case []any:
		for _, x := range l {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

// Suggest fills the preference menu from what Radarr/Sonarr know: the allowed resolutions, the size limits and the
// custom formats with a positive score. Returns the patch for settings["preferences"] and explanatory notes.
func Suggest(sum *arr.ProfileSummary, formats map[string]int, current config.Map) (config.Map, []string) {
	notes := []string{}
	video := config.Map{}
	codec, hdr, audio := map[string]int{}, map[string]int{}, map[string]int{}
	var names []string
	for n := range formats {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		score := formats[name]
		if score <= 0 {
			continue
		}
		v := releases.ParseTitle(name, nil, "", nil)
		switch v.Video.Codec {
		case "av1", "hevc", "h264":
			codec[v.Video.Codec] += score
		}
		if v.Video.HDR != "sdr" && v.Video.HDR != "" {
			hdr[v.Video.HDR] += score
		}
		for _, a := range v.Audio {
			if f, ok := audioFeature[a.Cls]; ok {
				audio[f] += score
			}
		}
	}
	notes = append(notes, fmt.Sprintf("Quality profile used: '%s'", sum.Name))
	if len(sum.Resolutions) > 0 {
		video["resolution_order"] = sum.Resolutions
		notes = append(notes, "Resolutions allowed by the profile: "+strings.Join(sum.Resolutions, ", "))
	}
	vcur, _ := current["video"].(config.Map)
	if sum.MaxKbps != 0 {
		v := float64(sum.MaxKbps) / 1000
		video["max_mbps"] = float64(int(v*10+0.5)) / 10
		notes = append(notes, fmt.Sprintf("Size limit of the profile is about %v Mb/s (video + audio)", video["max_mbps"]))
	}
	if sum.MinKbps != 0 {
		video["min_mbps"] = float64(int(float64(sum.MinKbps)/100+0.5)) / 10
	}
	if len(codec) > 0 {
		video["codec_order"] = orderByUse(codec, strList(vcur["codec_order"]))
		notes = append(notes, "Codec order from your custom-format scores: "+strings.Join(video["codec_order"].([]string), " > "))
	}
	if len(hdr) > 0 {
		video["hdr_order"] = orderByUse(hdr, strList(vcur["hdr_order"]))
		notes = append(notes, "HDR order from your custom-format scores: "+strings.Join(video["hdr_order"].([]string), " > "))
	}
	patch := config.Map{"video": video}
	if len(audio) > 0 {
		top := 0
		var feats []string
		for f, s := range audio {
			top = max(top, s)
			feats = append(feats, f)
		}
		sort.SliceStable(feats, func(i, j int) bool {
			if audio[feats[i]] != audio[feats[j]] {
				return audio[feats[i]] > audio[feats[j]]
			}
			return feats[i] < feats[j]
		})
		var reqs []any
		for _, f := range feats {
			lvl := "nice"
			if float64(audio[f]) >= float64(top)*0.5 {
				lvl = "important"
			}
			reqs = append(reqs, config.Map{"language": "original", "feature": f, "level": lvl})
		}
		patch["audio"] = config.Map{"requirements": reqs}
		notes = append(notes, "Audio wishes from your custom-format scores: "+strings.Join(feats, ", "))
	} else {
		notes = append(notes, "No audio custom formats with a positive score were found: audio wishes left as they were")
	}
	notes = append(notes, "These are suggestions read from Radarr/Sonarr. Review and edit them in Preferences.")
	return patch, notes
}

// MostUsedProfile is the quality profile used by the most files (0 = none).
func MostUsedProfile(items []Item) int {
	c := map[int]int{}
	for _, i := range items {
		if i.ProfileID != 0 {
			c[i.ProfileID]++
		}
	}
	best, n := 0, 0
	for id, k := range c {
		if k > n || (k == n && id < best) {
			best, n = id, k
		}
	}
	return best
}

// ImportFromArr reads the most used profile of an app and turns it into a suggested menu; with apply the suggestion is
// saved (it can still be edited).
func (c *Ctx) ImportFromArr(app string, apply bool) map[string]any {
	return c.ImportProfile(app, 0, apply)
}

// ImportProfile does it for the profile chosen (0 = the most used one).
func (c *Ctx) ImportProfile(app string, pid int, apply bool) map[string]any {
	cfg := c.Config()
	a := c.Arr(app)
	var items []Item
	for _, i := range c.DB.ListItems() {
		if i.App == app {
			items = append(items, i)
		}
	}
	if pid == 0 {
		pid = MostUsedProfile(items)
	}
	if pid == 0 {
		return map[string]any{"ok": false, "message": fmt.Sprintf("no %s item with a quality profile found yet", app)}
	}
	sum, err := a.ProfileSummary(pid)
	if err != nil {
		return map[string]any{"ok": false, "message": err.Error()}
	}
	formats, _ := a.ProfileFormatScores(pid)
	cur, _ := cfg["preferences"].(config.Map)
	patch, notes := Suggest(sum, formats, cur)
	if apply {
		list := []any{"From " + capital(app) + ":"}
		for _, n := range notes {
			list = append(list, n)
		}
		if err := c.Cfg.Update(config.Map{"preferences": patch, "prefs_imported_from": app, "import_notes": list}); err != nil {
			return map[string]any{"ok": false, "message": err.Error()}
		}
	}
	return map[string]any{"ok": true, "profile": sum.Name, "notes": notes, "patch": patch}
}
