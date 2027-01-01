package planner

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"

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

// Dedupe keeps one entry per release: the one of the protocol that comes first.
func Dedupe(cands []*Source) []*Source {
	seen := map[string]int{} // its place in the list
	var out []*Source
	for _, c := range cands {
		var sb strings.Builder
		name := nonAlnum.ReplaceAllString(strings.ToLower(c.Title), "")
		fmt.Fprintf(&sb, "%s|%s|%s|%s|%s|%s|", name, pyRepr(roundHalf1(c.SizeGB)), c.Video.Codec, c.Video.Res, c.Video.HDR, "")
		for _, t := range c.Tracks {
			fmt.Fprintf(&sb, "%s,%d,%s;", t.Cls, t.Channels, t.Lang)
		}
		k := sb.String()
		if i, twin := seen[k]; name != "" && twin {
			if c.Penalty < out[i].Penalty {
				out[i] = c
			}
			continue
		}
		seen[k] = len(out)
		out = append(out, c)
	}
	return out
}

// Extra: a track that is not the sound of the film (commentary, audio description).
func Extra(t *media.AudioTrack) bool { return extra(t) }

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

// channelsFirst: a 7.1 comes before a 5.1 of a better format (your choice; usually the format decides, and the channels only
// between two tracks of the same format). The same for every film: it is read again at each plan.
var channelsFirst atomic.Bool

func bestKey(t *media.AudioTrack) bk {
	if channelsFirst.Load() {
		return bk{t.Channels, ClassRank[t.Cls], t.Bitrate}
	}
	return bk{ClassRank[t.Cls], t.Channels, t.Bitrate}
}

// Better says whether a track sounds better than another one, by the rules in force.
func Better(a, b *media.AudioTrack) bool { return bestKey(a).gt(bestKey(b)) }

// wishKey ranks the tracks that meet one wish: the format, then the channels, then the bit rate. (With the channels first, they
// are given by WidestPerLanguage afterwards: here the bit rate comes second.)
func wishKey(t *media.AudioTrack) bk {
	if channelsFirst.Load() {
		return bk{ClassRank[t.Cls], t.Bitrate, t.Channels}
	}
	return classKey(t)
}

// poolKey is wishKey for the choice of the versions worth trying.
func poolKey(t *media.AudioTrack) bk {
	k := wishKey(t)
	if channelsFirst.Load() {
		k[2] = 0
	}
	return k
}

