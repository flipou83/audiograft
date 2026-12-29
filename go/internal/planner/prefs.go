// Package planner is the "restaurant menu": it scores every possible combination (the video of one version + the sound
// of others) against the person's priorities, and refuses anything that would be a downgrade. It is a line-by-line
// port of audiograft/prefs.py; golden_test.go replays thousands of random situations through the Python original and
// demands the same decision, the same numbers and the same explanation.
package planner

import (
	"sort"
	"strconv"
	"strings"

	"github.com/flipou83/audiograft/internal/media"
)

// ClassRank says how good a kind of audio is (used to choose between tracks that all satisfy a wish). Only the order
// counts. Lossless first (TrueHD Atmos, DTS:X, TrueHD, DTS-HD MA, FLAC), then the lossy ones by quality: DD+ Atmos,
// DTS-HD HRA, DD+, Opus, DTS core, DD, AAC, MP3.
var ClassRank = map[string]int{"truehd_atmos": 18, "dts_x": 16, "truehd": 14, "dtshd_ma": 13, "flac": 12, "pcm": 11, "ddp_atmos": 10,
	"dtshd_hra": 8, "ddp": 6, "opus": 5, "dts": 4, "ac3": 3, "aac": 2, "vorbis": 2, "mp3": 0}

const (
	AudioBitrateBonus = 3.0
	VideoBitrateBonus = 2.0
	DownloadPenalty   = 0.5
	MinGain           = 1.0
	MaxLanguages      = 6
)

// Weight of a level of importance.
var Weight = map[string]float64{"required": 30, "important": 20, "nice": 5, "critical": 50}

// Points is what a level of importance is worth in this menu (your own numbers, else the built-in ones).
func (p Prefs) Points(level string, def float64) float64 {
	if w, ok := p.LevelPoints[level]; ok && w > 0 {
		return w
	}
	return weightOr(level, def)
}

func weightOr(level string, def float64) float64 {
	if w, ok := Weight[level]; ok {
		return w
	}
	return def
}

// RemuxRule is one "codec and/or HDR -> share of the Remux size" rule.
type RemuxRule struct {
	Codec   string   `json:"codec"`
	HDR     string   `json:"hdr"`
	Percent *float64 `json:"percent"`
}

// RemuxCap is the size cap, as a share of the Remux size.
type RemuxCap struct {
	Percent *float64    `json:"percent"`
	Rules   []RemuxRule `json:"rules"`
	// Shares: the least and the most for each resolution (2160p, 1080p) and codec (hevc, av1, h264). Without them, Percent
	// is the most for all.
	Shares map[string]map[string]ShareRange `json:"shares"`
	// Mine: your own picture that goes over it gives its place to a lighter one (yes unless you say no)
	Mine *bool `json:"mine"`
	// AnyScore: even when Radarr/Sonarr rates the lighter one lower (yes unless you say no)
	AnyScore *bool `json:"any_score"`
}

// ShareRange is a least and a most, in % of the video bit rate of the Remux.
type ShareRange struct {
	Min *float64 `json:"min"`
	Max *float64 `json:"max"`
}

// ShareGroup says which of the shares a picture follows: 4K has its own, everything below follows 1080p (a Remux in 720p
// hardly exists); H.264 in 4K, just as rare, follows HEVC, and the codecs before H.264 follow it.
func ShareGroup(v Vid) (res, codec string) {
	res, codec = "1080p", "h264"
	if v.Res == "2160p" {
		res, codec = "2160p", "hevc"
	}
	switch v.Codec {
	case "av1":
		codec = "av1"
	case "hevc", "vp9":
		codec = "hevc"
	}
	return
}

func (rc RemuxCap) of(v Vid) ShareRange {
	res, codec := ShareGroup(v)
	return rc.Shares[res][codec]
}

