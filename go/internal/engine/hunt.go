package engine

import (
	"fmt"
	"sort"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/langs"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/planner"
)

// The hunt for the best sound. A release name says little about its sound, so the versions that could hold something
// better than what is already known are downloaded and measured, the most promising first, until every wanted language
// has the top of your list: TrueHD Atmos, DTS:X and DD+ Atmos. What was measured is written in the release database and
// is never downloaded again to be checked.

var huntTargets = []string{"truehd_atmos", "dts_x", "ddp_atmos"}

// huntMax is only a safety stop.
const huntMax = 40

type huntVersion struct {
	r      Rel
	audio  []media.AudioTrack
	probed int
}

// wouldAdd says whether a track of class cls is better than what is known for the target it belongs to.
func wouldAdd(known map[string]bool, cls string) bool {
	switch cls {
	case "truehd_atmos":
		return !known["truehd_atmos"]
	case "truehd":
		return !known["truehd_atmos"] && !known["truehd"]
	case "dts_x":
		return !known["dts_x"]
	case "dtshd_ma":
		return !known["dts_x"] && !known["dtshd_ma"]
	case "ddp_atmos":
		return !known["ddp_atmos"]
	case "ddp":
		return !known["ddp_atmos"] && !known["ddp"]
	}
	return false
}

func wantedLanguages(P planner.Prefs, orig string) []string {
	var out []string
	seen := map[string]bool{}
	for _, l := range P.Audio.Languages {
		if l == "original" {
			l = orig
		}
		if n := langs.Norm(l); n != "und" && !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out
}

// knownSound is what is certain: the tracks of your file and of every version measured so far.
func knownSound(cur []media.AudioTrack, versions []huntVersion) map[string]map[string]bool {
	known := map[string]map[string]bool{}
	add := func(ts []media.AudioTrack) {
		for _, t := range ts {
			lg := langs.Norm(t.Lang)
			if known[lg] == nil {
				known[lg] = map[string]bool{}
			}
			known[lg][t.Cls] = true
		}
	}
	add(cur)
	for _, v := range versions {
		if v.probed >= 2 {
			add(v.audio)
		}
	}
	return known
}

func huntDone(want []string, known map[string]map[string]bool) bool {
	for _, lg := range want {
		for _, t := range huntTargets {
			if !known[lg][t] {
				return false
			}
		}
	}
	return true
}

// huntRank: 0 the name announces something better, 1 it may hide Atmos behind a plain DD+ / TrueHD, 2 its sound is
// unknown, -1 nothing to hope for.
func huntRank(v huntVersion, want []string, known map[string]map[string]bool, orig string) int {
	if v.r.Protocol != "usenet" || v.probed >= 2 {
		return -1
	}
	best := -1
	better := func(r int) {
		if best < 0 || r < best {
			best = r
		}
	}
	for _, lg := range want {
		missing := false
		for _, t := range huntTargets {
			missing = missing || !known[lg][t]
		}
		if !missing {
			continue
		}
		named := HasNeededLanguage(v.r, orig, []string{lg})
		if len(v.audio) == 0 && named {
			better(2)
		}
		for _, t := range v.audio {
			l := langs.Norm(t.Lang)
			if l != lg && !(named && (l == "und" || reMultiWord.MatchString(v.r.Title))) {
				continue
			}
			switch {
			case wouldAdd(known[lg], t.Cls):
				better(0)
			case (t.Cls == "ddp" && !known[lg]["ddp_atmos"]) || (t.Cls == "truehd" && !known[lg]["truehd_atmos"]):
				better(1)
			}
		}
	}
	return best
}

// huntOrder lists the versions worth measuring, the most promising first.
func huntOrder(cur []media.AudioTrack, versions []huntVersion, P planner.Prefs, orig string) []int {
	want := wantedLanguages(P, orig)
	known := knownSound(cur, versions)
	if len(want) == 0 || huntDone(want, known) {
		return nil
	}
	rank := map[int]int{}
	var order []int
	for i, v := range versions {
		if v.r.Protocol == "torrent" {
			continue // never downloaded just to look: it can take days
		}
		if r := huntRank(v, want, known, orig); r >= 0 {
			rank[i] = r
			order = append(order, i)
		}
	}
	sort.SliceStable(order, func(a, b int) bool { return rank[order[a]] < rank[order[b]] })
	return order
}

// huntEnabled: the hunt needs a way to download from Usenet quickly (torrents are judged by their names).
func huntEnabled(cfg config.Map) bool {
	vp := config.Str(cfg, "search.verify_protocol")
	return config.At(cfg, "search.hunt_best_sound") != false && (vp == "usenet" || vp == "") &&
		config.Bool(cfg, "sabnzbd.enabled") && config.Str(cfg, "sabnzbd.url") != "" && config.Str(cfg, "sabnzbd.api_key") != ""
}

// HuntPending says whether some version found by the names is still worth measuring for its sound.
func (c *Ctx) HuntPending(key string, cur *media.Info, cands []*Cand, orig string, P planner.Prefs) bool {
	if !huntEnabled(c.Config()) {
		return false
	}
	probed := map[string]int{}
	for _, r := range c.DB.ListReleases(key) {
		probed[r.Guid] = r.Probed
	}
	var vs []huntVersion
	for _, x := range cands {
		vs = append(vs, huntVersion{x.Raw, x.S.Tracks, probed[x.S.ID]})
	}
	return len(huntOrder(cur.Audio, vs, P, orig)) > 0
}

func huntNote(n int) string {
	return fmt.Sprintf("Looking for the best sound: measuring version %d", n)
}
