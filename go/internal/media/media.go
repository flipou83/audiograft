// Package media describes audio and video: the kind of each audio track, its features (lossless, Atmos...),
// the cut of a film, the picture class. It is the vocabulary the rest of Audiograft speaks.
package media

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/flipou83/audiograft/internal/langs"
)

// Lossless audio classes.
var Lossless = map[string]bool{"truehd": true, "truehd_atmos": true, "dtshd_ma": true, "dts_x": true, "flac": true, "pcm": true}

// Pretty is the readable name of an audio class.
var Pretty = map[string]string{"truehd": "TrueHD", "truehd_atmos": "TrueHD Atmos", "ddp": "DD+", "ddp_atmos": "DD+ Atmos",
	"ac3": "DD", "dtshd_ma": "DTS-HD MA", "dts_x": "DTS:X", "dtshd_hra": "DTS-HD HRA", "dts": "DTS",
	"flac": "FLAC", "pcm": "PCM", "aac": "AAC", "opus": "Opus", "mp3": "MP3", "vorbis": "Vorbis"}

var wordRx = regexp.MustCompile(`[a-z]+`)

// AudioClass names the audio kind (truehd_atmos, dtshd_ma, ddp, ac3...) from the codec, profile and Atmos/DTS:X flags.
func AudioClass(codec, profile string, atmos, dtsX bool) string {
	p := strings.ToLower(profile)
	atmos = atmos || strings.Contains(p, "atmos")
	dtsX = dtsX || strings.Contains(p, "dts:x") || strings.Contains(p, "dts-x")
	switch {
	case codec == "truehd":
		if atmos {
			return "truehd_atmos"
		}
		return "truehd"
	case codec == "eac3":
		if atmos {
			return "ddp_atmos"
		}
		return "ddp"
	case codec == "ac3":
		return "ac3"
	case codec == "dts":
		for _, w := range wordRx.FindAllString(p, -1) {
			if w == "ma" {
				if dtsX {
					return "dts_x"
				}
				return "dtshd_ma"
			}
		}
		if strings.Contains(p, "hra") || strings.Contains(p, "high res") {
			return "dtshd_hra"
		}
		return "dts"
	case strings.HasPrefix(codec, "pcm"):
		return "pcm"
	}
	return codec
}

