package planner

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/flipou83/audiograft/internal/media"
)

// ---------- helpers that must behave exactly like Python

// round2 is Python's round(x, 2): the decimal text of the exact binary value, rounded half to even.
func round2(x float64) float64 {
	f, _ := strconv.ParseFloat(strconv.FormatFloat(x, 'f', 2, 64), 64)
	return f
}

// pyRepr is Python's str(float): the shortest text that reads back the same, with ".0" for whole numbers.
func pyRepr(x float64) string {
	s := strconv.FormatFloat(x, 'f', -1, 64)
	if !strings.Contains(s, ".") {
		s += ".0"
	}
	return s
}

var nonAlnum = regexp.MustCompile(`[^a-z0-9]`)

func f1(x float64) string { return strconv.FormatFloat(x, 'f', 1, 64) }

func trunc(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

// ---------- small policies

var resRank = map[string]int{"2160p": 4, "1080p": 3, "720p": 2, "576p": 1, "480p": 1, "360p": 1}

// the marks added to a name by those who post the same files again
var repost = regexp.MustCompile(`(?i)(?:[-.](?:ftp|xpost|postbot|obfuscated|obfuscation|obfuscate|scrambled|nzbgeek|gerov|buymore|asrequested|alternativetorequested|whiterev|chamele0n|z0ids3n|rakuv[a-z0-9]*|sample)|\[(?:rarbg|rartv|eztv|ettv)\])+$`)

// PlainTitle is the name of a release without the mark of a repost: "Film-GRP-FTP" holds the files of "Film-GRP".
func PlainTitle(t string) string { return repost.ReplaceAllString(strings.TrimSpace(t), "") }

// DupeName is the same release name (punctuation ignored) and size: the same files, whichever indexer offers them.
func DupeName(c *Source) (string, float64) {
	return nonAlnum.ReplaceAllString(strings.ToLower(PlainTitle(c.Title)), ""), roundHalf1(c.SizeGB)
}

// roundHalf1 is round(x, 1).
func roundHalf1(x float64) float64 {
	f, _ := strconv.ParseFloat(strconv.FormatFloat(x, 'f', 1, 64), 64)
	return f
}

// Dedupe keeps one entry per release.
func Dedupe(cands []*Source) []*Source {
	seen := map[string]bool{}
	var out []*Source
	for _, c := range cands {
		var sb strings.Builder
		name := nonAlnum.ReplaceAllString(strings.ToLower(c.Title), "")
		fmt.Fprintf(&sb, "%s|%s|%s|%s|%s|%s|", name, pyRepr(roundHalf1(c.SizeGB)), c.Video.Codec, c.Video.Res, c.Video.HDR, "")
		for _, t := range c.Tracks {
			fmt.Fprintf(&sb, "%s,%d,%s;", t.Cls, t.Channels, t.Lang)
		}
		k := sb.String()
		if name != "" && seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, c)
	}
	return out
}

func extra(t *media.AudioTrack) bool {
	ti := strings.ToLower(t.Title)
	return t.Comment || strings.Contains(ti, "comment") || strings.Contains(ti, "descript")
}

// IsCommentary: a track where somebody talks over the film.
func IsCommentary(t *media.AudioTrack) bool {
	low := strings.ToLower(t.Title) // "commentaire": the name Audiograft gives a French commentary track
	for _, w := range []string{"commentary", "commentaries", "commentaire", "kommentar", "comentario", "commento"} {
		if strings.Contains(low, w) {
			return true
		}
	}
	return t.Comment // no such word in its name, but the file marks it so
}

func family(t *media.AudioTrack) string {
	if t.Cls == "ac3" || t.Cls == "ddp" {
		return "dolby_lossy"
	}
	return t.Cls
}

type bk [3]int

func bestKey(t *media.AudioTrack) bk { return bk{t.Channels, ClassRank[t.Cls], t.Bitrate} }

// gtClass compares for a choice inside one family: the kind of sound first (Atmos over plain), then channels, then bit rate.
func (a bk) gtClass(b bk) bool {
	return bk{a[1], a[0], a[2]}.gt(bk{b[1], b[0], b[2]})
}

func (a bk) gt(b bk) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

// Universal says whether nearly every player can decode a sound class: Dolby Digital / Digital Plus, AAC, MP3,
// FLAC and PCM (Opus and Vorbis are ranked, but few TVs and boxes play them in 5.1). DTS (even its lossy core and HRA) and TrueHD are not: many TVs and boxes (LG and recent Samsung
// TVs, Apple TV...) play no DTS at all, and a client without TrueHD falls back to nothing.
func Universal(cls string) bool {
	switch cls {
	case "ac3", "ddp", "ddp_atmos", "aac", "mp3", "flac", "pcm":
		return true
	}
	return false
}

// AddMissingCores adds a track every player can read (Dolby first, else AAC) for each language whose tracks are all
// DTS or TrueHD: a lossless DTS / TrueHD alone, or even with its DTS core, plays nowhere on a client without those
// decoders. A DTS-HD MA / DTS:X track that lost its core and has no other lossy track still gets a DTS core as a last
// resort.
func AddMissingCores(final []Pair, donors []*Source) ([]Pair, map[string]bool) {
	final = append([]Pair(nil), final...)
	used := map[string]bool{}
	langs := map[string]bool{}
	haveUniversal := map[string]bool{}
	haveLossy := map[string]bool{}
	noCore := map[string]bool{}
	for _, p := range final {
		t := p.T
		if extra(t) {
			continue
		}
		langs[t.Lang] = true
		if Universal(t.Cls) {
			haveUniversal[t.Lang] = true
		}
		if t.NoCore && (t.Cls == "dtshd_ma" || t.Cls == "dts_x") {
			noCore[t.Lang] = true
		} else if !media.Lossless[t.Cls] || ((t.Cls == "dtshd_ma" || t.Cls == "dts_x") && !t.NoCore) {
			haveLossy[t.Lang] = true
		}
	}
	var order []string
	for l := range langs {
		order = append(order, l)
	}
	sort.Strings(order)
	for _, lg := range order {
		if haveUniversal[lg] {
			continue
		}
		coreOK := noCore[lg] && !haveLossy[lg]
		var bd *Source
		var bt *media.AudioTrack
		pref := func(t *media.AudioTrack) int { // Dolby first, then AAC, a DTS core only as a last resort
			switch t.Cls {
			case "ddp", "ac3", "ddp_atmos":
				return 3
			case "aac":
				return 2
			}
			return 1
		}
		for _, d := range donors {
			for i := range d.Tracks {
				t := &d.Tracks[i]
				if t.Lang != lg || extra(t) || media.Lossless[t.Cls] {
					continue
				}
				if !Universal(t.Cls) && !(coreOK && t.Cls == "dts" && !t.NoCore) {
					continue
				}
				if bt == nil || pref(t) > pref(bt) || (pref(t) == pref(bt) && bestKey(t).gt(bestKey(bt))) {
					bd, bt = d, t
				}
			}
		}
		if bt != nil {
			final = append(final, Pair{bd, bt})
			used[bd.ID] = true
		}
	}
	return final, used
}

// addMissingCoresLegacy is the earlier rule (kept for the parity tests with the Python reference and for people who
// switch the Dolby fallback off): a DTS core, else DD+/DD, only for a DTS-HD MA / DTS:X track with no core of its own.
func addMissingCoresLegacy(final []Pair, donors []*Source) ([]Pair, map[string]bool) {
	final = append([]Pair(nil), final...)
	used := map[string]bool{}
	langs := map[string]bool{}
	haveLossy := map[string]bool{}
	for _, p := range final {
		t := p.T
		if extra(t) {
			continue
		}
		if t.NoCore && (t.Cls == "dtshd_ma" || t.Cls == "dts_x") {
			langs[t.Lang] = true
		} else if !media.Lossless[t.Cls] || ((t.Cls == "dtshd_ma" || t.Cls == "dts_x") && !t.NoCore) {
			haveLossy[t.Lang] = true
		}
	}
	var order []string
	for l := range langs {
		order = append(order, l)
	}
	sort.Strings(order)
	for _, lg := range order {
		if haveLossy[lg] {
			continue
		}
		var bd *Source
		var bt *media.AudioTrack
		pref := func(t *media.AudioTrack) int {
			switch t.Cls {
			case "dts":
				return 3
			case "ddp", "ac3":
				return 2
			}
			return 1
		}
		for _, d := range donors {
			for i := range d.Tracks {
				t := &d.Tracks[i]
				if t.Lang != lg || extra(t) || media.Lossless[t.Cls] || (t.NoCore && t.Cls != "ac3") {
					continue
				}
				if bt == nil || pref(t) > pref(bt) || (pref(t) == pref(bt) && bestKey(t).gt(bestKey(bt))) {
					bd, bt = d, t
				}
			}
		}
		if bt != nil {
			final = append(final, Pair{bd, bt})
			used[bd.ID] = true
		}
	}
	return final, used
}

