package engine

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/langs"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/planner"
	"github.com/flipou83/audiograft/internal/releases"
)

// The hunt for the best sound. What the names announce is left to the planner: it picks the best, downloads it, and plans
// again when a name lied. The hunt is only for what the names HIDE: a "TrueHD 7.1" or a "DDP5.1" can carry Atmos without
// saying so. Such a version is worth a download only when the film is known to exist in Atmos (another version says so)
// and no version names that kind of Atmos for the wanted language: otherwise the plain name is believed. The smallest is
// tried first, and the hunt stops after three versions in a row that brought nothing new. What was measured is written in
// the release database and is never downloaded again to be checked.

var huntTargets = []string{"truehd_atmos", "dts_x", "ddp_atmos"}

const (
	huntMax     = 40 // only a safety stop
	huntUseless = 3  // versions in a row that taught nothing better
)

// reallyRead: the sound of this version was read in the file itself.
const reallyRead = 3

type huntVersion struct {
	r      Rel
	audio  []media.AudioTrack
	probed int // 2 = not to be measured (again), but its sound is only the one of its name; reallyRead = it was measured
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
		if v.probed >= reallyRead {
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

// hiddenIn says which better sound a class can hide ("" = none).
func hiddenIn(cls string) string {
	switch cls {
	case "truehd":
		return "truehd_atmos"
	case "ddp":
		return "ddp_atmos"
	}
	return ""
}

// atmosClues reads the names once: does the film exist in Atmos at all, and which kinds are announced or known for each
// wanted language.
func atmosClues(cur []media.AudioTrack, versions []huntVersion, want []string, orig string) (exists bool, named map[string]map[string]bool) {
	named = map[string]map[string]bool{}
	for _, lg := range want {
		named[lg] = map[string]bool{}
	}
	for _, t := range cur {
		exists = exists || strings.HasSuffix(t.Cls, "_atmos")
	}
	for _, v := range versions {
		for _, t := range v.audio {
			if !strings.HasSuffix(t.Cls, "_atmos") || v.probed == 2 { // (a version that failed proves nothing)
				continue
			}
			exists = true
			for _, lg := range want {
				if langs.Norm(t.Lang) == lg || (v.probed < reallyRead && HasNeededLanguage(v.r, orig, []string{lg})) {
					named[lg][t.Cls] = true
				}
			}
		}
	}
	return exists, named
}

// reNoAtmos: DVD and television copies, and the formats of that time, never held Atmos: measuring one teaches nothing.
var reNoAtmos = regexp.MustCompile(`(?i)\b(?:xvid|divx|dvd|dvd[ ._-]?rip|dvd[ ._-]?r|dvd[ ._-]?[59]|dvdscr|vhs|vhs[ ._-]?rip|tv[ ._-]?rip|sat[ ._-]?rip|hdtv|pdtv|sdtv|dsr|cam|hdcam|telesync|480[ip]|576[ip]|mp3)\b`)

// huntRank: 1 it may hide Atmos behind a plain DD+ / TrueHD, 2 its sound is unknown, -1 nothing to hope for.
func huntRank(v huntVersion, want []string, known, named map[string]map[string]bool, orig string) int {
	if v.r.Protocol != "usenet" || v.probed >= 2 || planner.IsDiscName(v.r.Title) || reNoAtmos.MatchString(releases.AfterTitle(v.r.Title)) {
		return -1
	}
	best := -1
	better := func(r int) {
		if best < 0 || r < best {
			best = r
		}
	}
	for _, lg := range want {
		missing := func(target string) bool { return !known[lg][target] && !named[lg][target] }
		if !missing("truehd_atmos") && !missing("ddp_atmos") {
			continue
		}
		mine := HasNeededLanguage(v.r, orig, []string{lg})
		if len(v.audio) == 0 && mine && !known[lg]["truehd_atmos"] && !known[lg]["ddp_atmos"] {
			better(2)
		}
		for _, t := range v.audio {
			l := langs.Norm(t.Lang)
			if l != lg && !(mine && (l == "und" || reMultiWord.MatchString(releases.AfterTitle(v.r.Title)))) {
				continue
			}
			if h := hiddenIn(t.Cls); h != "" && missing(h) && (t.Channels == 0 || t.Channels >= 6) {
				better(1)
			}
		}
	}
	return best
}

// huntOrder lists the versions worth measuring, the most promising first, then the smallest.
func huntOrder(cur []media.AudioTrack, versions []huntVersion, P planner.Prefs, orig string) []int {
	want := wantedLanguages(P, orig)
	known := knownSound(cur, versions)
	if len(want) == 0 || huntDone(want, known) {
		return nil
	}
	exists, named := atmosClues(cur, versions, want, orig)
	if !exists {
		return nil // no version of this film says Atmos: nothing is hidden
	}
	rank := map[int]int{}
	var order []int
	for i, v := range versions {
		if r := huntRank(v, want, known, named, orig); r >= 0 { // (torrents are never downloaded just to look)
			rank[i] = r
			order = append(order, i)
		}
	}
	sort.SliceStable(order, func(a, b int) bool {
		x, y := order[a], order[b]
		if rank[x] != rank[y] {
			return rank[x] < rank[y]
		}
		return versions[x].r.Size < versions[y].r.Size
	})
	return order
}

// taughtSomething says whether a measured version holds a sound of a wanted language better than what was known.
func taughtSomething(before map[string]map[string]bool, audio []media.AudioTrack, want []string) bool {
	for _, t := range audio {
		for _, lg := range want {
			if langs.Norm(t.Lang) == lg && wouldAdd(before[lg], t.Cls) {
				return true
			}
		}
	}
	return false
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
		probed[r.Guid] = measuredLevel(r.Probed, viewOf(r))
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

// measuredLevel tells a version that was really read from one that could not be downloaded (both are written "2").
func measuredLevel(probed int, view releases.View) int {
	if probed >= 2 && view.Probed >= 2 {
		return reallyRead
	}
	return probed
}