// VideoPrefs are the video wishes.
type VideoPrefs struct {
	VideoFirst      bool     `json:"video_first"` // the video decides first (resolution, codec, HDR, bit rate); the sound only breaks ties
	CodecOrder      []string `json:"codec_order"`
	ResolutionOrder []string `json:"resolution_order"`
	HDROrder        []string `json:"hdr_order"`
	EditionOrder    []string `json:"edition_order"`
	FormatOrder     []string `json:"format_order"`
	CodecLevel      string   `json:"codec_level"`
	ResolutionLevel string   `json:"resolution_level"`
	HDRLevel        string   `json:"hdr_level"`
	EditionLevel    string   `json:"edition_level"`
	FormatLevel     string   `json:"format_level"`
	KbpsLevel       string   `json:"kbps_level"`
	// KbpsPick says which video bit rate earns the bonus: highest (default), lowest or middle (of the wanted window)
	KbpsPick string `json:"kbps_pick"`
	// BitrateLevel is the importance of that bonus; empty = the small default bonus
	BitrateLevel   string   `json:"bitrate_level"`
	CodecBan       []string `json:"codec_ban"`
	ResolutionBan  []string `json:"resolution_ban"`
	HDRBan         []string `json:"hdr_ban"`
	EditionBan     []string `json:"edition_ban"`
	FormatBan      []string `json:"format_ban"`
	MinMbps        float64  `json:"min_mbps"`
	MaxMbps        float64  `json:"max_mbps"`
	MinKbps        int      `json:"min_kbps"`
	MaxKbps        int      `json:"max_kbps"`
	MaxGB          float64  `json:"max_gb"`
	NeverDowngrade *bool    `json:"never_downgrade"`
	RemuxCap       RemuxCap `json:"remux_cap"`
	// what is refused unless you say otherwise
	AllowDV7    bool   `json:"allow_dv7"`     // Dolby Vision profile 7, the format of the discs
	Allow4KSDR  bool   `json:"allow_4k_sdr"`  // 4K without HDR
	Allow4KH264 bool   `json:"allow_4k_h264"` // 4K in H.264 or older
	DamagedMin  string `json:"damaged_min"`   // the lowest resolution that replaces a damaged file ("" = 1080p)
}

// Wish is "in this language I want this feature".
type Wish struct {
	Language string `json:"language"`
	Feature  string `json:"feature"`
	Level    string `json:"level"` // "" = the level was not given
}

func (w Wish) req() media.Requirement {
	return media.Requirement{Language: w.Language, Feature: w.Feature}
}

// AudioPrefs are the audio wishes.
type AudioPrefs struct {
	Languages []string            `json:"languages"`
	Kinds     map[string][]string `json:"kinds"`
	// First: what counts first between two tracks, "codec" (the usual) or "channels"
	First string `json:"first"`
	// Everywhere: a language never stays with only DTS or TrueHD, and a DTS or Opus track gets a Dolby one beside it (yes unless
	// you say no). KeepLight: the best light track is kept beside the lossless one (the same).
	Everywhere       *bool    `json:"everywhere"`
	KeepLight        *bool    `json:"keep_light"`
	PairLossless     bool     `json:"pair_lossless"`
	Requirements     []Wish   `json:"requirements"`
	RemoveCodecs     []string `json:"remove_codecs"`
	RemoveLanguages  []string `json:"remove_languages"`
	KeepOriginalLang *bool    `json:"keep_original_language"`
	// DropOtherLanguages: the tracks a donor brings along in a language nobody asked for are not added (set by the engine)
	DropOtherLanguages bool `json:"drop_other_languages"`
	// PreferVFQ: only the Québec French voices when a version has them (set by the server).
	PreferVFQ bool `json:"-"`
	// KeepBetterVFF: beside them, the best other French track stays when it sounds better than they do.
	KeepBetterVFF bool `json:"-"`
	// AnySound: a wanted language the file lacks is added whatever the kind of sound (set by the server).
	AnySound bool `json:"-"`
}

// Prefs is the whole menu.
type Prefs struct {
	// LevelPoints replaces the points of a level of importance (nice, important, required, critical) when set
	LevelPoints map[string]float64 `json:"level_points"`
	Video       VideoPrefs         `json:"video"`
	Audio       AudioPrefs         `json:"audio"`
	Fallback    string             `json:"fallback"`
}

