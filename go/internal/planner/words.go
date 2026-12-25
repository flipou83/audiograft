package planner

import (
	"slices"
	"strings"

	"github.com/flipou83/audiograft/internal/langs"
)

// The words of the settings, as the rest of the program writes them.
var oneWord = map[string]string{"h264": "h264", "x264": "h264", "avc": "h264", "h265": "hevc", "x265": "hevc", "4k": "2160p", "uhd": "2160p", "2160": "2160p",
	"1080": "1080p", "fullhd": "1080p", "fhd": "1080p", "720": "720p", "576": "576p", "480": "480p", "hdr10+": "hdr10plus", "dolbyvision": "dv", "dovi": "dv"}

func words(l []string) []string {
	out := l[:0:0]
	for _, w := range l {
		w = strings.ToLower(strings.TrimSpace(w))
		if s, ok := oneWord[strings.NewReplacer(".", "", " ", "", "-", "").Replace(w)]; ok {
			w = s
		}
		if w != "" && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}

func langCode(l string) string {
	l = strings.TrimSpace(l)
	if l == "" || l == "*" || strings.EqualFold(l, "original") || strings.EqualFold(l, "any") {
		return strings.ToLower(l)
	}
	return langs.Norm(l)
}

func langCodes(l []string) []string {
	out := l[:0:0]
	for _, x := range l {
		if c := langCode(x); c != "" && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}

// Tidy writes the wishes in the words of the program: "Fr" or "French" is "fra", "H.265" is "hevc", "4K" is "2160p".
func (p *Prefs) Tidy() {
	v, a := &p.Video, &p.Audio
	for _, l := range []*[]string{&v.CodecOrder, &v.CodecBan, &v.ResolutionOrder, &v.ResolutionBan, &v.HDROrder, &v.HDRBan, &v.EditionOrder, &v.EditionBan, &v.FormatOrder, &v.FormatBan} {
		*l = words(*l)
	}
	a.Languages, a.RemoveLanguages = langCodes(a.Languages), langCodes(a.RemoveLanguages)
	kinds := map[string][]string{}
	for l, k := range a.Kinds {
		kinds[langCode(l)] = k
	}
	if a.Kinds != nil {
		a.Kinds = kinds
	}
	for i := range a.Requirements {
		a.Requirements[i].Language = langCode(a.Requirements[i].Language)
	}
}
