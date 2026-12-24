package media

import (
	"regexp"
	"strings"

	"github.com/flipou83/audiograft/internal/langs"
)

// The two ways a French track can be voiced (Québec or France, "international"...). The standard name keeps the mark,
// because the language code is the same for both and the title is the only place that tells them apart.
var frenchVariant = regexp.MustCompile(`(?i)(^|[^a-z0-9])(vfq|vff|vfi|vf2)($|[^a-z0-9])`)

// StandardName is the name written on every audio track of a file that is built: language, codec (with Atmos or
// DTS:X when there), channels. A French track is named in French ("Français DD+ 5.1"), every other one in English
// ("English TrueHD Atmos 7.1", "Chinese DD 5.1"). A commentary or description track keeps saying so.
func (t AudioTrack) StandardName() string {
	code := langs.Norm(t.Lang)
	if code == "und" && strings.TrimSpace(t.Title) != "" {
		return t.Title // without a language tag the title may be the only clue of the language: never erase it
	}
	french := code == "fra"
	lang := langs.Name(code)
	switch {
	case french:
		lang = "Français"
	case code == "und":
		lang = "Unknown language"
	}
	codec := t.Cls
	if p, ok := Pretty[t.Cls]; ok {
		codec = p
	}
	name := lang + " " + codec
	if t.Channels != 0 {
		name += " " + Layout(t.Channels)
	}
	if m := frenchVariant.FindStringSubmatch(t.Title); french && m != nil {
		name += " (" + strings.ToUpper(m[2]) + ")"
	}
	low := strings.ToLower(t.Title)
	note := ""
	switch {
	case t.Comment || strings.Contains(low, "comment"):
		note = "commentary"
		if french {
			note = "commentaire"
		}
	case strings.Contains(low, "descri"):
		note = "audio description"
		if french {
			note = "audiodescription"
		}
	}
	if note != "" {
		name += " (" + note + ")"
	}
	return strings.TrimSpace(name)
}