// yes reads a choice that is made unless the person said no.
func yes(b *bool) bool { return b == nil || *b }

func (p Prefs) keepOriginal() bool {
	return p.Audio.KeepOriginalLang == nil || *p.Audio.KeepOriginalLang
}

// Vid is what the planner knows about a video.
type Vid struct {
	Codec     string `json:"codec"`
	Res       string `json:"res"`
	HDR       string `json:"hdr"`
	Edition   string `json:"edition"`
	KBPS      int    `json:"kbps"`
	DV        bool   `json:"dv"`
	HDR10Plus bool   `json:"hdr10plus"`
	// DVProfile comes from the real file (0 = not read yet). FELBaked is the claim of the release name that
	// the enhancement layer of the disc was merged into the picture: nothing in the file can prove or disprove it.
	DVProfile int  `json:"dv_profile,omitempty"`
	FELBaked  bool `json:"fel_baked,omitempty"`
}

// Source is a version (the current file, or an online release) with its video and audio tracks.
type Source struct {
	ID           string
	Kind         string
	Title        string
	Video        Vid
	Tracks       []media.AudioTrack
	SizeGB       float64
	Penalty      float64
	VideoBlocked []string
	// EstKBPS is the video bit rate worked out from the size of a version not measured yet (0 = unknown). It only serves
	// to refuse (the Remux limit, a clearly lower bit rate): it never earns points.
	EstKBPS  int
	CFScore  *int // Radarr/Sonarr's own score of this release (raw customFormatScore)
	Duration float64
	// DVUnverified: the name says Dolby Vision without HDR; the real file will say if it has an HDR10 fallback.
	DVUnverified bool
	// HDRUnverified: a 4K whose name does not say HDR; the real file will say if it is HDR (else it is an upscale).
	HDRUnverified bool
	// Perhaps: its name promises several languages without saying which, and nothing was read in it yet.
	Perhaps bool
	// Here: already downloaded. It costs nothing more, whatever its size.
	Here bool
}

var KindWishes = map[string][]string{
	"lossless_spatial": {"truehd_atmos", "dts_x"},
	"lossless":         {"lossless", "dolby_lossless", "dts_lossless"},
	"lossy_spatial":    {"lossy_spatial"},
	"lossy":            {"lossy"},
}
var DefaultKinds = []string{"lossless_spatial", "lossless", "lossy_spatial"}

// Wishes are the audio wishes: the ones implied by the language list plus the person's own extra requirements.
func Wishes(p Prefs) []Wish {
	a := p.Audio
	var out []Wish
	langs := a.Languages
	if len(langs) > MaxLanguages {
		langs = langs[:MaxLanguages]
	}
	for _, lg := range langs {
		if len(a.Kinds) == 0 {
			out = append(out, Wish{lg, "lossless", "important"})
			if a.PairLossless {
				out = append(out, Wish{lg, "dolby_lossless", "important"}, Wish{lg, "dts_lossless", "important"})
			}
			continue
		}
		ks, ok := a.Kinds[lg]
		if !ok {
			ks = DefaultKinds
		}
		for _, k := range ks {
			for _, f := range KindWishes[k] {
				out = append(out, Wish{lg, f, "important"})
			}
		}
	}
	seen := map[[2]string]bool{}
	for _, w := range out {
		seen[[2]string{w.Language, w.Feature}] = true
	}
	for _, r := range a.Requirements {
		if !seen[[2]string{r.Language, r.Feature}] {
			out = append(out, r)
		}
	}
	return out
}

// Pair is a track and the version it comes from.
type Pair struct {
	Src *Source
	T   *media.AudioTrack
}

