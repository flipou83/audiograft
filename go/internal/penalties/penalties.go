// Package penalties decides when a release must not become the VIDEO of a file: fake 4K upscales, and anything
// Radarr/Sonarr penalise heavily in the quality profile (a custom format at -10000 means "never take this").
// Such a release can still lend its sound: an upscale has perfectly good audio.
package penalties

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/flipou83/audiograft/internal/releases"
)

// Settings are the "search" settings that drive the rules.
type Settings struct {
	AvoidPenalizedVideo bool `json:"avoid_penalized_video"`
	PenaltyBlockAt      int  `json:"penalty_block_at"`
	AvoidFake4K         bool `json:"avoid_fake_4k"`
	// DVFallbackCheck: a release refused only because its NAME says Dolby Vision without saying HDR ("Dolby Vision (No
	// HDR Fallback)" at -10000) is not refused up front: the real file is read after the download and decides.
	DVFallbackCheck bool `json:"dv_fallback_check"`
	// Zero: formats that count for nothing, whatever the profile says (after.zero_formats).
	Zero []string `json:"-"`
}

var reDVNoFallback = regexp.MustCompile(`(?i)((dolby[ .]?vision|\bdv\b|dovi).*(no|without|w/o|missing)\W*(hdr|fallback))|((no|without|w/o|missing)\W*hdr.*fallback)`)

// IsDVFallbackFormat is true for the custom formats that punish a Dolby Vision name without a mention of HDR.
func IsDVFallbackFormat(name string) bool { return reDVNoFallback.MatchString(name) }

// HDRPending is true for a 4K whose NAME does not mention HDR: the name may simply be incomplete, so the real file decides.
func HDRPending(s Settings, r Release, v releases.View) bool {
	return s.DVFallbackCheck && s.AvoidFake4K && !LooksUpscaled(r.Title) && v.Video.Res == "2160p" &&
		(v.Video.HDR == "" || v.Video.HDR == "sdr") && v.Video.Source != "probe"
}

// DVFallbackPending is true when the only thing against a release is such a format: the file must be read to know.
func DVFallbackPending(s Settings, r Release, scores map[string]int) bool {
	if !s.DVFallbackCheck || !s.AvoidPenalizedVideo {
		return false
	}
	for _, n := range r.CustomFormats {
		if sc, ok := scores[n]; ok && sc <= s.PenaltyBlockAt && IsDVFallbackFormat(n) {
			return true
		}
	}
	return false
}

// Release is what the rules need to know of a release.
type Release struct {
	Title         string
	CustomFormats []string
	Score         *float64 // Radarr/Sonarr's total score for the release, when known
}

// Python: (?<![a-z0-9])(?:ai[ ._-]?)?(?:up[ ._-]?scal(?:e|ed|ing|er)|upres(?:ed)?|ai[ ._-]?(?:enhanc|remaster)\w*)(?![a-z0-9])
// Go has no look-around, so both neighbours are matched as ordinary characters (or the start / end of the name).
var upscale = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:ai[ ._-]?)?(?:up[ ._-]?scal(?:e|ed|ing|er)|upres(?:ed)?|ai[ ._-]?(?:enhanc|remaster)\w*)(?:$|[^a-z0-9])`)

// LooksUpscaled is true when the name says it is an upscale ("Upscale", "AI.Upscaled", "Upres"...).
func LooksUpscaled(title string) bool {
	return upscale.MatchString(strings.ReplaceAll(title, "_", "."))
}

// VideoBlockReasons says why a release must not be used as the video of a file (plain sentences; empty = fine).
// scores is {custom format name: score} of the item's quality profile.
func VideoBlockReasons(s Settings, r Release, v releases.View, scores map[string]int) []string {
	if !s.AvoidPenalizedVideo {
		return nil
	}
	var out []string
	skipped := 0.0 // the points of the Dolby Vision format that the real file will judge instead
	for _, n := range r.CustomFormats {
		if sc, ok := scores[n]; ok && sc < 0 && slices.ContainsFunc(s.Zero, func(z string) bool { return strings.EqualFold(z, n) }) {
			skipped += float64(sc)
			continue
		}
		if sc, ok := scores[n]; ok && sc <= s.PenaltyBlockAt {
			if s.DVFallbackCheck && IsDVFallbackFormat(n) {
				skipped += float64(sc)
				continue
			}
			out = append(out, fmt.Sprintf("custom format '%s' is rated %d in your profile", n, sc))
		}
	}
	if len(out) == 0 && r.Score != nil && *r.Score-skipped <= float64(s.PenaltyBlockAt) {
		out = append(out, fmt.Sprintf("Radarr/Sonarr rate this release %d", int(*r.Score)))
	}
	if s.AvoidFake4K {
		switch {
		case LooksUpscaled(r.Title):
			out = append(out, "the name says it is an upscale (not a real 4K)")
		case v.Video.Res == "2160p" && (v.Video.HDR == "" || v.Video.HDR == "sdr") && v.Video.Source != "probe":
			if !s.DVFallbackCheck { // with the check on, the real file is read after the download and decides
				out = append(out, "2160p without HDR: almost always an upscale of a 1080p source")
			}
		}
	}
	return out
}