// LosesUniversal tells whether the plan leaves a language (one that stays in the file) without a track every player can
// read, where the current file had one: replacing a Dolby track by DTS or TrueHD alone would stop the sound on clients that cannot decode them.
func LosesUniversal(current *Source, final []Pair) (string, bool) {
	has, present := map[string]bool{}, map[string]bool{}
	for _, p := range final {
		if extra(p.T) {
			continue
		}
		present[p.T.Lang] = true
		if Universal(p.T.Cls) {
			has[p.T.Lang] = true
		}
	}
	for i := range current.Tracks {
		t := &current.Tracks[i]
		if !extra(t) && Universal(t.Cls) && present[t.Lang] && !has[t.Lang] {
			return t.Lang, true
		}
	}
	return "", false
}

// Never says which kinds of sound are left out completely: uncompressed PCM, ALAC, WavPack and Monkey's Audio are never
// taken from another version, and are removed from a file when another track of the same language stays.
var Never = map[string]bool{"pcm": true, "alac": true, "wavpack": true, "ape": true}

// withoutNever gives a donor without the tracks that are never wanted (the same version when it has none).
func withoutNever(s *Source) *Source {
	clean := true
	for _, t := range s.Tracks {
		if Never[t.Cls] {
			clean = false
		}
	}
	if clean {
		return s
	}
	c := *s
	c.Tracks = nil
	for _, t := range s.Tracks {
		if !Never[t.Cls] {
			c.Tracks = append(c.Tracks, t)
		}
	}
	return &c
}

// lossless families: one track of each, the best one, is kept for a language.
func losslessFamily(cls string) string {
	switch cls {
	case "truehd_atmos", "truehd":
		return "dolby"
	case "dts_x", "dtshd_ma":
		return "dts"
	}
	return ""
}

// ApplyCodecPolicy settles which lossless tracks stay, for each language: the best of the Dolby family (TrueHD Atmos,
// else TrueHD) and the best of the DTS family (DTS:X, else DTS-HD MA); FLAC only when none of those exists; never PCM,
// ALAC, WavPack or Monkey's Audio while another track of the language stays. It returns what is left and the ordinals
// removed from the tracks of base (the video's own release). Commentaries are left alone.
func ApplyCodecPolicy(final []Pair, base *Source) ([]Pair, []int) {
	best := map[[2]string]*media.AudioTrack{} // language, family -> best track
	hasFamily := map[string]bool{}
	for _, p := range final {
		t := p.T
		if extra(t) {
			continue
		}
		if f := losslessFamily(t.Cls); f != "" {
			hasFamily[t.Lang] = true
			k := [2]string{t.Lang, f}
			if b := best[k]; b == nil || bestKey(t).gtClass(bestKey(b)) {
				best[k] = t
			}
		}
	}
	drop := map[*media.AudioTrack]bool{}
	for _, p := range final {
		t := p.T
		if extra(t) {
			continue
		}
		if f := losslessFamily(t.Cls); f != "" && best[[2]string{t.Lang, f}] != t {
			drop[t] = true
		}
		if t.Cls == "flac" && hasFamily[t.Lang] {
			drop[t] = true
		}
		if Never[t.Cls] {
			drop[t] = true
		}
	}
	// a language never loses its last track: what would leave it empty stays
	left := map[string]int{}
	for _, p := range final {
		if !extra(p.T) && !drop[p.T] {
			left[p.T.Lang]++
		}
	}
	var out []Pair
	var dropped []int
	for _, p := range final {
		if drop[p.T] && left[p.T.Lang] > 0 {
			if p.Src == base {
				dropped = append(dropped, p.T.Ordinal)
			}
			continue
		}
		out = append(out, p)
	}
	return out, dropped
}

func lossyCandidate(t *media.AudioTrack) bool {
	_, known := ClassRank[t.Cls]
	return known && !extra(t) && !media.Lossless[t.Cls]
}

// lossyBetter compares two lossy tracks: a surround one before a stereo one, then your quality list (ClassRank: DD+ Atmos,
// DTS-HD HRA, DD+, Opus, DTS, DD, AAC, MP3), then channels and bit rate.
func lossyBetter(a, b *media.AudioTrack) bool {
	return bk{min(a.Channels, 6), ClassRank[a.Cls], a.Channels*10_000_000 + a.Bitrate}.gt(
		bk{min(b.Channels, 6), ClassRank[b.Cls], b.Channels*10_000_000 + b.Bitrate})
}

// needsBackup: many TVs and boxes do not play these, so a Dolby or AAC track goes with them.
func needsBackup(cls string) bool { return cls == "dts" || cls == "dtshd_hra" || cls == "opus" }

// backupBetter compares two backup tracks: surround first, then Dolby before AAC, then quality and bit rate.
func backupBetter(a, b *media.AudioTrack) bool {
	kind := func(t *media.AudioTrack) int {
		if t.Cls == "aac" {
			return 0
		}
		return 1
	}
	if x, y := min(a.Channels, 6), min(b.Channels, 6); x != y {
		return x > y
	}
	if kind(a) != kind(b) {
		return kind(a) > kind(b)
	}
	return lossyBetter(a, b)
}

// KeepBestLossy leaves, for each language, the best lossy track there is among the result, the current file and the
// versions used as donors (and, when that one is a DTS or Opus track, one Dolby or AAC backup unless backup is false).
// A lossless track never replaces it: many players read only the lossy one. A plain DTS track is not counted when a
// DTS-HD MA / DTS:X of the same language already carries it as its core. It returns the new list, the donors it took a
// track from and the ordinals removed from the video's own release (base).
func KeepBestLossy(final []Pair, donors []*Source, current, base *Source, skip map[string]bool, backup bool) ([]Pair, map[string]bool, []int) {
	pool := []*Source{}
	if current != nil && current.Video.Edition == base.Video.Edition {
		pool = append(pool, current) // first: it is already on the disk, nothing to download
	}
	pool = append(pool, donors...)
	wanted := map[string]bool{}
	hasCore := map[string]bool{}
	var langs []string
	for _, p := range final {
		if extra(p.T) {
			continue
		}
		if !wanted[p.T.Lang] {
			wanted[p.T.Lang] = true
			langs = append(langs, p.T.Lang)
		}
		if (p.T.Cls == "dtshd_ma" || p.T.Cls == "dts_x") && !p.T.NoCore {
			hasCore[p.T.Lang] = true
		}
	}
	var all []Pair
	for _, src := range pool {
		for i := range src.Tracks {
			all = append(all, Pair{src, &src.Tracks[i]})
		}
	}
	all = append(all, final...)
	best, spare := map[string]Pair{}, map[string]Pair{}
	for _, p := range all {
		t := p.T
		if !lossyCandidate(t) || !wanted[t.Lang] || skip[t.Cls] || (t.Cls == "dts" && hasCore[t.Lang]) {
			continue
		}
		if b := best[t.Lang]; b.T == nil || lossyBetter(t, b.T) {
			best[t.Lang] = p
		}
		if t.Cls == "ddp_atmos" || t.Cls == "ddp" || t.Cls == "ac3" || t.Cls == "aac" {
			if b := spare[t.Lang]; b.T == nil || backupBetter(t, b.T) {
				spare[t.Lang] = p
			}
		}
	}
	keep := func(lg string) []Pair {
		b := best[lg]
		if b.T == nil {
			return nil
		}
		out := []Pair{b}
		if s := spare[lg]; backup && needsBackup(b.T.Cls) && s.T != nil {
			out = append(out, s)
		}
		return out
	}
	var out []Pair
	var dropped []int
	present := map[*media.AudioTrack]bool{}
	for _, p := range final {
		if lossyCandidate(p.T) {
			kept := keep(p.T.Lang)
			wantedHere := len(kept) == 0
			for _, k := range kept {
				wantedHere = wantedHere || k.T == p.T
			}
			if !wantedHere {
				if p.Src == base {
					dropped = append(dropped, p.T.Ordinal)
				}
				continue
			}
		}
		present[p.T] = true
		out = append(out, p)
	}
	used := map[string]bool{}
	for _, lg := range langs {
		for _, k := range keep(lg) {
			if !present[k.T] {
				present[k.T] = true
				out = append(out, k)
				used[k.Src.ID] = true
			}
		}
	}
	return out, used, dropped
}

