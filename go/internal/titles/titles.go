// Package titles writes release-style names. A combined file gets a name that honestly describes what is inside
// (video from one version, audio from others). Radarr/Sonarr read the file name to rate a file, so this is also what
// lets them (and us, before building anything) know what score the combined file would get.
//
// Python's version uses look-behind / look-ahead, which Go's regexp does not have: the same rules are written with
// explicit boundary checks (see boundaryRx).
package titles

import (
	"regexp"
	"sort"
	"strings"

	"github.com/flipou83/audiograft/internal/media"
)

const audioAlts = `true[-. ]?hd|atmos|dts[-. ]?hd(?:[-. ]?(?:ma|hra?))?|dts[-. ]?hra?|dts[-. ]?x|dts[-. ]?es|dts|` +
	`e[-. ]?ac[-. ]?3|dd\+|ddpa?|dd|ac[-. ]?3|flac|lpcm|pcm|aac|opus|mp3|ma|hra`

// boundaryRx: an audio word that neither follows nor is followed by a letter or digit. The boundary characters are
// matched (not just asserted), so the replacement loop below puts them back.
var boundaryRx = regexp.MustCompile(`(?i)(^|[^A-Za-z0-9])((?:` + audioAlts + `)(?:[-. _]?[1-9][. _][0-9])?)($|[^A-Za-z0-9])`)
var sEpRx = regexp.MustCompile(`(?i)S\d{1,2}E\d{1,3}`)
var groupRx = regexp.MustCompile(`-([A-Za-z0-9]+)(\[[^\]]*\])?$`)
var extRx = regexp.MustCompile(`(?i)\.(mkv|mp4|m4v)$`)
var gapRx = regexp.MustCompile(`[ ._]*\x00[ ._]*(?:\x00[ ._]*)*`)
var emptyBracketRx = regexp.MustCompile(`\[[ ._-]*\]|\([ ._-]*\)`)
var badCharRx = regexp.MustCompile("[\\\\/:*?\"<>|\x00-\x1f]")

var notGroups = map[string]bool{"dl": true, "rip": true, "ray": true, "hd": true, "ma": true, "hra": true, "x": true, "web": true}

// Rank orders audio kinds, best first.
var Rank = map[string]int{"truehd_atmos": 9, "dts_x": 8, "truehd": 7, "dtshd_ma": 7, "flac": 6, "pcm": 6, "ddp_atmos": 5,
	"dtshd_hra": 4, "ddp": 3, "dts": 2, "ac3": 2, "aac": 1, "opus": 1, "mp3": 0}

var words = map[string][]string{"truehd_atmos": {"TrueHD", "Atmos"}, "truehd": {"TrueHD"}, "dts_x": {"DTS-X"},
	"dtshd_ma": {"DTS-HD", "MA"}, "dtshd_hra": {"DTS-HD", "HRA"}, "ddp_atmos": {"DDP", "Atmos"}, "ddp": {"DDP"},
	"dts": {"DTS"}, "ac3": {"DD"}, "flac": {"FLAC"}, "pcm": {"LPCM"}, "aac": {"AAC"}, "opus": {"Opus"}, "mp3": {"MP3"}}

// Track is what the name needs to know of an audio track.
type Track struct {
	Cls      string
	Channels int
	Bitrate  int
}

// AudioWords are the words describing the best audio of a track list, e.g. "TrueHD.Atmos.7.1". The best `kinds`
// kinds of audio present are named, so every kept track counts for the Radarr/Sonarr score.
func AudioWords(tracks []Track, sep string, kinds int) []string {
	ts := append([]Track(nil), tracks...)
	sort.SliceStable(ts, func(i, j int) bool {
		if Rank[ts[i].Cls] != Rank[ts[j].Cls] {
			return Rank[ts[i].Cls] > Rank[ts[j].Cls]
		}
		return ts[i].Bitrate > ts[j].Bitrate
	})
	seen := map[string]bool{}
	var out []string
	for _, t := range ts {
		w, ok := words[t.Cls]
		if seen[t.Cls] || !ok || len(seen) >= kinds {
			continue
		}
		seen[t.Cls] = true
		w = append([]string(nil), w...)
		if lay := media.Layout(t.Channels); !strings.HasSuffix(lay, "ch") {
			w = append(w, lay)
		}
		out = append(out, strings.Join(w, sep))
	}
	return out
}

// headIndex is where the year (1900-2099, not part of a longer number) or SxxExx begins; -1 when neither is there.
func headIndex(t string) int {
	best := -1
	for i := 0; i+4 <= len(t); i++ {
		if !(strings.HasPrefix(t[i:], "19") || strings.HasPrefix(t[i:], "20")) {
			continue
		}
		if !isDigits(t[i+2:i+4]) || (i > 0 && isDigit(t[i-1])) || (i+4 < len(t) && isDigit(t[i+4])) {
			continue
		}
		best = i
		break
	}
	if loc := sEpRx.FindStringIndex(t); loc != nil && (best < 0 || loc[0] < best) {
		best = loc[0]
	}
	return best
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }
func isDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if !isDigit(s[i]) {
			return false
		}
	}
	return true
}

// replaceAudio swaps every audio word of s for a NUL mark.
func replaceAudio(s string) string {
	var out strings.Builder
	pos := 0
	for pos < len(s) {
		m := boundaryRx.FindStringSubmatchIndex(s[pos:])
		if m == nil {
			break
		}
		out.WriteString(s[pos : pos+m[4]]) // up to (and including) the leading boundary
		out.WriteByte(0)
		pos += m[5] // the trailing boundary stays for the next search
	}
	out.WriteString(s[pos:])
	return out.String()
}

// ComposeTitle: baseTitle is a release name or file name; tracks are those of the combined file. The
// video / source / group words stay, the audio words are replaced.
func ComposeTitle(baseTitle string, tracks []Track, kinds int) string {
	t := extRx.ReplaceAllString(strings.TrimSpace(baseTitle), "")
	sep := " "
	if strings.Count(t, ".") >= strings.Count(t, " ") {
		sep = "."
	}
	head, tail := "", t
	if i := headIndex(t); i >= 0 {
		head, tail = t[:i], t[i:]
	}
	group := ""
	if gm := groupRx.FindStringSubmatchIndex(tail); gm != nil && !notGroups[strings.ToLower(tail[gm[2]:gm[3]])] {
		group, tail = tail[gm[0]:], tail[:gm[0]]
	}
	tail = replaceAudio(tail)
	tail = gapRx.ReplaceAllString(tail, sep)
	tail = strings.Trim(emptyBracketRx.ReplaceAllString(tail, ""), " ._-")
	name := head + tail
	if w := AudioWords(tracks, sep, kinds); len(w) > 0 {
		name += sep + strings.Join(w, sep)
	}
	name += group
	return strings.TrimSpace(badCharRx.ReplaceAllString(name, ""))
}
