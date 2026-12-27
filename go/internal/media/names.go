package media

import (
	"regexp"
	"slices"
	"strings"

	"github.com/flipou83/audiograft/internal/langs"
)

// The two ways a French track can be voiced (Québec or France, "international"...). The standard name keeps the mark,
// because the language code is the same for both and the title is the only place that tells them apart.
var frenchVariant = regexp.MustCompile(`(?i)(^|[^a-z0-9])(vfq|vff|vfi|vf2)($|[^a-z0-9])`)

// VFQ marks: in the title of a track, then in the name of a release.
var (
	frenchTitle = regexp.MustCompile(`(?i)(^|[^a-z0-9])(vfq|vff|vfi|vf2|truefrench|french|fran[çc]ais)($|[^a-z0-9])`)
	quebecTitle = regexp.MustCompile(`(?i)qu[ée]b[ée]c|canad`)
	vfqName     = regexp.MustCompile(`(?i)(^|[^a-z0-9])(vfq|vq|qu[ée]b[ée]cois)($|[^a-z0-9])`)
	twoFrench   = regexp.MustCompile(`(?i)(^|[^a-z0-9])vf2($|[^a-z0-9])`)
	otherFrench = regexp.MustCompile(`(?i)(^|[^a-z0-9])(vff|vfi|vf2|truefrench)($|[^a-z0-9])`)
)

// IsVFQ is true for a French track voiced in Québec (see MarkFrench).
func (t AudioTrack) IsVFQ() bool { return t.FrenchVoice() == "VFQ" }

// FrenchVoice is the mark of a French track (VFQ, VFF, VFI, VF2), "" without one. "Français (Québec)" and "Français
// (France)" are the names Audiograft writes.
func (t AudioTrack) FrenchVoice() string {
	if langs.Norm(t.Lang) != "fra" {
		return ""
	}
	if m := frenchVariant.FindStringSubmatch(t.Title); m != nil {
		return strings.ToUpper(m[2])
	}
	switch {
	case strings.Contains(t.Title, "Français (Québec)"):
		return "VFQ"
	case strings.Contains(t.Title, "Français (France)"):
		return "VFF"
	}
	return ""
}

// TellFrench marks as the voices of France the French tracks without a mark that stand beside the Québec ones: the new
// file must tell them apart.
func TellFrench(tracks []AudioTrack) {
	if !slices.ContainsFunc(tracks, AudioTrack.IsVFQ) {
		return
	}
	for i := range tracks {
		if t := &tracks[i]; langs.Norm(t.Lang) == "fra" && t.FrenchVoice() == "" {
			t.Title = strings.TrimSpace(t.Title + " VFF")
		}
	}
}

// NameSaysVFQ: the name of the release announces the Québec voices, and no other French ones.
func NameSaysVFQ(name string) bool {
	return vfqName.MatchString(name) && !otherFrench.MatchString(name)
}

// NameHoldsVFQ: the Québec voices are there, alone or beside the ones of France ("VFF.VFQ", or "VF2" for the two).
func NameHoldsVFQ(name string) bool { return vfqName.MatchString(name) || twoFrench.MatchString(name) }

// MarkFrench gives the tracks with "VFQ" written in the title of those that are voiced in Québec but say it otherwise:
// "Français (Canada)", or a release named VFQ with a single French track that says nothing. name is the release (or the
// file). A track that Audiograft named itself without a mark is not guessed from the name: its sound may come from
// another version than the one the file is named after.
func MarkFrench(name string, tracks []AudioTrack) []AudioTrack {
	out := append([]AudioTrack(nil), tracks...)
	film := []int{}
	for i := range out {
		if l := out[i].Lang; (l == "" || l == "und") && frenchTitle.MatchString(out[i].Title) {
			out[i].Lang = "fra" // no language tag, but the title says it
		}
	}
	for i, t := range out {
		low := strings.ToLower(t.Title)
		if langs.Norm(t.Lang) != "fra" || t.Comment || strings.Contains(low, "comment") || strings.Contains(low, "descri") {
			continue
		}
		film = append(film, i)
		if t.FrenchVoice() == "" && quebecTitle.MatchString(t.Title) {
			out[i].Title += " VFQ"
		}
	}
	if len(film) == 1 && NameSaysVFQ(name) {
		if t := &out[film[0]]; t.FrenchVoice() == "" && t.Title != t.StandardName() {
			t.Title = strings.TrimSpace(t.Title + " VFQ")
		}
	}
	return out
}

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
	switch v := t.FrenchVoice(); v {
	case "":
	case "VFQ":
		name = strings.Replace(name, "Français", "Français (Québec)", 1)
	case "VFF":
		name = strings.Replace(name, "Français", "Français (France)", 1)
	default:
		name += " (" + v + ")"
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