// lossyPoints makes a better lossy track worth a download on its own: for each wanted language, the best lossy track
// counts by its place in your list, and surround counts for more than any stereo. The core inside DTS-HD MA / DTS:X is a
// DTS track.
func lossyPoints(p Prefs, orig string, tracks []media.AudioTrack) float64 {
	if p.Audio.NoCodecPolicy {
		return 0
	}
	total := 0
	for _, lg := range p.Audio.Languages {
		if lg == "original" {
			lg = orig
		}
		best := 0
		for i := range tracks {
			t := &tracks[i]
			if t.Lang != lg || extra(t) {
				continue
			}
			rank := 0
			switch {
			case lossyCandidate(t):
				rank = ClassRank[t.Cls]
			case (t.Cls == "dtshd_ma" || t.Cls == "dts_x") && !t.NoCore:
				rank = ClassRank["dts"]
			default:
				continue
			}
			v := 2 * rank
			if t.Channels >= 6 {
				v += 20
			}
			best = max(best, v)
		}
		total += best
	}
	return float64(total)
}

// refused4K: a 4K video is only wanted in HDR, and never in H.264 (or older). A name that does not say HDR is not
// enough to refuse: that file is read first (HDRUnverified, DVUnverified). Its sound can still be borrowed.
func refused4K(s *Source) string {
	v := s.Video
	if v.Res != "2160p" {
		return ""
	}
	if v.Codec == "h264" || v.Codec == "vc1" || v.Codec == "mpeg2video" {
		return "4K in H.264 or an older codec is not wanted"
	}
	if (v.HDR == "" || v.HDR == "sdr") && !v.DV && !v.HDR10Plus && !s.HDRUnverified && !s.DVUnverified {
		return "4K without HDR is not wanted"
	}
	return ""
}

// DropUnwantedLanguages removes from the result the tracks that come from ANOTHER release (the one the video is taken from
// brings all its languages along) when their language is not one you asked for. Tracks of the current file stay, whatever
// their language, and so do tracks with no language. Nothing is dropped when no language is asked for.
func DropUnwantedLanguages(p Prefs, orig string, current *Source, final []Pair) []Pair {
	if !p.Audio.DropOtherLanguages || len(p.Audio.Languages) == 0 {
		return final
	}
	allowed := map[string]bool{"und": true, "": true}
	for _, lg := range p.Audio.Languages {
		if lg == "original" {
			lg = orig
		}
		allowed[lg] = true
	}
	if current != nil {
		for _, t := range current.Tracks {
			allowed[t.Lang] = true
		}
	}
	var out []Pair
	for _, pr := range final {
		if pr.Src == current || allowed[pr.T.Lang] {
			out = append(out, pr)
		}
	}
	return out
}

// supersedes says which plainer classes a richer track already contains: DD+ Atmos is a DD+ track (and a DD one) with the
// objects on top, DTS:X is DTS-HD MA with objects, DTS-HD MA carries the DTS core, TrueHD Atmos is TrueHD.
var supersedes = map[string][]string{
	"ddp_atmos":    {"ddp", "ac3"},
	"dts_x":        {"dtshd_ma", "dts"},
	"dtshd_ma":     {"dts"},
	"truehd_atmos": {"truehd"},
}

// DropSupersededTracks removes, per language, the track a richer one of at least as many channels already contains.
// It returns what is left and the ordinals dropped from the tracks of base (the video's own release).
func DropSupersededTracks(p Prefs, final []Pair, base *Source) ([]Pair, []int) {
	if !p.Audio.DropOtherLanguages {
		return final, nil
	}
	var out []Pair
	var dropped []int
	for _, pr := range final {
		gone := IsCommentary(pr.T) && len(final) > 1 // the directors' commentaries are not wanted (your Tdarr flow removes them too)
		if !gone && !extra(pr.T) {
			for _, o := range final {
				if o.T == pr.T || extra(o.T) || o.T.Lang != pr.T.Lang || o.T.Channels < pr.T.Channels {
					continue
				}
				for _, c := range supersedes[o.T.Cls] { // a class never lists itself
					if c == pr.T.Cls {
						gone = true
					}
				}
			}
		}
		if !gone {
			out = append(out, pr)
		} else if pr.Src == base {
			dropped = append(dropped, pr.T.Ordinal)
		}
	}
	if len(out) == 0 {
		return final, nil
	}
	return out, dropped
}

// WidestPerLanguage gives each language ONE track per kind, with the most channels. Returns the new list, the ids of
// the donors used and the tracks removed.
func WidestPerLanguage(final []Pair, donors []*Source) ([]Pair, map[string]bool, []*media.AudioTrack) {
	final = append([]Pair(nil), final...)
	used := map[string]bool{}
	lossless := func(t *media.AudioTrack) bool { return media.Lossless[t.Cls] }
	langSet := map[string]bool{}
	for _, p := range final {
		langSet[p.T.Lang] = true
	}
	var langs []string
	for l := range langSet {
		langs = append(langs, l)
	}
	sort.Strings(langs)
	for _, lg := range langs {
		for _, lossy := range []bool{true, false} {
			top, have := 0, false
			for _, p := range final {
				t := p.T
				if t.Lang == lg && !extra(t) && lossless(t) != lossy {
					have = true
					if t.Channels > top {
						top = t.Channels
					}
				}
			}
			if !have {
				continue
			}
			var bd *Source
			var bt *media.AudioTrack
			for _, d := range donors {
				for i := range d.Tracks {
					t := &d.Tracks[i]
					if t.Lang == lg && !extra(t) && lossless(t) != lossy && t.Channels > top {
						if bt == nil || bestKey(t).gt(bestKey(bt)) {
							bd, bt = d, t
						}
					}
				}
			}
			if bt != nil {
				final = append(final, Pair{bd, bt})
				used[bd.ID] = true
			}
		}
	}
	order := map[*media.AudioTrack]int{}
	for i, p := range final {
		order[p.T] = i
	}
	sorted := append([]Pair(nil), final...)
	sort.SliceStable(sorted, func(i, j int) bool { return bestKey(sorted[i].T).gt(bestKey(sorted[j].T)) })
	var out []Pair
	var removed []*media.AudioTrack
	seen := map[[2]string]bool{}
	for _, p := range sorted {
		if extra(p.T) {
			out = append(out, p)
			continue
		}
		k := [2]string{p.T.Lang, family(p.T)}
		if seen[k] {
			removed = append(removed, p.T)
			continue
		}
		seen[k] = true
		out = append(out, p)
	}
	sort.SliceStable(out, func(i, j int) bool { return order[out[i].T] < order[out[j].T] })
	still := map[string]bool{}
	for _, p := range out {
		still[p.Src.ID] = true
	}
	keep := map[string]bool{}
	for u := range used {
		if still[u] {
			keep[u] = true
		}
	}
	return out, keep, removed
}

const (
	PoolAbove   = 14
	PoolPerWish = 3
)

// DonorPool are the ids of the versions worth trying as sound donors.
func DonorPool(sources []*Source, current *Source, order []Wish, orig string) map[string]bool {
	keep := map[string]bool{current.ID: true}
	for _, r := range order {
		type sc struct {
			k  bk
			id string
		}
		var scored []sc
		for _, s := range sources {
			var best *bk
			for i := range s.Tracks {
				t := &s.Tracks[i]
				if media.Satisfies(*t, r.req(), orig) {
					k := bk{ClassRank[t.Cls], t.Bitrate, 0}
					if best == nil || k.gt(*best) {
						kk := k
						best = &kk
					}
				}
			}
			if best != nil {
				scored = append(scored, sc{*best, s.ID})
			}
		}
		sort.SliceStable(scored, func(i, j int) bool {
			if scored[i].k != scored[j].k {
				return scored[i].k.gt(scored[j].k)
			}
			return scored[i].id > scored[j].id
		})
		for i, s := range scored {
			if i >= PoolPerWish {
				break
			}
			keep[s.id] = true
		}
	}
	return keep
}