// OrderTracks is the final order of the audio tracks: the best codec first (lossless, then lossy, as ClassRank says);
// for the same codec English comes first, then French, then the other languages in the order you asked for them.
func OrderTracks(p Prefs, orig string, final []Pair) []Pair {
	var langs []string
	for i, lg := range p.Audio.Languages {
		if i >= MaxLanguages {
			break
		}
		if lg == "original" {
			lg = orig
		}
		langs = append(langs, lg)
	}
	out := append([]Pair(nil), final...)
	if len(langs) == 0 {
		return out
	}
	idx := func(lg string) int {
		switch {
		case lg == "eng":
			return -2
		case (lg == "fra" || lg == "fre"):
			return -1
		}
		for i, l := range langs {
			if l == lg {
				return i
			}
		}
		return len(langs)
	}
	key := func(pr Pair) (int, int, int) {
		lg := pr.T.Lang
		if lg == "und" {
			lg = orig
		}
		return -ClassRank[pr.T.Cls], idx(lg), -pr.T.Bitrate
	}
	sort.SliceStable(out, func(i, j int) bool {
		a1, a2, a3 := key(out[i])
		b1, b2, b3 := key(out[j])
		if a1 != b1 {
			return a1 < b1
		}
		if a2 != b2 {
			return a2 < b2
		}
		return a3 < b3
	})
	return out
}

func hdrTags(v Vid) map[string]bool {
	tags := map[string]bool{}
	if v.HDR != "" {
		tags[v.HDR] = true
	}
	if v.HDR == "dv_hdr10plus" {
		tags["dv"], tags["hdr10plus"] = true, true
	}
	if v.DV {
		tags["dv"] = true
	}
	if v.HDR10Plus {
		tags["hdr10plus"] = true
	}
	return tags
}

func hasNonSDR(v Vid) bool {
	for t := range hdrTags(v) {
		if t != "sdr" {
			return true
		}
	}
	return false
}

// Tier is resolution and HDR in one word: 2160p-hdr, 2160p-sdr, 1080p-hdr, 1080p-sdr, 720p, sd.
func Tier(v Vid) string {
	if v.Res == "2160p" || v.Res == "1080p" {
		if hasNonSDR(v) {
			return v.Res + "-hdr"
		}
		return v.Res + "-sdr"
	}
	return v.Res
}

func vfield(v Vid, f string) string {
	switch f {
	case "tier":
		return Tier(v)
	case "codec":
		return v.Codec
	case "res":
		return v.Res
	case "hdr":
		return v.HDR
	case "edition":
		return v.Edition
	}
	return ""
}

func hdrFor(order []string, value string) string {
	if value == "dv_hdr10plus" && !contains(order, value) {
		if contains(order, "dv") {
			return "dv"
		}
		return "hdr10plus"
	}
	return value
}

func contains(l []string, v string) bool { return indexOf(l, v) >= 0 }
func indexOf(l []string, v string) int {
	for i, x := range l {
		if x == v {
			return i
		}
	}
	return -1
}

// CapPercent is the most allowed for this video, in % of the Remux: the first matching rule wins, then the shares.
func CapPercent(rc RemuxCap, v Vid) float64 {
	hdrClass := "hdr"
	h := v.HDR
	if h == "" {
		h = "sdr"
	}
	if h == "sdr" && !hasNonSDR(v) {
		hdrClass = "sdr"
	}
	def := 50.0
	if rc.Percent != nil {
		def = *rc.Percent
	}
	if m := rc.of(v).Max; m != nil {
		def = *m
	}
	for _, r := range rc.Rules {
		codec, hdr := r.Codec, r.HDR
		if codec == "" {
			codec = "any"
		}
		if hdr == "" {
			hdr = "any"
		}
		if (codec == "any" || codec == v.Codec) && (hdr == "any" || hdr == hdrClass) {
			if r.Percent != nil {
				return *r.Percent
			}
			return def
		}
	}
	return def
}

// BannedReasons says why a video is refused by the "never" lists. Empty = allowed.
func BannedReasons(cfg VideoPrefs, v Vid) []string {
	var out []string
	type fb struct {
		field string
		ban   []string
	}
	for _, x := range []fb{{"codec", cfg.CodecBan}, {"res", cfg.ResolutionBan}, {"hdr", cfg.HDRBan}, {"edition", cfg.EditionBan}, {"tier", cfg.FormatBan}} {
		vals := map[string]bool{}
		if x.field == "hdr" {
			vals = hdrTags(v)
		} else {
			vals[vfield(v, x.field)] = true
		}
		var hit []string
		for _, b := range x.ban {
			if b != "" && vals[b] && !contains(hit, b) {
				hit = append(hit, b)
			}
		}
		sort.Strings(hit)
		if len(hit) > 0 {
			out = append(out, x.field+" "+join(hit, ", ")+" is on your banned list")
		}
	}
	return out
}