// FeaturesOf is what a class of audio counts as: "lossless", "atmos", "dolby_lossless"... Sorted.
func FeaturesOf(cls string) []string {
	f := map[string]bool{"any": true, cls: true}
	if Lossless[cls] {
		f["lossless"] = true
	}
	if cls == "truehd_atmos" || cls == "ddp_atmos" {
		f["atmos"] = true
	}
	if cls == "truehd_atmos" || cls == "dts_x" {
		f["lossless_spatial"] = true
	}
	if cls == "ddp_atmos" {
		f["lossy_spatial"] = true
	}
	if !Lossless[cls] {
		f["lossy"] = true
	}
	if cls == "dtshd_ma" || cls == "dts_x" {
		f["lossy"], f["lossy_spatial"] = true, true // its DTS core is inside: its own lossy fallback
	}
	if cls == "dts_x" {
		f["dts_x"] = true
	}
	if strings.HasPrefix(cls, "truehd") {
		f["truehd"] = true
	}
	if cls == "truehd" || cls == "truehd_atmos" {
		f["dolby_lossless"] = true
	}
	if cls == "dtshd_ma" || cls == "dts_x" {
		f["dts_lossless"] = true
	}
	out := make([]string, 0, len(f))
	for k := range f {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Editions are the known cuts of a film.
var Editions = []string{"theatrical", "extended", "directors_cut", "final_cut", "special_edition", "ultimate", "uncut", "unrated"}

var edSep = regexp.MustCompile(`[._'\x{2019}\-{}\[\]()]+`)
var edPatterns = []struct {
	key string
	rx  *regexp.Regexp
}{
	{"extended", regexp.MustCompile(`\bextended\b`)},
	{"directors_cut", regexp.MustCompile(`\bdirector s? ?cut\b|\bdirectors cut\b`)},
	{"final_cut", regexp.MustCompile(`\bfinal cut\b`)},
	{"ultimate", regexp.MustCompile(`\bultimate (cut|edition|version)\b`)},
	{"special_edition", regexp.MustCompile(`\bspecial edition\b`)},
	{"uncut", regexp.MustCompile(`\buncut\b`)},
	{"unrated", regexp.MustCompile(`\bunrated\b`)},
	{"theatrical", regexp.MustCompile(`\btheatrical\b`)},
}

// EditionOf tells which cut of the film a release or file name announces. A name that says nothing is the
// theatrical cut. Different cuts have different running times: their sound cannot be mixed.
func EditionOf(title string) string {
	t := edSep.ReplaceAllString(strings.ToLower(title), " ")
	for _, p := range edPatterns {
		if p.rx.MatchString(t) {
			return p.key
		}
	}
	return "theatrical"
}

// Layout writes a channel count as 5.1 / 7.1 text.
func Layout(ch int) string {
	switch ch {
	case 1:
		return "1.0"
	case 2:
		return "2.0"
	case 6:
		return "5.1"
	case 8:
		return "7.1"
	}
	return fmt.Sprintf("%dch", ch)
}

// AudioTrack is one audio track: language, class, channels, bitrate, features.
type AudioTrack struct {
	Ordinal   int      `json:"ordinal"`
	Index     int      `json:"index"`
	Codec     string   `json:"codec"`
	Cls       string   `json:"cls"`
	Channels  int      `json:"channels"`
	Lang      string   `json:"lang"`
	Title     string   `json:"title"`
	Default   bool     `json:"default"`
	Bitrate   int      `json:"bitrate"`
	Confirmed bool     `json:"confirmed"` // false = guessed from a release name only
	Features  []string `json:"features"`
	Comment   bool     `json:"comment,omitempty"` // the file itself marks it as a commentary
	NoCore    bool     `json:"no_core,omitempty"` // DTS-HD MA / DTS:X without its DTS core: no lossy fallback inside
}

// Label is the readable name of the track ("English TrueHD Atmos 7.1").
func (t AudioTrack) Label() string {
	lang := "Und"
	if t.Lang != "und" {
		lang = langs.Name(t.Lang)
	}
	pretty := t.Cls
	if p, ok := Pretty[t.Cls]; ok {
		pretty = p
	}
	lay := ""
	if t.Channels != 0 {
		lay = Layout(t.Channels)
	}
	return strings.TrimSpace(fmt.Sprintf("%s %s %s", lang, pretty, lay))
}

// HasFeature reports whether the track carries a feature.
func (t AudioTrack) HasFeature(f string) bool {
	if t.NoCore && (f == "lossy" || f == "lossy_spatial") && (t.Cls == "dtshd_ma" || t.Cls == "dts_x") {
		return false // its DTS core is missing, so it is no fallback of its own
	}
	// the richer track carries the plainer one: DD+ Atmos is a DD+ track with the Atmos objects on top, DTS:X is
	// DTS-HD MA with the objects on top (and both keep their lossy fallback inside)
	if (t.Cls == "ddp_atmos" && f == "ddp") || (t.Cls == "dts_x" && f == "dtshd_ma") {
		return true
	}
	for _, x := range t.Features {
		if x == f {
			return true
		}
	}
	for _, x := range FeaturesOf(t.Cls) {
		if x == f {
			return true
		}
	}
	return false
}

// ResolutionClass is "2160p", "1080p", "720p" or "sd" from the picture size.
func ResolutionClass(w, h int) string {
	switch {
	case h >= 1900 || w >= 3600:
		return "2160p"
	case h >= 1000 || w >= 1800:
		return "1080p"
	case h >= 700 || w >= 1200:
		return "720p"
	}
	return "sd"
}

// LangMatches is true when a track's language is the wanted one ("original" = the film's original language;
// an unknown language only matches the original).
func LangMatches(trackLang, wanted, orig string) bool {
	if wanted == "original" {
		wanted = orig
	} else {
		wanted = langs.Norm(wanted)
	}
	if trackLang == "und" {
		return wanted == orig && wanted != "und"
	}
	return wanted != "und" && trackLang == wanted
}

// Requirement is "in this language I want this feature".
type Requirement struct {
	Language string `json:"language"`
	Feature  string `json:"feature"`
}

// Satisfies is true when a track satisfies a requirement.
func Satisfies(t AudioTrack, r Requirement, orig string) bool {
	return LangMatches(t.Lang, r.Language, orig) && t.HasFeature(r.Feature)
}

// MissingRequirements are the requirements that no track of the list satisfies.
func MissingRequirements(tracks []AudioTrack, reqs []Requirement, orig string) []Requirement {
	var out []Requirement
	for _, r := range reqs {
		ok := false
		for _, t := range tracks {
			if Satisfies(t, r, orig) {
				ok = true
				break
			}
		}
		if !ok {
			out = append(out, r)
		}
	}
	return out
}