// UnwantedLanguages are the languages found in these tracks that you did not ask for (never "und", never the original
// language when it is wanted). Empty unless the server's "drop other languages" rule is on, and empty when none of the
// tracks is in a wanted language (then nothing would be left worth keeping).
func UnwantedLanguages(p Prefs, orig string, tracks []media.AudioTrack) []string {
	if !p.Audio.DropOtherLanguages || len(p.Audio.Languages) == 0 {
		return nil
	}
	if (orig == "und" || orig == "") && contains(p.Audio.Languages, "original") && p.Audio.AnySound {
		return nil // the original language is wanted but not known: any of these could be it
	}
	allowed := map[string]bool{"und": true, "": true}
	for _, lg := range p.Audio.Languages {
		if lg == "original" {
			lg = orig
		}
		allowed[lg] = true
	}
	var out []string
	wanted := false
	for _, t := range tracks {
		switch {
		case allowed[t.Lang] && t.Lang != "" && t.Lang != "und":
			wanted = true
		case !allowed[t.Lang] && !contains(out, t.Lang):
			out = append(out, t.Lang)
		}
	}
	if !wanted {
		return nil
	}
	return out
}

// narrower is true when a language of the file has a lossless track with more channels than any the result keeps.
func narrower(current, result []media.AudioTrack) bool {
	widest := func(tracks []media.AudioTrack) map[string]int {
		m := map[string]int{}
		for i := range tracks {
			if t := &tracks[i]; media.Lossless[t.Cls] && !Never[t.Cls] && !extra(t) {
				m[t.Lang] = max(m[t.Lang], t.Channels)
			}
		}
		return m
	}
	have := widest(result)
	for lg, n := range widest(current) {
		if ch, ok := have[lg]; ok && ch < n {
			return true
		}
	}
	return false
}

// ImplicitKeeps are the languages the current file has and that were not asked to be removed.
func ImplicitKeeps(p Prefs, orig string, current *Source) []Wish {
	rml := map[string]bool{}
	for _, l := range p.Audio.RemoveLanguages {
		rml[l] = true
	}
	for _, l := range UnwantedLanguages(p, orig, current.Tracks) {
		rml[l] = true
	}
	keepOrig := p.keepOriginal()
	var langs []string
	for _, t := range current.Tracks {
		if t.Lang == "und" || t.Lang == "" || contains(langs, t.Lang) {
			continue
		}
		if rml[t.Lang] && !(keepOrig && t.Lang == orig) {
			continue
		}
		langs = append(langs, t.Lang)
	}
	out := make([]Wish, len(langs))
	for i, l := range langs {
		out[i] = Wish{l, "any", "required"}
	}
	return out
}

const gbytes = 1 << 30

// EstSizeGB estimates the size of the combined file.
func EstSizeGB(V *Source, final []Pair, duration float64) float64 {
	size := V.SizeGB
	if size == 0 {
		return 0
	}
	if duration != 0 {
		gb := func(t *media.AudioTrack) float64 {
			br := t.Bitrate
			if br == 0 {
				br = media.GuessBps(t.Cls)
			}
			return float64(br) * duration / 8 / gbytes
		}
		add, sub := 0.0, 0.0
		for _, p := range final {
			add += gb(p.T)
		}
		for i := range V.Tracks {
			sub += gb(&V.Tracks[i])
		}
		size += add - sub
	}
	return math.Max(size, 0)
}

// pickFor is the best audio track among the donors for one requirement.
func pickFor(r Wish, donors []*Source, orig string, filmOnly bool) (*Source, *media.AudioTrack) {
	type key struct{ a, b, c, d int }
	var best *key
	var bd *Source
	var bt *media.AudioTrack
	for _, d := range donors {
		for i := range d.Tracks {
			t := &d.Tracks[i]
			if !(filmOnly && extra(t)) && media.Satisfies(*t, r.req(), orig) {
				c := 0
				if t.Confirmed {
					c = 1
				}
				k := key{ClassRank[t.Cls], t.Bitrate, t.Channels, c}
				if best == nil || k.a > best.a || (k.a == best.a && (k.b > best.b || (k.b == best.b && (k.c > best.c || (k.c == best.c && k.d > best.d))))) {
					kk := k
					best, bd, bt = &kk, d, t
				}
			}
		}
	}
	return bd, bt
}

// ---------- the result

// Donor is a version that lends some of its tracks.
type Donor struct {
	Source string `json:"source"`
	Tracks []int  `json:"tracks"`
}

// OrderItem is one track of the final order.
type OrderItem struct {
	Src     string `json:"src"`
	Ordinal int    `json:"ordinal"`
}

// FinalAudio is a short description of a track of the result.
type FinalAudio struct {
	Cls      string `json:"cls"`
	Channels int    `json:"channels"`
	Bitrate  int    `json:"bitrate"`
	Lang     string `json:"lang"`
}

// Combo is one usable combination, and the chosen plan when it wins.
type Combo struct {
	VideoSource    string       `json:"video_source"`
	ScoreNew       float64      `json:"score_new"`
	ScoreCur       float64      `json:"score_cur"`
	Edition        string       `json:"edition"`
	BaseTitle      string       `json:"base_title"`
	FELBaked       bool         `json:"fel_baked,omitempty"`
	EstSizeGB      float64      `json:"est_size_gb"`
	SizeCapGB      *float64     `json:"size_cap_gb"`
	FinalAudio     []FinalAudio `json:"final_audio"`
	Donors         []Donor      `json:"donors"`
	Order          []OrderItem  `json:"order"`
	Drop           []int        `json:"drop"`
	Downloads      int          `json:"downloads"`
	KeepBase       []int        `json:"keep_base_tracks"`
	ArrScore       *int         `json:"arr_score,omitempty"`
	ArrScoreCur    *int         `json:"arr_score_cur,omitempty"`
	hasArr         bool
	v              *Source
	tracks         []Pair
	switchEd, pref bool
	isKeep         bool
	vfq            bool    // it has the Québec voices
	toFetch        float64 // GB still to download
}

// Scorer predicts the Radarr/Sonarr score of a combined file: scorer(source, tracks) -> (score or nil, title).
type Scorer func(src *Source, tracks []media.AudioTrack) (*int, string)

// Options are the extra arguments of Plan.
type Options struct {
	Scorer    Scorer
	ArrWeight float64
	MinScore  *int
	NoLower   bool
	SizeCaps  map[string]float64 // resolution -> reference (Remux) size in GB: the whole file (reference rules of the tests)
	// VideoCaps: resolution -> VIDEO bit rate of the Remux, in kb/s. A version whose video goes over your share of it is not
	// taken for its picture. Sound tracks never count, and your own video is never refused.
	VideoCaps map[string]int
	// NoRemux refuses an untouched Remux video from another release (the user wants a compressed video); the video of the
	// current file is always allowed.
	NoRemux bool
	// SoundOK: only the picture of the current file is bad (CurrentBad); its sound may still be used.
	SoundOK bool
	// CurrentBad: the current file is damaged. It lends nothing and any version of the same rank is an improvement; the
	// rules on resolution, codec and HDR still hold.
	CurrentBad bool
	// Lightest: between two results with the same picture and the same kinds of sound, the one with less to download.
	Lightest bool
	Trace    *[]string
}

var remuxName = regexp.MustCompile(`(?i)\bremux\b`)

// discName is an untouched disc copy that does not say "remux" in its name.
var discName = regexp.MustCompile(`(?i)\b(bd[ .-]?remux|complete[ .](u?hd[ .])?blu-?ray|blu-?ray[ .](avc|vc-?1|mpeg-?2)|uhd[ .]blu-?ray[ .](hevc|h[ .]?265)|full[ .]blu-?ray|\bbdmv\b|\biso\b)\b`)

// encodedName is the sign of a re-compressed video (x264/x265, scene "H265-GROUP", AV1): such a release is not a disc copy
// even when its name also says "UHD BluRay HEVC".
var encodedName = regexp.MustCompile(`(?i)\b(x26[45]|h[ .]?26[45]-|av1|svt|encode)`)

// IsDiscName is true for a name that announces a full copy of a disc (folders of a disc, not a film in one file).
func IsDiscName(title string) bool {
	t := strings.ReplaceAll(title, "_", ".")
	return IsFullDisc(title) || (discName.MatchString(t) && !encodedName.MatchString(t) && !remuxName.MatchString(t))
}

// IsFullDisc: the name says that the whole disc is there ("COMPLETE BLURAY", BDMV, BD50).
func IsFullDisc(title string) bool { return fullDisc.MatchString(strings.ReplaceAll(title, "_", ".")) }

var fullDisc = regexp.MustCompile(`(?i)\bcomplete[ .](multi[ .])?(u?hd[ .])?blu-?ray\b|\bbdmv\b|\bbd(25|50|66|100)\b`)