func join(l []string, sep string) string {
	s := ""
	for i, x := range l {
		if i > 0 {
			s += sep
		}
		s += x
	}
	return s
}

// Window is the wanted video bitrate window in kb/s.
func Window(cfg VideoPrefs) (int, int) {
	mn := int(cfg.MinMbps * 1000)
	if mn == 0 {
		mn = cfg.MinKbps
	}
	mx := int(cfg.MaxMbps * 1000)
	if mx == 0 {
		mx = cfg.MaxKbps
	}
	return mn, mx
}

// Rank is the position of a value in the preference order (len(order) when not listed).
func Rank(order []string, value string) int {
	value = hdrFor(order, value)
	if i := indexOf(order, value); i >= 0 {
		return i
	}
	return len(order)
}

func rankPoints(p Prefs, order []string, value, level string, strict bool) (bool, float64) {
	value = hdrFor(order, value)
	w := p.Points(level, 5)
	if i := indexOf(order, value); i >= 0 {
		return true, w * float64(len(order)-i) / float64(len(order))
	}
	return !(level == "required" && strict), 0
}

// VideoOKForRelease is the hard filter applied to online versions before they can even be candidates.
func VideoOKForRelease(p Prefs, sizeGB float64) (bool, string) {
	if p.Video.MaxGB != 0 && sizeGB != 0 && sizeGB > p.Video.MaxGB {
		return false, strconv.FormatFloat(sizeGB, 'f', 1, 64) + " GB > limit"
	}
	return true, ""
}

func lvl(s string) string {
	if s == "" {
		return "important"
	}
	return s
}

// PtRow is one line of the calculation of a video's points.
type PtRow struct {
	Label string  `json:"label"`
	Value string  `json:"value"`
	Pts   float64 `json:"pts"`
	Max   float64 `json:"max"`
	Note  string  `json:"note,omitempty"`
}

// bitrateBonus is the share (0 to 1) of the bit rate bonus a video earns, following the wish "highest / lowest / middle".
func bitrateBonus(cfg VideoPrefs, kbps int) float64 {
	mn, mx := Window(cfg)
	d := float64(mx)
	if mx == 0 {
		d = 40000
	}
	hi := minF(1.0, float64(kbps)/d)
	switch cfg.KbpsPick {
	case "lowest":
		return 1 - hi
	case "middle":
		lo := float64(mn)
		mid := (lo + d) / 2
		half := (d - lo) / 2
		if half <= 0 {
			return 0
		}
		x := 1 - absF(float64(kbps)-mid)/half
		if x < 0 {
			return 0
		}
		return x
	}
	return hi
}

func absF(a float64) float64 {
	if a < 0 {
		return -a
	}
	return a
}