// classKey: the kind of sound first whatever was chosen, for a choice inside one family (Atmos over plain).
func classKey(t *media.AudioTrack) bk { return bk{ClassRank[t.Cls], t.Channels, t.Bitrate} }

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
			if b := best[k]; b == nil || classKey(t).gt(classKey(b)) {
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

// lossyBetter compares two lossy tracks by your quality list (ClassRank: DD+ Atmos, DTS-HD HRA, DD+, Opus, DTS, DD, AAC, MP3),
// then the channels and the bit rate; with the channels first, a surround one always comes before a stereo one.
func lossyBetter(a, b *media.AudioTrack) bool {
	if !channelsFirst.Load() {
		return bestKey(a).gt(bestKey(b))
	}
	return bk{min(a.Channels, 6), ClassRank[a.Cls], a.Channels*10_000_000 + a.Bitrate}.gt(
		bk{min(b.Channels, 6), ClassRank[b.Cls], b.Channels*10_000_000 + b.Bitrate})
}

// dtsMaster: a lossless DTS track, which a player that knows nothing of DTS-HD reads as the plain DTS it carries.
func dtsMaster(t *media.AudioTrack) bool {
	return (t.Cls == "dtshd_ma" || t.Cls == "dts_x") && !t.NoCore
}

// inDTSMaster: the lesser kinds of DTS bring nothing beside a DTS-HD MA or a DTS:X: whatever reads them reads it too, and
// it sounds better ("City of God", December 2026: a whole version downloaded for its DTS-HD HRA).
func inDTSMaster(cls string) bool { return cls == "dts" || cls == "dtshd_hra" }

// needsBackup: many TVs and boxes do not play these, so a Dolby or AAC track goes with them.
func needsBackup(cls string) bool { return cls == "dts" || cls == "dtshd_hra" || cls == "opus" }

// backupBetter compares two backup tracks: Dolby before AAC, then the quality (surround before all with the channels first).
func backupBetter(a, b *media.AudioTrack) bool {
	kind := func(t *media.AudioTrack) int {
		if t.Cls == "aac" {
			return 0
		}
		return 1
	}
	if x, y := min(a.Channels, 6), min(b.Channels, 6); x != y && channelsFirst.Load() {
		return x > y
	}
	if kind(a) != kind(b) {
		return kind(a) > kind(b)
	}
	return lossyBetter(a, b)
}

// KeepBestLossy leaves, for each language, the best lossy track there is among the result, the current file and the
// versions used as donors (and, when that one is a DTS or Opus track, one Dolby or AAC backup).
// A lossless track never replaces it: many players read only the lossy one. A DTS or DTS-HD HRA track is not counted
// when there is a DTS-HD MA / DTS:X of the same language (see inDTSMaster). It returns the new list, the donors it took a
// track from and the ordinals removed from the video's own release (base).
func KeepBestLossy(final []Pair, donors []*Source, current, base *Source, skip map[string]bool) ([]Pair, map[string]bool, []int) {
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
		if dtsMaster(p.T) {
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
		if !lossyCandidate(t) || !wanted[t.Lang] || skip[t.Cls] || inDTSMaster(t.Cls) && hasCore[t.Lang] {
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
		if s := spare[lg]; needsBackup(b.T.Cls) && s.T != nil {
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
			wantedHere := len(kept) == 0 && !(p.T.Cls == "dtshd_hra" && hasCore[p.T.Lang])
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

// lossyPoints makes a better track worth a download on its own: for each wanted language, the best lossy track
// counts by its place in your list, then by its channels (surround counts for more than any stereo with the channels first). The core inside DTS-HD MA / DTS:X is a
// DTS track.
func lossyPoints(p Prefs, orig string, tracks []media.AudioTrack) float64 {
	total, first := 0.0, channelsFirst.Load()
	for _, lg := range p.Audio.Languages {
		if lg == "original" {
			lg = orig
		}
		best, clean := 0.0, 0.0
		master := slices.ContainsFunc(tracks, func(t media.AudioTrack) bool { return t.Lang == lg && !extra(&t) && dtsMaster(&t) })
		for i := range tracks {
			t := &tracks[i]
			if t.Lang != lg || extra(t) || master && inDTSMaster(t.Cls) {
				continue
			}
			if rank := ClassRank[t.Cls]; !first && media.Lossless[t.Cls] && !Never[t.Cls] {
				clean = max(clean, float64(12*(rank-10))+wide(t.Channels))
			}
			rank, ch := 0, t.Channels
			switch {
			case lossyCandidate(t):
				rank = ClassRank[t.Cls]
			case dtsMaster(t):
				rank, ch = ClassRank["dts"], min(ch, 6)
			default:
				continue
			}
			v := float64(4*rank) + wide(ch)
			if first {
				v = float64(2 * rank)
				if ch >= 6 {
					v += 20
				}
			}
			best = max(best, v)
		}
		total += best + clean
	}
	return total
}

// wide is what the channels are worth: enough for a download between two tracks of the same format, never as much as a step
// of the list of formats.
func wide(channels int) float64 {
	switch {
	case channels >= 8:
		return 3.6
	case channels >= 6:
		return 2
	}
	return 0
}

// refused4K: a 4K video is only wanted in HDR, and never in H.264 (or older). A name that does not say HDR is not
// enough to refuse: that file is read first (HDRUnverified, DVUnverified). Its sound can still be borrowed.
func refused4K(p Prefs, s *Source) string {
	v := s.Video
	if v.Res != "2160p" {
		return ""
	}
	if !p.Video.Allow4KH264 && (v.Codec == "h264" || v.Codec == "vc1" || v.Codec == "mpeg2video") {
		return "4K in H.264 or an older codec is not wanted"
	}
	if !p.Video.Allow4KSDR && (v.HDR == "" || v.HDR == "sdr") && !v.DV && !v.HDR10Plus && !s.HDRUnverified && !s.DVUnverified {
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
			top, class, have := 0, 0, false // (the format first: only a wider track of the same format, or of a better one, is worth adding)
			for _, p := range final {
				t := p.T
				if t.Lang == lg && !extra(t) && lossless(t) != lossy {
					r := ClassRank[t.Cls]
					if channelsFirst.Load() {
						r = 0
					}
					if !have || r > class {
						top, class = t.Channels, r
					} else if r == class {
						top = max(top, t.Channels)
					}
					have = true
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
					if t.Lang == lg && !extra(t) && lossless(t) != lossy && (t.Channels > top && ClassRank[t.Cls] >= class || ClassRank[t.Cls] > class && !channelsFirst.Load()) {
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

// DonorPool are the ids of the versions worth trying as sound donors: the best of each cut of the film, because a sound
// only goes with the picture of its own cut.
func DonorPool(sources []*Source, current *Source, order []Wish, orig string) map[string]bool {
	keep := map[string]bool{current.ID: true}
	for _, r := range order {
		type sc struct {
			k  bk
			id string
			ed string
		}
		var scored []sc
		for _, s := range sources {
			var best *bk
			for i := range s.Tracks {
				t := &s.Tracks[i]
				if media.Satisfies(*t, r.req(), orig) {
					k := poolKey(t)
					if best == nil || k.gt(*best) {
						kk := k
						best = &kk
					}
				}
			}
			if best != nil {
				scored = append(scored, sc{*best, s.ID, s.Video.Edition})
			}
		}
		sort.SliceStable(scored, func(i, j int) bool {
			if scored[i].k != scored[j].k {
				return scored[i].k.gt(scored[j].k)
			}
			return scored[i].id > scored[j].id
		})
		taken := map[string]int{}
		for _, s := range scored {
			if taken[s.ed]++; taken[s.ed] <= PoolPerWish {
				keep[s.id] = true
			}
		}
	}
	return keep
}

// addLossy keeps, for each cut and each language wished for, the best versions of the ordinary sound that goes with a
// lossless one (see KeepBestLossy): the wishes alone would only keep the lossless ones.
func addLossy(pool map[string]bool, sources []*Source, order []Wish, orig string) {
	spare := func(t *media.AudioTrack) bool { return lossyCandidate(t) && Universal(t.Cls) }
	done := map[string]bool{}
	for _, r := range order {
		lg := r.Language
		if lg == "original" {
			lg = orig
		}
		if done[lg] {
			continue
		}
		done[lg] = true
		for _, x := range []struct {
			fits   func(*media.AudioTrack) bool
			better func(a, b *media.AudioTrack) bool
		}{{lossyCandidate, lossyBetter}, {spare, backupBetter}} {
			best := map[*Source]*media.AudioTrack{}
			var l []*Source
			for _, s := range sources {
				for i := range s.Tracks {
					if t := &s.Tracks[i]; t.Lang == lg && x.fits(t) && (best[s] == nil || x.better(t, best[s])) {
						best[s] = t
					}
				}
				if best[s] != nil {
					l = append(l, s)
				}
			}
			sort.SliceStable(l, func(i, j int) bool { return x.better(best[l[i]], best[l[j]]) })
			taken := map[string]int{}
			for _, s := range l {
				if ed := s.Video.Edition; taken[ed] < PoolPerWish {
					taken[ed]++
					pool[s.ID] = true
				}
			}
		}
	}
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

// narrower is true when a language of the file has a lossless track with more channels than any the result keeps, and the
// result has no better format instead (with the channels first, that is no excuse).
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
	format := func(tracks []media.AudioTrack) map[string]int {
		m := map[string]int{}
		for i := range tracks {
			if t := &tracks[i]; media.Lossless[t.Cls] && !Never[t.Cls] && !extra(t) {
				m[t.Lang] = max(m[t.Lang], ClassRank[t.Cls])
			}
		}
		return m
	}
	have, a, b := widest(result), format(result), format(current)
	for lg, n := range widest(current) {
		if ch, ok := have[lg]; ok && ch < n && (channelsFirst.Load() || a[lg] <= b[lg]) {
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
func pickFor(r Wish, donors []*Source, orig string) (*Source, *media.AudioTrack) {
	type key struct{ a, b, c, d int }
	var best *key
	var bd *Source
	var bt *media.AudioTrack
	for _, d := range donors {
		for i := range d.Tracks {
			t := &d.Tracks[i]
			if !extra(t) && media.Satisfies(*t, r.req(), orig) {
				c := 0
				if t.Confirmed {
					c = 1
				}
				w := wishKey(t)
				k := key{w[0], w[1], w[2], c}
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
	Lighter        bool         `json:"lighter,omitempty"` // it takes the place of a picture that goes over the limit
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
	// NoFile: there is no film yet, or nothing can be read in it.
	NoFile bool
	// MustSpeak: the languages without which a result is no use, for a film that is not there at all; OneIsEnough: any of them.
	MustSpeak   []string
	OneIsEnough bool
	// CurrentAside: the current file runs unlike the versions found, which agree with each other. It gives neither its picture
	// nor its sound: the whole film is replaced, or nothing is. What it has must still be kept, and be beaten.
	CurrentAside bool
	// Lightest: between two results with the same picture and the same kinds of sound, the one with less to download.
	Lightest bool
	Trace    *[]string
}

var remuxName = regexp.MustCompile(`(?i)(?:\b|bd|uhd|dvd|ray)remux(?:\b|\d)`) // "UHDRemux" too

// discName is an untouched disc copy that does not say "remux" in its name.
var discName = regexp.MustCompile(`(?i)\b(complete[ .](u?hd[ .])?blu-?ray|blu[-.]?ray[ .](avc|vc-?1|mpeg-?2)|uhd[ .]blu[-.]?ray[ .](hevc|h[ .]?265)|blu\.ray[ .]hevc|full[ .]blu-?ray|\bbdmv\b|\biso\b)\b`)

// encodedName is the sign of a re-compressed video (x264/x265, scene "H265-GROUP", AV1): such a release is not a disc copy
// even when its name also says "UHD BluRay HEVC".
var encodedName = regexp.MustCompile(`(?i)\b(x26[45]|h[ .]?26[45]-|av1|svt|encode)`)

// IsDiscName is true for a name that announces a full copy of a disc (folders of a disc, not a film in one file).
func IsDiscName(title string) bool {
	t := strings.ReplaceAll(title, "_", ".")
	return IsFullDisc(title) || (discName.MatchString(t) && !encodedName.MatchString(t) && !remuxName.MatchString(t))
}

// IsFullDisc: the name says that the whole disc is there ("COMPLETE BLURAY", BDMV, BD50).
// "S01.COMPLETE.BLURAY.x264" is a whole season, encoded.
func IsFullDisc(title string) bool {
	t := strings.ReplaceAll(title, "_", ".")
	return fullDisc.MatchString(t) && !encodedName.MatchString(t)
}

var fullDisc = regexp.MustCompile(`(?i)\bcomplete[ .](multi[ .])?(u?hd[ .])?blu-?ray\b|\bbdmv\b|\bbd[-.]?(25|50|66|100|iso)\b`)

// IsUntouchedDisc is true for a video that is a Remux or a raw disc copy: by its name, or by a bit rate no encode reaches
// (over 22 Mb/s in 1080p, over 45 Mb/s in 2160p, over 12 Mb/s in 720p).
func IsUntouchedDisc(title string, v Vid) bool {
	t := strings.ReplaceAll(title, "_", ".")
	if remuxName.MatchString(t) || IsFullDisc(title) || (discName.MatchString(t) && !encodedName.MatchString(t)) {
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
	noFile  bool
	vreason map[string]string
	okV     map[string]bool
	pool    []poolEntry
	curArr  *int
	nFound  int
	nLow    int
	nDupes  int
	thin    float64 // same, when it is too far under it
	heavy   float64 // the picture of the file, in % of the Remux, when it is over the limit
}

// Plan is the planner: among every combination of one video source + audio from any source, return the best one that
// beats the current file (or nil and the reason).
func Plan(p Prefs, orig string, current *Source, candidates []*Source, o Options) (*Combo, string) {
	channelsFirst.Store(p.Audio.First == "channels")
	in := &info{noFile: o.NoFile, vreason: map[string]string{}, okV: map[string]bool{}}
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
	if in.noFile {
		line = "No file that can be read: every good version is an improvement"
	}
	if in.curArr != nil {
		line += fmt.Sprintf(", Radarr/Sonarr score %d", *in.curArr)
	}
	out = append(out, line)
	if in.heavy > 0 {
		out = append(out, fmt.Sprintf("Your picture is at %.0f %% of the bit rate of the Remux, over your limit: a lighter one is wished for", in.heavy))
	}
	if in.thin > 0 {
		out = append(out, fmt.Sprintf("Your picture is at %.0f %% of the bit rate of the Remux, too low: a better one is wished for", in.thin))
	}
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

// lowerBitrate says whether nw is the same codec and resolution as your file with a clearly lower bit rate. A version that
// was not read yet is judged by its size, with some room. An untouched disc copy (Remux) is the one case where a smaller
// encode of the same codec is what the size cap is there for. With a better kind of HDR it is the share of the Remux that
// decides (see tooThin); anyHDR is for the films whose Remux is not known.
func lowerBitrate(p Prefs, current, nw *Source, anyHDR bool) bool {
	if p.Video.NeverDowngrade != nil && !*p.Video.NeverDowngrade {
		return false
	}
	a, b := current.Video, nw.Video
	if a.Codec != b.Codec || a.Res != b.Res || a.Edition != b.Edition || hdrTier(a) != hdrTier(b) && !anyHDR || a.KBPS == 0 {
		return false
	}
	better := dvRank(b) > dvRank(a) // a better Dolby Vision kind (FEL announced as merged in, profile 8 over 7) is worth a lower bit rate
	if anyHDR {
		better = dvRank(a) == 0 && dvRank(b) > 0 // only a kind that TVs can read
	}
	rate := nw.rate()
	return rate > 0 && float64(a.KBPS) > 1.1*rate && !IsUntouchedDisc(current.Title, a) && !better
}

// rate is the video bit rate, in kb/s: the real one, or the one worked out from the size, with some room (0 = unknown).
func (s *Source) rate() float64 {
	if s.Video.KBPS > 0 {
		return float64(s.Video.KBPS)
	}
	return 1.15 * float64(s.EstKBPS)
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

// worseCodec: a comes after b in your order (AV1, HEVC, H.264 when none is set).
func worseCodec(p Prefs, a, b Vid) bool {
	order := p.Video.CodecOrder
	if len(order) == 0 {
		order = []string{"av1", "hevc", "h264"}
	}
	return Rank(order, a.Codec) > Rank(order, b.Codec)
}

// LeastShare is the least bit rate asked of a picture, in % of the Remux (0 = none).
func LeastShare(rc RemuxCap, v Vid) float64 {
	if m := rc.of(v).Min; m != nil {
		return min(*m, 0.9*CapPercent(rc, v)) // (there must be room between the two)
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