// IsUntouchedDisc is true for a video that is a Remux or a raw disc copy: by its name, or by a bit rate no encode reaches
// (over 22 Mb/s in 1080p, over 45 Mb/s in 2160p, over 12 Mb/s in 720p).
func IsUntouchedDisc(title string, v Vid) bool {
	t := strings.ReplaceAll(title, "_", ".")
	if remuxName.MatchString(t) || (discName.MatchString(t) && !encodedName.MatchString(t)) {
		return true
	}
	limit := map[string]int{"720p": 12000, "1080p": 22000, "2160p": 45000}[v.Res]
	return limit > 0 && v.KBPS > limit
}

type poolEntry struct {
	v    string
	arr  *int
	menu float64
	keep bool
	text string
}

type info struct {
	vreason map[string]string
	okV     map[string]bool
	pool    []poolEntry
	curArr  *int
	nFound  int
	nLow    int
	nDupes  int
}

// Plan is the planner: among every combination of one video source + audio from any source, return the best one that
// beats the current file (or nil and the reason).
func Plan(p Prefs, orig string, current *Source, candidates []*Source, o Options) (*Combo, string) {
	in := &info{vreason: map[string]string{}, okV: map[string]bool{}}
	nAll := len(candidates)
	candidates = Dedupe(candidates)
	in.nDupes = nAll - len(candidates)
	floor := resRank[current.Video.Res]
	if floor > 3 {
		floor = 3
	}
	var kept []*Source
	for _, c := range candidates {
		if resRank[c.Video.Res] < floor && !p.Video.VideoFirst { // video first: a low resolution version can still give its sound
			in.nLow++
		} else {
			kept = append(kept, c)
		}
	}
	candidates = kept
	best, why := plan(p, orig, current, candidates, o, in)
	if o.Trace != nil {
		*o.Trace = append(*o.Trace, explain(current, candidates, in, best, why)...)
	}
	return best, why
}

// noneIfEmpty prints a missing value the way Python prints None.
func noneIfEmpty(s string) string {
	if s == "" {
		return "None"
	}
	return s
}

func cfScore(c *Source) int {
	if c.CFScore == nil {
		return 0
	}
	return *c.CFScore
}

func explain(current *Source, candidates []*Source, in *info, best *Combo, why string) []string {
	var out []string
	cv := current.Video
	codec := strings.ToUpper(cv.Codec)
	if cv.Codec == "" {
		codec = "?"
	}
	line := "Your file: " + codec + " " + noneIfEmpty(cv.Res) + " " + noneIfEmpty(cv.HDR)
	if in.curArr != nil {
		line += fmt.Sprintf(", Radarr/Sonarr score %d", *in.curArr)
	}
	out = append(out, line)
	out = append(out, fmt.Sprintf("%d online versions considered; %d usable combinations "+
		"(a version alone, or its video with sound borrowed from other versions of the same cut)", len(candidates), in.nFound))
	if in.curArr != nil {
		var better []*Source
		for _, c := range candidates {
			if cfScore(c) > *in.curArr {
				better = append(better, c)
			}
		}
		sort.SliceStable(better, func(i, j int) bool { return cfScore(better[i]) > cfScore(better[j]) })
		seenT := map[string]bool{}
		n := 0
		for _, c := range better {
			if seenT[c.Title] {
				continue
			}
			seenT[c.Title] = true
			n++
			if n > 6 {
				break
			}
			var r string
			_, bad := in.vreason[c.ID]
			switch {
			case bad && !in.okV[c.ID]:
				r = in.vreason[c.ID]
			case in.okV[c.ID]:
				var mx *int
				for _, pe := range in.pool {
					if pe.v == c.ID && pe.arr != nil && (mx == nil || *pe.arr > *mx) {
						v := *pe.arr
						mx = &v
					}
				}
				if mx != nil {
					r = "as the whole file it would be rated " + strconv.Itoa(*mx) + " once renamed to describe its content"
				} else {
					r = "usable, but a combination ranked higher by your menu was preferred"
				}
			default:
				r = "not usable"
			}
			out = append(out, fmt.Sprintf("Rated %d by Radarr/Sonarr (yours: %d): %s -> %s", cfScore(c), *in.curArr, trunc(c.Title, 70), r))
		}
		if len(better) == 0 {
			out = append(out, fmt.Sprintf("No online version is rated higher than yours (%d) by Radarr/Sonarr", *in.curArr))
		}
	}
	var bp *poolEntry
	for i := range in.pool {
		pe := &in.pool[i]
		if pe.keep && pe.arr != nil && (bp == nil || pe.menu > bp.menu) {
			bp = pe
		}
	}
	if bp != nil {
		cur := "None"
		verdict := "not lower"
		if in.curArr != nil {
			cur = strconv.Itoa(*in.curArr)
			if *bp.arr < *in.curArr {
				verdict = "LOWER, so refused by the rule \"never lower the Radarr/Sonarr score\""
			}
		}
		out = append(out, fmt.Sprintf("Keeping your video and adding the best sound found: rated %d by Radarr/Sonarr "+
			"(your file: %s) -> %s", *bp.arr, cur, verdict))
	}
	var blocked []*Source
	for _, c := range candidates {
		if len(c.VideoBlocked) > 0 {
			blocked = append(blocked, c)
		}
	}
	if len(blocked) > 0 {
		out = append(out, fmt.Sprintf("%d versions refused as VIDEO (penalised by your profile, or a fake 4K); their sound can still be used:", len(blocked)))
		for i, c := range blocked {
			if i >= 5 {
				break
			}
			out = append(out, "   "+trunc(c.Title, 70)+" -> "+trunc(strings.Join(c.VideoBlocked, "; "), 110))
		}
	}
	if in.nLow > 0 {
		out = append(out, fmt.Sprintf("%d versions below 1080p (or of unknown resolution) were left out: they rank under 2160p/1080p anyway", in.nLow))
	}
	if in.nDupes > 0 {
		out = append(out, fmt.Sprintf("%d copies of the same release (found through several indexers) counted once", in.nDupes))
	}
	var top []poolEntry
	for _, pe := range in.pool {
		if pe.arr != nil {
			top = append(top, pe)
		}
	}
	sort.SliceStable(top, func(i, j int) bool { return *top[i].arr > *top[j].arr })
	if len(top) > 5 {
		top = top[:5]
	}
	if len(top) > 0 {
		out = append(out, "Best predicted Radarr/Sonarr scores of the combined files:")
		for _, pe := range top {
			out = append(out, fmt.Sprintf("   %d  (menu score %s): %s", *pe.arr, pyRepr(pe.menu), pe.text))
		}
	}
	if best != nil {
		out = append(out, "DECISION: take the version "+trunc(best.BaseTitle, 60))
	} else {
		out = append(out, "DECISION: "+why)
	}
	return out
}