// VideoRows is the calculation of the video part of a score, line by line (the same one Score uses).
func VideoRows(p Prefs, orig string, v Vid, strict bool) (bool, []PtRow, []string) {
	cfg, okAll := p.Video, true
	var rows []PtRow
	var why []string
	type row struct {
		order []string
		field string
		level string
		label string
	}
	for _, r := range []row{{cfg.CodecOrder, "codec", cfg.CodecLevel, "Codec"}, {cfg.ResolutionOrder, "res", cfg.ResolutionLevel, "Resolution"},
		{cfg.HDROrder, "hdr", cfg.HDRLevel, "HDR"}, {cfg.EditionOrder, "edition", cfg.EditionLevel, "Edition"}, {cfg.FormatOrder, "tier", cfg.FormatLevel, "Format"}} {
		ok, pts := true, 0.0
		if len(r.order) > 0 {
			ok, pts = rankPoints(p, r.order, vfield(v, r.field), lvl(r.level), strict)
			rows = append(rows, PtRow{Label: r.label, Value: noneIfEmpty(vfield(v, r.field)), Pts: pts, Max: p.Points(lvl(r.level), 5),
				Note: "level " + lvl(r.level) + ", place " + strconv.Itoa(Rank(r.order, vfield(v, r.field))+1) + " of " + strconv.Itoa(len(r.order))})
		}
		if !ok {
			okAll = false
			why = append(why, r.field+" '"+noneIfEmpty(vfield(v, r.field))+"' not accepted")
		}
	}
	if bad := BannedReasons(cfg, v); len(bad) > 0 {
		okAll = false
		rows = append(rows, PtRow{Label: "Never list", Value: strings.Join(bad, "; "), Pts: -100, Max: 0})
		why = append(why, bad...)
	}
	mn, mx := Window(cfg)
	if v.KBPS != 0 {
		maxB := VideoBitrateBonus
		if cfg.BitrateLevel != "" {
			maxB = p.Points(cfg.BitrateLevel, VideoBitrateBonus)
		}
		pick := cfg.KbpsPick
		if pick == "" {
			pick = "highest"
		}
		rows = append(rows, PtRow{Label: "Bit rate", Value: strconv.Itoa(v.KBPS) + " kb/s", Pts: maxB * bitrateBonus(cfg, v.KBPS), Max: maxB, Note: "wish: " + pick})
	}
	if (mn != 0 || mx != 0) && v.KBPS != 0 {
		inside := (mn == 0 || v.KBPS >= mn) && (mx == 0 || v.KBPS <= mx)
		l := cfg.KbpsLevel
		if l == "" {
			l = "nice"
		}
		if inside {
			rows = append(rows, PtRow{Label: "Bit rate window", Value: "inside", Pts: p.Points(l, 5), Max: p.Points(l, 5)})
		} else if l == "required" && strict {
			okAll = false
			hi := "any"
			if mx != 0 {
				hi = strconv.Itoa(mx)
			}
			why = append(why, "video bitrate "+strconv.Itoa(v.KBPS)+" kb/s outside "+strconv.Itoa(mn)+"-"+hi)
		} else {
			rows = append(rows, PtRow{Label: "Bit rate window", Value: "outside", Pts: 0, Max: p.Points(l, 5)})
		}
	}
	return okAll, rows, why
}

// Score returns (valid, score, explanations).
func Score(p Prefs, orig string, v Vid, tracks []media.AudioTrack, strict bool) (bool, float64, []string) {
	okAll, rows, why := VideoRows(p, orig, v, strict)
	total := 0.0
	for _, r := range rows {
		total += r.Pts
	}
	reqs := Wishes(p)
	for n, r := range reqs {
		maxBr, matched := 0, false
		for _, t := range tracks {
			if media.Satisfies(t, r.req(), orig) {
				if !matched || t.Bitrate > maxBr {
					maxBr = t.Bitrate
				}
				matched = true
			}
		}
		lv := r.Level
		w := 20.0
		if lv != "" {
			w = p.Points(lv, 20)
		}
		w += 0.01 * float64(len(reqs)-n)
		if matched {
			total += w + AudioBitrateBonus*minF(1.0, float64(maxBr)/6_000_000)
		} else if r.Level == "required" && strict {
			okAll = false
			why = append(why, "missing "+r.Language+" "+r.Feature)
		}
	}
	return okAll, total, why
}

func minF(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

func noDowngrade(p Prefs, cur, nw Vid) bool {
	if p.Video.NeverDowngrade != nil && !*p.Video.NeverDowngrade {
		return true
	}
	cfg := p.Video
	for _, x := range []struct {
		order []string
		f     string
	}{{cfg.CodecOrder, "codec"}, {cfg.ResolutionOrder, "res"}, {cfg.HDROrder, "hdr"}, {cfg.EditionOrder, "edition"}, {cfg.FormatOrder, "tier"}} {
		if len(x.order) > 0 && Rank(x.order, vfield(nw, x.f)) > Rank(x.order, vfield(cur, x.f)) {
			return false
		}
	}
	return true
}
