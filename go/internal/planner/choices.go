package planner

import "github.com/flipou83/audiograft/internal/media"

// PlainLanguages: see plainLanguages.
func PlainLanguages(p Prefs, orig string) []string { return plainLanguages(p, orig) }

// The languages asked for, "original" replaced by the real one (left out when it is not known).
func plainLanguages(p Prefs, orig string) (out []string) {
	for _, lg := range p.Audio.Languages {
		if lg == "original" {
			lg = orig
		}
		if lg != "" && lg != "und" && !contains(out, lg) {
			out = append(out, lg)
		}
	}
	return out
}

// plainWishes: a simple French track is better than none. Asked for after all the others: a better kind of sound in
// that language comes first.
func plainWishes(p Prefs, orig string) (out []Wish) {
	if !p.Audio.AnySound {
		return nil
	}
	for _, lg := range plainLanguages(p, orig) {
		out = append(out, Wish{lg, "any", "nice"})
	}
	return out
}

// LanguagePoints is what a wanted language is worth, just for being there.
const LanguagePoints = 20

func languagePoints(p Prefs, orig string, tracks []media.AudioTrack) float64 {
	if !p.Audio.AnySound {
		return 0
	}
	n := 0
	for _, lg := range plainLanguages(p, orig) {
		for i := range tracks {
			if tracks[i].Lang == lg && !extra(&tracks[i]) {
				n += LanguagePoints
				break
			}
		}
	}
	return float64(n)
}

// badFloor is the lowest resolution that may replace a damaged file: the one of the settings (1080p), or its own when that
// is lower.
func badFloor(p Prefs, res string) int {
	floor, ok := resRank[p.Video.DamagedMin]
	if !ok {
		floor = resRank["1080p"]
	}
	if r, ok := resRank[res]; ok && r < floor {
		return r
	}
	return floor
}

// losesHDR: your HDR picture is never replaced by one without it, nor a Dolby Vision one by a plain HDR. Profile 7 does
// not count: TVs only read its HDR10 part. A version whose name is in doubt is read before it is judged.
func losesHDR(cur Vid, nw *Source) bool {
	if nw.HDRUnverified || nw.DVUnverified {
		return false
	}
	tier := hdrTier(cur)
	return tier >= 2 && hdrTier(nw.Video) == 0 || cur.DV && cur.DVProfile != 7 && !nw.Video.DV
}