func plan(p Prefs, orig string, current *Source, candidates []*Source, o Options, in *info) (*Combo, string) {
	strict := p.Fallback == "keep_current" || p.Fallback == ""
	all := append([]*Source{current}, candidates...)
	for _, s := range all {
		if s.Video.Edition == "" {
			s.Video.Edition = media.EditionOf(s.Title)
		}
	}
	curEd := current.Video.Edition
	reqs := Wishes(p)
	reqs = append(reqs, plainWishes(p, orig)...)
	_, curScore, _ := Score(p, orig, current.Video, current.Tracks, false)
	curScore += lossyPoints(p, orig, current.Tracks) + languagePoints(p, orig, current.Tracks)
	if strict {
		if ok, _, _ := Score(p, orig, current.Video, current.Tracks, true); !ok {
			strict = false
		}
	}
	keeps := ImplicitKeeps(p, orig, current)
	allReqs := append(append([]Wish(nil), reqs...), keeps...)
	satisfiedBy := func(tracks []media.AudioTrack, r Wish) bool {
		for _, t := range tracks {
			if media.Satisfies(t, r.req(), orig) {
				return true
			}
		}
		return false
	}
	// a commentary or an audio description is not the film's sound in that language
	realSat := func(tracks []media.AudioTrack, r Wish) bool {
		for i := range tracks {
			if !extra(&tracks[i]) && media.Satisfies(tracks[i], r.req(), orig) {
				return true
			}
		}
		return false
	}
	var curSat []Wish
	for _, r := range allReqs {
		if satisfiedBy(current.Tracks, r) {
			curSat = append(curSat, r)
		}
	}
	sources := all
	byID := map[string]*Source{}
	for _, s := range sources {
		byID[s.ID] = s
	}
	var found []*Combo
	order := append([]Wish(nil), reqs...)
	sort.SliceStable(order, func(i, j int) bool { return -weightOr(order[i].Level, 5) < -weightOr(order[j].Level, 5) })
	order = append(order, keeps...)
	var pool map[string]bool
	if len(sources) > PoolAbove {
		pool = DonorPool(sources, current, order, orig)
		if p.Audio.PreferVFQ {
			addVFQ(pool, sources)
		}
	}
	rm := map[string]bool{}
	for _, c := range p.Audio.RemoveCodecs {
		rm[c] = true
	}
	rml := map[string]bool{}
	for _, c := range p.Audio.RemoveLanguages {
		rml[c] = true
	}
	rmlBase := rml
	quebec := newQuebec(p)
	curVFQ := quebec.in(current.Tracks) && (!o.CurrentBad || o.SoundOK)
	for _, V := range sources {
		if V == current && o.CurrentBad {
			continue
		}
		rml = rmlBase
		if ul := UnwantedLanguages(p, orig, V.Tracks); len(ul) > 0 { // the languages you did not ask for go too, whoever holds them
			rml = map[string]bool{}
			for k := range rmlBase {
				rml[k] = true
			}
			for _, l := range ul {
				rml[l] = true
			}
		}
		if V != current && o.CurrentBad && !p.Audio.NoCodecPolicy {
			if resRank[V.Video.Res] < badFloor(current.Video.Res) {
				in.vreason[V.ID] = "too low a resolution to replace the damaged file"
				continue
			}
		} else if V != current && !p.Audio.NoCodecPolicy && losesHDR(current.Video, V) {
			in.vreason[V.ID] = "would lose the HDR or the Dolby Vision of your file"
			continue
		} else if V != current && !noDowngrade(p, current.Video, V.Video) {
			in.vreason[V.ID] = "would downgrade your video (codec, resolution or HDR below what you have)"
			continue
		}
		if V != current && !p.Audio.NoCodecPolicy && !o.CurrentBad && lowerBitrate(p, current, V) {
			in.vreason[V.ID] = "would downgrade your video (same codec, resolution and HDR, but a clearly lower bit rate)"
			continue
		}
		if ref, ok := o.VideoCaps[V.Video.Res]; ok && ref > 0 && V != current {
			limit := float64(ref) * CapPercent(p.Video.RemuxCap, V.Video) / 100
			rate, allowed := V.Video.KBPS, limit
			if rate == 0 { // not measured yet: the estimate gets some room, the real file is checked after the download
				rate, allowed = V.EstKBPS, limit*1.15
			}
			if float64(rate) > allowed {
				in.vreason[V.ID] = fmt.Sprintf("video bit rate over your limit (%s Mb/s, limit %s Mb/s of video)", f1(float64(rate)/1000), f1(limit/1000))
				continue
			}
		}
		if V != current && !p.Audio.NoCodecPolicy {
			if why := refused4K(V); why != "" {
				in.vreason[V.ID] = why
				continue
			}
		}
		// Dolby Vision profile 7 (disc format) is never taken as a picture: TVs cannot read it. Its audio still can be.
		if V != current && V.Video.DVProfile == 7 {
			in.vreason[V.ID] = "video refused: Dolby Vision profile 7, which TVs cannot read (its audio can still be used)"
			continue
		}
		if V != current && len(V.VideoBlocked) > 0 {
			in.vreason[V.ID] = "video refused: " + trunc(strings.Join(V.VideoBlocked, "; "), 170)
			continue
		}
		var others []*Source
		for _, s := range sources {
			if s != V && !(s == current && o.CurrentBad && !o.SoundOK) && s.Video.Edition == V.Video.Edition && (pool == nil || pool[s.ID]) {
				if p.Audio.NoCodecPolicy || s == current { // the file's own tracks are handled by ApplyCodecPolicy
					others = append(others, s)
				} else {
					others = append(others, withoutNever(s))
				}
			}
		}
		donorSets := [][]*Source{nil}
		for _, a := range others {
			donorSets = append(donorSets, []*Source{a})
		}
		for i := 0; i < len(others); i++ {
			for j := i + 1; j < len(others); j++ {
				donorSets = append(donorSets, []*Source{others[i], others[j]})
			}
		}
		for _, donors := range donorSets {
			var final []Pair
			var dropped []int
			// one of these versions has the Québec voices: the other French ones are left out
			mine := V != current && curVFQ && curEd == V.Video.Edition // your file can always lend its own
			vfq := (len(donors) > 0 || V != current) && (mine || quebec.among(V, donors))
			if vfq {
				donors = quebec.only(donors)
			}
			for i := range V.Tracks {
				if vfq && otherFrenchVoice(&V.Tracks[i]) {
					dropped = append(dropped, V.Tracks[i].Ordinal)
					continue
				}
				final = append(final, Pair{V, &V.Tracks[i]})
			}
			used := map[string]bool{}
			if fr := (Wish{"fra", "any", ""}); vfq && !quebec.in(V.Tracks) {
				from := donors
				if mine {
					from = append([]*Source{quebec.view(current)}, donors...)
				}
				if d, t := pickFor(fr, from, orig, true); t != nil {
					final = append(final, Pair{d, t})
					used[d.ID] = true
				}
			}
			for _, r := range order {
				have := false
				for _, pr := range final {
					if !(!p.Audio.NoCodecPolicy && extra(pr.T)) && media.Satisfies(*pr.T, r.req(), orig) {
						have = true
						break
					}
				}
				if have {
					continue
				}
				if d, t := pickFor(r, donors, orig, !p.Audio.NoCodecPolicy); t != nil {
					final = append(final, Pair{d, t})
					used[d.ID] = true
				}
			}
			if o.Scorer != nil && o.ArrWeight != 0 {
				langSet := map[string]bool{}
				for _, pr := range final {
					if pr.T.Lang != "und" {
						langSet[pr.T.Lang] = true
					}
				}
				var langs []string
				for l := range langSet {
					langs = append(langs, l)
				}
				sort.Strings(langs)
				for _, lg := range langs {
					have := 0
					first := true
					for _, pr := range final {
						if pr.T.Lang == lg {
							if r := ClassRank[pr.T.Cls]; first || r > have {
								have, first = r, false
							}
						}
					}
					var pd *Source
					var pt *media.AudioTrack
					var pk [2]int
					for _, d := range donors {
						for i := range d.Tracks {
							t := &d.Tracks[i]
							k := [2]int{ClassRank[t.Cls], t.Bitrate}
							if t.Lang == lg && k[0] > have && (pt == nil || k[0] > pk[0] || (k[0] == pk[0] && k[1] > pk[1])) {
								pd, pt, pk = d, t, k
							}
						}
					}
					if pt != nil {
						final = append(final, Pair{pd, pt})
						used[pd.ID] = true
					}
				}
			}
			final, more, _ := WidestPerLanguage(final, donors)
			for u := range more {
				used[u] = true
			}
			var cores map[string]bool
			if p.Audio.NoUniversalFallback {
				final, cores = addMissingCoresLegacy(final, donors)
			} else {
				final, cores = AddMissingCores(final, donors)
			}
			for u := range cores {
				used[u] = true
			}
			final = DropUnwantedLanguages(p, orig, current, final)
			if !p.Audio.NoCodecPolicy && (len(donors) > 0 || V != current) { // a file is tidied only when it changes anyway
				var gone []int
				final, gone = ApplyCodecPolicy(final, V)
				dropped = append(dropped, gone...)
				still := map[string]bool{} // a version that no longer lends any track is not needed
				for _, pr := range final {
					still[pr.Src.ID] = true
				}
				for u := range used {
					if !still[u] {
						delete(used, u)
					}
				}
			}
			if !p.Audio.NoCodecPolicy && (len(donors) > 0 || V != current) {
				var more map[string]bool
				var gone []int
				lender := current
				if o.CurrentBad && !o.SoundOK { // the damaged file lends nothing
					lender = nil
				} else if vfq && V == current { // its tracks are already in the list
					lender = nil
				} else if vfq {
					lender = quebec.view(current)
				}
				final, more, gone = KeepBestLossy(final, donors, lender, V, rm, !p.Audio.NoUniversalFallback)
				dropped = append(dropped, gone...)
				still := map[string]bool{}
				for _, pr := range final {
					still[pr.Src.ID] = true
				}
				for u := range more {
					used[u] = true
				}
				for u := range used {
					if !still[u] {
						delete(used, u)
					}
				}
			}
			if len(donors) > 0 && len(used) == 0 {
				continue
			}
			var droppedL int
			if len(rm) > 0 {
				var keep []Pair
				for _, pr := range final {
					t := pr.T
					othersSame := false
					for _, x := range final {
						if x.T != t && x.T.Lang == t.Lang && !rm[x.T.Cls] && !rm[x.T.Codec] {
							othersSame = true
						}
					}
					if pr.Src == V && (rm[t.Cls] || rm[t.Codec]) && othersSame {
						dropped = append(dropped, t.Ordinal)
					} else {
						keep = append(keep, pr)
					}
				}
				final = keep
			}
			if len(rml) > 0 {
				keepOrig := p.keepOriginal()
				var keep []Pair
				for _, pr := range final {
					protected := keepOrig && pr.T.Lang == orig
					if pr.Src == V && rml[pr.T.Lang] && !protected && len(final)-droppedL > 1 {
						dropped = append(dropped, pr.T.Ordinal)
						droppedL++
					} else {
						keep = append(keep, pr)
					}
				}
				final = keep
			}
			{
				var gone []int
				final, gone = DropSupersededTracks(p, final, V)
				dropped = append(dropped, gone...)
			}
			tracks := make([]media.AudioTrack, len(final))
			for i, pr := range final {
				tracks[i] = *pr.T
			}
			est := EstSizeGB(V, final, current.Duration)
			if o.NoRemux && V != current && IsUntouchedDisc(V.Title, V.Video) {
				if _, has := in.vreason[V.ID]; !has {
					in.vreason[V.ID] = "is an untouched Remux video (you want a compressed one)"
				}
				continue
			}
			var capGB *float64
			if ref, ok := o.SizeCaps[V.Video.Res]; ok {
				c := ref * CapPercent(p.Video.RemuxCap, V.Video) / 100
				capGB = &c
			}
			own := V == current && !p.Audio.NoCodecPolicy // your own video is kept: added sound may pass the cap
			if capGB != nil && est > *capGB && !own && (len(donors) > 0 || len(dropped) > 0 || V != current) {
				if _, has := in.vreason[V.ID]; !has {
					in.vreason[V.ID] = fmt.Sprintf("too big for your size cap (%s GB > %s GB)", f1(est), f1(*capGB))
				}
				continue
			}
			valid, sc, why := Score(p, orig, V.Video, tracks, strict)
			if !valid {
				if _, has := in.vreason[V.ID]; !has {
					in.vreason[V.ID] = "does not meet your required criteria: " + trunc(strings.Join(why, "; "), 120)
				}
				continue
			}
			if lg, bad := LosesUniversal(current, final); bad && !p.Audio.NoUniversalFallback {
				if _, has := in.vreason[V.ID]; !has {
					in.vreason[V.ID] = "would leave the " + lg + " sound with only DTS or TrueHD (no Dolby track that every player reads)"
				}
				continue
			}
			lost := false
			curTracks, isVFQ := current.Tracks, quebec.in(tracks)
			if isVFQ { // the Québec voices take the place of the other French ones, whatever their quality
				curTracks = quebec.view(current).Tracks
			}
			for _, r := range curSat {
				if isVFQ && !satisfiedBy(curTracks, r) { // only the French track that leaves gave it
					continue
				}
				if !o.CurrentBad && (!satisfiedBy(tracks, r) || !p.Audio.NoCodecPolicy && realSat(current.Tracks, r) && !realSat(tracks, r)) {
					lost = true
					break
				}
			}
			if o.CurrentBad && !p.Audio.NoCodecPolicy { // a damaged file is replaced, but not at the price of a language
				for _, r := range keeps {
					if realSat(current.Tracks, r) && !realSat(tracks, r) {
						lost = true
						in.vreason[V.ID] = "would lose a language of the damaged file"
						break
					}
				}
			}
			// fewer channels in lossless is a loss too (7.1 must not become 5.1)
			if !p.Audio.NoCodecPolicy && !o.CurrentBad && V.Video.Edition == curEd && narrower(curTracks, tracks) {
				lost = true
			}
			if curVFQ && !isVFQ {
				lost = true
				if _, has := in.vreason[V.ID]; !has {
					in.vreason[V.ID] = "would lose the Québec French voices (VFQ) of your file"
				}
			}
			if lost {
				if _, has := in.vreason[V.ID]; !has {
					in.vreason[V.ID] = "would lose something your file already has"
				}
				continue
			}
			ids := map[string]bool{V.ID: true}
			for u := range used {
				ids[u] = true
			}
			delete(ids, current.ID)
			var idl []string
			for i := range ids {
				idl = append(idl, i)
			}
			sort.Strings(idl)
			sc += lossyPoints(p, orig, tracks) + languagePoints(p, orig, tracks)
			toFetch := 0.0
			for _, i := range idl {
				sc -= DownloadPenalty + byID[i].Penalty
				if !byID[i].Here {
					toFetch += byID[i].SizeGB
				}
			}
			in.okV[V.ID] = true
			in.nFound++
			edOrder := p.Video.EditionOrder
			c := &Combo{VideoSource: V.ID, ScoreNew: round2(sc), ScoreCur: round2(curScore), Edition: V.Video.Edition,
				BaseTitle: V.Title, FELBaked: V.Video.FELBaked, EstSizeGB: roundHalf1(est), Downloads: len(idl), v: V, tracks: final, toFetch: toFetch,
				switchEd: V.Video.Edition != curEd,
				pref:     len(edOrder) > 0 && Rank(edOrder, V.Video.Edition) < Rank(edOrder, curEd),
				isKeep:   V == current, vfq: isVFQ}
			if capGB != nil {
				v := roundHalf1(*capGB)
				c.SizeCapGB = &v
			}
			for _, pr := range final {
				c.FinalAudio = append(c.FinalAudio, FinalAudio{pr.T.Cls, pr.T.Channels, pr.T.Bitrate, pr.T.Lang})
			}
			c.Donors = []Donor{}
			for _, s := range sources {
				if used[s.ID] && s != V {
					d := Donor{Source: s.ID, Tracks: []int{}}
					for _, pr := range final {
						if pr.Src.ID == s.ID && pr.Src != V {
							d.Tracks = append(d.Tracks, pr.T.Ordinal)
						}
					}
					c.Donors = append(c.Donors, d)
				}
			}
			if len(p.Audio.Languages) > 0 {
				c.Order = []OrderItem{}
				for _, pr := range OrderTracks(p, orig, final) {
					c.Order = append(c.Order, OrderItem{pr.Src.ID, pr.T.Ordinal})
				}
			}
			c.Drop = append([]int{}, dropped...)
			c.KeepBase = []int{}
			for _, pr := range final {
				if pr.Src == V {
					c.KeepBase = append(c.KeepBase, pr.T.Ordinal)
				}
			}
			found = append(found, c)
		}
	}
	if len(found) == 0 {
		w := "no combination satisfies your required criteria"
		if len(o.SizeCaps) > 0 {
			w += " and stays under your Remux size cap"
		}
		return nil, w
	}
	scoring := o.Scorer != nil && o.ArrWeight != 0
	var f2 []*Combo
	for _, f := range found {
		if !f.switchEd || f.pref || scoring {
			f2 = append(f2, f)
		}
	}
	found = f2
	if len(found) == 0 {
		return nil, "no combination of the same cut of the film satisfies your criteria"
	}
	curTotal, poolC := curScore, found
	if scoring {
		curArr, _ := o.Scorer(current, current.Tracks)
		in.curArr = curArr
		poolC = append([]*Combo(nil), found...)
		type sigT = string
		sig := func(f *Combo) sigT {
			var sb strings.Builder
			sb.WriteString(f.v.ID + "|")
			for _, pr := range f.tracks {
				fmt.Fprintf(&sb, "%s,%d,%d;", pr.T.Cls, pr.T.Channels, pr.T.Bitrate)
			}
			return sb.String()
		}
		todo := map[sigT]*Combo{}
		var keys []sigT
		for _, f := range poolC {
			k := sig(f)
			if _, ok := todo[k]; !ok {
				todo[k] = f
				keys = append(keys, k)
			}
		}
		memo := map[sigT]*int{}
		var mu sync.Mutex
		var wg sync.WaitGroup
		sem := make(chan struct{}, 8)
		for _, k := range keys {
			wg.Add(1)
			sem <- struct{}{}
			go func(k sigT, f *Combo) {
				defer wg.Done()
				defer func() { <-sem }()
				ts := make([]media.AudioTrack, len(f.tracks))
				for i, pr := range f.tracks {
					ts[i] = *pr.T
				}
				r, _ := o.Scorer(f.v, ts)
				mu.Lock()
				memo[k] = r
				mu.Unlock()
			}(k, todo[k])
		}
		wg.Wait()
		for _, f := range poolC {
			f.hasArr = true
			f.ArrScoreCur = curArr
			f.ArrScore = memo[sig(f)]
			text := trunc(f.BaseTitle, 60)
			if len(f.Donors) > 0 {
				text += fmt.Sprintf(" + sound from %d other version(s)", len(f.Donors))
			}
			in.pool = append(in.pool, poolEntry{v: f.v.ID, arr: f.ArrScore, menu: f.ScoreNew, keep: f.isKeep, text: text})
		}
		if curArr != nil {
			curTotal += o.ArrWeight * float64(*curArr) / 100
			for _, f := range poolC {
				if f.ArrScore != nil {
					f.ScoreNew = round2(f.ScoreNew + o.ArrWeight*float64(*f.ArrScore)/100)
				}
			}
		}
		var np []*Combo
		for _, f := range poolC {
			if !f.switchEd || f.pref || (f.ArrScore != nil && curArr != nil && *f.ArrScore > *curArr) {
				np = append(np, f)
			}
		}
		poolC = np
		if len(poolC) == 0 {
			return nil, "another cut of the film would not be rated higher than your current one"
		}
		if o.NoLower && curArr != nil && !o.CurrentBad {
			var ok []*Combo
			for _, f := range poolC {
				if f.ArrScore == nil || *f.ArrScore >= *curArr || (f.v == current && len(f.Donors) > 0) {
					ok = append(ok, f)
				}
			}
			if len(ok) == 0 {
				return nil, fmt.Sprintf("every combination would be rated lower than your current file (%d) by Radarr/Sonarr", *curArr)
			}
			poolC = ok
		}
		if o.MinScore != nil {
			var ok []*Combo
			for _, f := range poolC {
				if f.ArrScore == nil || *f.ArrScore >= *o.MinScore {
					ok = append(ok, f)
				}
			}
			if len(ok) == 0 {
				return nil, fmt.Sprintf("no combination would reach the minimum score of your Radarr/Sonarr profile (%d)", *o.MinScore)
			}
			poolC = ok
		}
	}
	best := poolC[0]
	for _, f := range poolC[1:] {
		if o.Lightest && f.vfq == best.vfq && f.v == best.v && math.Abs(f.ScoreNew-best.ScoreNew) < 0.25 && sameSound(f.tracks, best.tracks) {
			if f.toFetch < 0.95*best.toFetch { // the same result with less to download
				best = f
			}
			continue
		}
		if p.Video.VideoFirst {
			c := compareSources(p, f.v, best.v)
			if c == 0 && f.vfq != best.vfq {
				c = 1
				if best.vfq {
					c = -1
				}
			}
			if c > 0 || (c == 0 && f.ScoreNew > best.ScoreNew) {
				best = f
			}
		} else if f.vfq != best.vfq {
			if f.vfq {
				best = f
			}
		} else if f.ScoreNew > best.ScoreNew || (f.ScoreNew == best.ScoreNew && !IsUntouchedDisc(best.v.Title, best.v.Video) && dvRank(f.v.Video) > dvRank(best.v.Video)) {
			best = f
		}
	}
	best.ScoreCur = round2(curTotal)
	// taking out the languages you did not ask for is worth doing on its own, with the same score
	cleanup := best.isKeep && len(best.Donors) == 0 && len(best.Drop) > 0 && len(UnwantedLanguages(p, orig, current.Tracks)) > 0
	// video first: a clearly better video is worth taking whatever happens to the score of the sound
	better := p.Video.VideoFirst && best.v != current && compareSources(p, best.v, current) > 0
	// so are the Québec voices instead of other French ones
	better = better || best.vfq && !curVFQ
	if best.ScoreNew < curTotal+MinGain && !cleanup && !better && !o.CurrentBad {
		return nil, fmt.Sprintf("no improvement (best possible %s vs current %s)", pyRepr(best.ScoreNew), pyRepr(round2(curTotal)))
	}
	nd := []Donor{}
	for _, d := range best.Donors {
		if len(d.Tracks) > 0 {
			nd = append(nd, d)
		}
	}
	best.Donors = nd
	return best, "ok"
}

