// Package penalties decides when a release must not become the VIDEO of a file: fake 4K upscales, and anything
// Radarr/Sonarr penalise heavily in the quality profile (a custom format at -10000 means "never take this").
// Such a release can still lend its sound: an upscale has perfectly good audio.
package penalties

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/flipou83/audiograft/internal/releases"
)

// Settings are the "search" settings that drive the rules.
type Settings struct {
	AvoidPenalizedVideo bool `json:"avoid_penalized_video"`
	PenaltyBlockAt      int  `json:"penalty_block_at"`
	AvoidFake4K         bool `json:"avoid_fake_4k"`
}

// Release is what the rules need to know of a release.
type Release struct {
	Title         string
	CustomFormats []string
	Score         *float64 // Radarr/Sonarr's total score for the release, when known
}

// Python: (?<![a-z0-9])(?:ai[ ._-]?)?(?:up[ ._-]?scal(?:e|ed|ing|er)|upres(?:ed)?|ai[ ._-]?(?:enhanc|remaster)\w*)(?![a-z0-9])
// Go has no look-around, so the neighbours are checked by hand and the trailing one is matched.
var upscale = regexp.MustCompile(`(?i)^(?:ai[ ._-]?)?(?:up[ ._-]?scal(?:e|ed|ing|er)|upres(?:ed)?|ai[ ._-]?(?:enhanc|remaster)\w*)(?:$|[^a-z0-9])`)

func alnum(b byte) bool {
	return (b >= '0' && b <= '9') || (b|0x20 >= 'a' && b|0x20 <= 'z')
}

// LooksUpscaled is true when the name says it is an upscale ("Upscale", "AI.Upscaled", "Upres"...).
func LooksUpscaled(title string) bool {
	t := strings.ReplaceAll(title, "_", ".")
	for i := 0; i < len(t); i++ {
		if i > 0 && alnum(t[i-1]) {
			continue
		}
		if upscale.MatchString(t[i:]) {
			return true
		}
	}
	return false
}

// VideoBlockReasons says why a release must not be used as the video of a file (plain sentences; empty = fine).
// scores is {custom format name: score} of the item's quality profile.
func VideoBlockReasons(s Settings, r Release, v releases.View, scores map[string]int) []string {
	if !s.AvoidPenalizedVideo {
		return nil
	}
	var out []string
	for _, n := range r.CustomFormats {
		if sc, ok := scores[n]; ok && sc <= s.PenaltyBlockAt {
			out = append(out, fmt.Sprintf("custom format '%s' is rated %d in your profile", n, sc))
		}
	}
	if len(out) == 0 && r.Score != nil && *r.Score <= float64(s.PenaltyBlockAt) {
		out = append(out, fmt.Sprintf("Radarr/Sonarr rate this release %d", int(*r.Score)))
	}
	if s.AvoidFake4K {
		switch {
		case LooksUpscaled(r.Title):
			out = append(out, "the name says it is an upscale (not a real 4K)")
		case v.Video.Res == "2160p" && (v.Video.HDR == "" || v.Video.HDR == "sdr") && v.Video.Source != "probe":
			out = append(out, "2160p without HDR: almost always an upscale of a 1080p source")
		}
	}
	return out
}