// sameSound: the same kinds of tracks, by language and channels (the bit rate announced by a name is only a guess).
func sameSound(a, b []Pair) bool {
	if len(a) != len(b) {
		return false
	}
	n := map[string]int{}
	for i := range a {
		n[fmt.Sprintf("%s %s %d", a[i].T.Lang, a[i].T.Cls, a[i].T.Channels)]++
		n[fmt.Sprintf("%s %s %d", b[i].T.Lang, b[i].T.Cls, b[i].T.Channels)]--
	}
	for _, x := range n {
		if x != 0 {
			return false
		}
	}
	return true
}

// lowerBitrate says whether nw is the same kind of picture as your file with a clearly lower bit rate. An untouched disc
// copy (Remux) is the one case where a smaller encode of the same codec is what the size cap is there for.
func lowerBitrate(p Prefs, current, nw *Source) bool {
	if p.Video.NeverDowngrade != nil && !*p.Video.NeverDowngrade {
		return false
	}
	a, b := current.Video, nw.Video
	if a.Codec != b.Codec || a.Res != b.Res || a.Edition != b.Edition || hdrTier(a) != hdrTier(b) || a.KBPS == 0 || b.KBPS == 0 {
		return false
	}
	// a better Dolby Vision kind (FEL announced as merged in, profile 8 over 7) is worth a lower bit rate
	return float64(a.KBPS) > 1.1*float64(b.KBPS) && !IsUntouchedDisc(current.Title, a) && dvRank(b) <= dvRank(a)
}

// dvRank orders two Dolby Vision HEVC pictures that are otherwise equal, for TVs that cannot read profile 7 (they fall
// back to HDR10): profile 8 announced with the FEL merged in, then plain profile 8 (or not read yet), then profile 7.
// Anything else is neutral.
func dvRank(v Vid) int {
	switch {
	case v.Codec != "hevc" || !v.DV:
		return 1
	case v.DVProfile == 7:
		return 0
	case v.FELBaked:
		return 2
	}
	return 1
}

// compareSources is compareVideo between two versions. When one of them is an untouched disc copy, the Dolby Vision
// profile is left out: a Remux you already have is never replaced just because of its profile.
func compareSources(p Prefs, a, b *Source) int {
	x, y := a.Video, b.Video
	if IsUntouchedDisc(a.Title, x) || IsUntouchedDisc(b.Title, y) {
		x.DVProfile, x.FELBaked = 0, false
		y.DVProfile, y.FELBaked = 0, false
	}
	return compareVideo(p, x, y)
}

// compareVideo says which video is better when the video decides first: the resolution (a 4K HEVC beats a 1080p AV1),
// then the codec (your order, AV1 > HEVC > H.264 when none is set), then the HDR features (Dolby Vision with HDR10+
// first), then the bit rate (a clearly higher one; the Remux size cap is applied before this). 1 = a is better,
// -1 = b is better, 0 = the same.
func compareVideo(p Prefs, a, b Vid) int {
	if x, y := resRank[a.Res], resRank[b.Res]; x != y {
		return sign(x - y)
	}
	order := p.Video.CodecOrder
	if len(order) == 0 {
		order = []string{"av1", "hevc", "h264"}
	}
	rk := func(c string) int { return len(order) - Rank(order, c) }
	if x, y := rk(a.Codec), rk(b.Codec); x != y {
		return sign(x - y)
	}
	if x, y := hdrTier(a), hdrTier(b); x != y {
		return sign(x - y)
	}
	if x, y := dvRank(a), dvRank(b); x != y {
		return sign(x - y)
	}
	if a.KBPS > 0 && b.KBPS > 0 {
		hi, lo := a.KBPS, b.KBPS
		if lo > hi {
			hi, lo = lo, hi
		}
		if float64(hi) > 1.1*float64(lo) { // within 10 %: the same
			return sign(a.KBPS - b.KBPS)
		}
	}
	return 0
}

func sign(n int) int {
	switch {
	case n > 0:
		return 1
	case n < 0:
		return -1
	}
	return 0
}

// hdrTier ranks the HDR features: Dolby Vision + HDR10+, Dolby Vision, HDR10+, plain HDR, nothing.
func hdrTier(v Vid) int {
	switch {
	case v.DV && v.HDR10Plus:
		return 5
	case v.DV:
		return 4
	case v.HDR10Plus:
		return 3
	case v.HDR != "" && v.HDR != "sdr":
		return 2
	}
	return 0
}
