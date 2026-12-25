// Package releases understands a release from its name: video codec, resolution, HDR, and the main audio track.
package releases

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/flipou83/audiograft/internal/langs"
	"github.com/flipou83/audiograft/internal/media"
)

func rx(p string) *regexp.Regexp { return regexp.MustCompile(`(?i)` + p) }

var (
	reRemux  = rx(`(?:\b|bd|uhd|dvd|ray)remux(?:\b|\d)`)
	reAV1    = rx(`\bav1\b`)
	reHEVC   = rx(`x265|h[ .]?265|hevc`)
	reH264   = rx(`x264|h[ .]?264|\bavc\b`)
	reVC1    = rx(`\bvc-?1\b`)
	re2160   = rx(`2160p|3840x2160`)
	re4K     = rx(`\b4k\b|\buhd\b`) // only a hint: a name can say "1080p.UHD.BluRay" for a downscaled disc
	reFHD    = rx(`\bfhd\b`)        // a hint too: it is also a group
	re1080   = rx(`1080[pi]|1920x1080|1440p`)
	re720    = rx(`720p|1280x720`)
	reDV     = rx(`\bdv\b|(?:^|[^a-z])dovi|dolby[ .]?vision`) // not "Ludovic"
	reHDR10P = rx(`hdr10\+|hdr10plus|hdr10p\b`)
	// the enhancement layer of the disc merged into the picture, as the name announces it
	reFELBaked = rx(`\bfel[ ._-]{0,3}bak(?:ed|e)\b|\bbak(?:ed|e)[ ._-]{0,3}fel\b|\bfelbaked\b|\bbakedfel\b`)
	reHDR      = rx(`\bhdr(10)?\b`) // not "HDRip", which is an SD source
	reWeb      = rx(`web[ .-]?(dl|rip)|\bamzn\b|\bnf\b|\bdsnp\b|\batvp\b`)
	reAtmos    = rx(`atmos|ddpa(?:\b|\d)`)
	reTrueHD   = rx(`true[ .-]?hd`)
	// the word ends there, or the channels follow at once ("AAC2.0"): "DTS-HDChina" and "DTS-MaG" are groups
	reDTSX   = rx(`dts[ .:-]?x(?:\b|[57][ .]1)`)
	reDTSHRA = rx(`dts[ .-]?(?:hd[ .-]?)?hra?(?:\b|\d)`)
	reDTSHD  = rx(`dts[ .-]?(?:hd|hd[ .-]?ma|ma)(?:\b|\d)`)
	reDDP    = rx(`ddp|dd\+|e[ .-]?ac[ .-]?3|dd[ .]?plus|dolby[ .]?digital[ .]?(?:\+|plus)`)
	reFLAC   = rx(`\bflac(?:\b|\d)`)
	reOpus   = rx(`\bopus(?:\b|\d)`)
	reDTS    = rx(`\bdts(?:\b|\d)`)
	reAC3    = rx(`\bac-?3(?:\b|\d)|\bdd[ .]?(?:[5-7]|[12][ .]\d)|dolby[ .]?digital`)
	reAAC    = rx(`\baac(?:\b|\d)`)
	reChan   = rx(`(?:truehd|ddpa?|dd\+|dd|dts(?:[ .-]?(?:x|es))?(?:[ .-]?hd)?(?:[ .-]?(?:ma|hra?))?|atmos|flac|opus|aac|ac-?3)[ .]?(\d)[ .](\d)`)
	reMulti  = rx(`\bmulti\b|\bdual\b|\bvff\b|\bvfq\b|\bvfi\b|truefrench`)
)

var (
	reTitleEnd = rx(`(?:^|[^a-z0-9])((?:19|20)\d\d|s\d{1,4}(?:[ ._-]?e\d{1,5})*)(?:$|[^a-z0-9])`)
	reTold     = rx(`\d{3,4}[pi](?:[^a-z0-9]|$)|blu-?ray|(?:^|[^a-z0-9])web|hdtv|dvd|bdrip|brrip|remux|[xh][ .]?26[45]|hevc|xvid`)
)

// AfterTitle is the part of a release name that describes the release: what follows the year or the episode. The words
// of the title say nothing ("The French Dispatch", "Dual", "Mr. Holland's Opus"). The whole name when they are not in
// that order.
func AfterTitle(name string) string {
	m := reTitleEnd.FindStringSubmatchIndex(name)
	if m == nil || reTold.MatchString(name[:m[2]]) {
		return name
	}
	return name[m[2]:]
}

// IsRemux is true for a release named REMUX (untouched disc video).
func IsRemux(title string) bool { return reRemux.MatchString(strings.ReplaceAll(title, "_", ".")) }

// VideoGuess is what the name says about the picture.
type VideoGuess struct {
	Codec  string `json:"codec"`
	Res    string `json:"res"`
	HDR    string `json:"hdr"`
	Kbps   *int   `json:"kbps"`
	Source string `json:"source"`
	Exact  bool   `json:"exact,omitempty"`
	// DVProfile is read in the real file; FELBaked is announced by the name.
	DVProfile int  `json:"dv_profile,omitempty"`
	FELBaked  bool `json:"fel_baked,omitempty"`
	// Edition is only known once the real file was read.
	Edition string `json:"edition,omitempty"`
}

// Cache says where a fully downloaded copy of a version is kept while its file is worked on.
type Cache struct {
	Path   string          `json:"path"`
	Handle json.RawMessage `json:"handle"`
}

// View is the understanding of a release: video + main audio (unconfirmed) + whether it is multi-language.
type View struct {
	Video VideoGuess         `json:"video"`
	Audio []media.AudioTrack `json:"audio"`
	Multi bool               `json:"multi"`
	// Probed is how deeply the version was looked at: 0 name only, 1 header, 2 fully downloaded and measured.
	Probed int `json:"probed,omitempty"`
	// Length is how long the film lasts in the real file, in seconds (0 = not known).
	Length   float64  `json:"length,omitempty"`
	Cache    *Cache   `json:"cache,omitempty"`
	Mismatch []string `json:"mismatch,omitempty"`
}

// ParseTitle makes a best-effort guess of video and main audio from a release name. Audio is marked unconfirmed.
// languages: the language names Radarr/Sonarr read; original: the film's original language; customFormats: their names.
func ParseTitle(title string, languages []string, original string, customFormats []string) View {
	t := strings.ReplaceAll(strings.Join(append([]string{AfterTitle(title)}, customFormats...), " | "), "_", ".")
	codec := "unknown"
	switch {
	case reAV1.MatchString(t):
		codec = "av1"
	case reHEVC.MatchString(t):
		codec = "hevc"
	case reH264.MatchString(t):
		codec = "h264"
	case reVC1.MatchString(t):
		codec = "vc1"
	}
	res := "sd"
	switch {
	case re2160.MatchString(t):
		res = "2160p"
	case re1080.MatchString(t):
		res = "1080p"
	case re720.MatchString(t):
		res = "720p"
	case re4K.MatchString(t):
		res = "2160p"
	case reFHD.MatchString(t):
		res = "1080p"
	}
	hdr := "sdr"
	switch {
	case reDV.MatchString(t):
		hdr = "dv"
		if reHDR10P.MatchString(t) {
			hdr = "dv_hdr10plus"
		}
	case reHDR10P.MatchString(t):
		hdr = "hdr10plus"
	case reHDR.MatchString(t):
		hdr = "hdr10"
	}
	web := reWeb.MatchString(t)
	atmos := reAtmos.MatchString(t)
	cls := ""
	switch {
	case reTrueHD.MatchString(t):
		cls = pick(atmos, "truehd_atmos", "truehd")
	case reDTSX.MatchString(t):
		cls = "dts_x"
	case reDTSHRA.MatchString(t):
		cls = "dtshd_hra"
	case reDTSHD.MatchString(t):
		cls = "dtshd_ma"
	case reDDP.MatchString(t):
		cls = pick(atmos, "ddp_atmos", "ddp")
	case atmos:
		cls = pick(web, "ddp_atmos", "truehd_atmos")
	case reFLAC.MatchString(t):
		cls = "flac"
	case reOpus.MatchString(t):
		cls = "opus"
	case reDTS.MatchString(t):
		cls = "dts"
	case reAC3.MatchString(t):
		cls = "ac3"
	case reAAC.MatchString(t):
		cls = "aac"
	}
	ch := 0
	if m := reChan.FindStringSubmatch(t); m != nil {
		ch = int(m[1][0]-'0') + int(m[2][0]-'0')
	} else if cls == "truehd_atmos" || cls == "dts_x" {
		ch = 8
	}
	lang := original
	for _, l := range languages {
		if n := langs.Norm(l); n != "und" {
			lang = n
			break
		}
	}
	dvProfile := 0
	if reDVP7.MatchString(t) && !IsFELBaked(t) {
		dvProfile = 7
	}
	v := View{Video: VideoGuess{DVProfile: dvProfile, Codec: codec, Res: res, HDR: hdr, Source: "title", FELBaked: IsFELBaked(t)}, Audio: []media.AudioTrack{},
		Multi: reMulti.MatchString(t)}
	if cls != "" {
		v.Audio = append(v.Audio, media.AudioTrack{Ordinal: 0, Index: -1, Codec: cls, Cls: cls, Channels: ch, Lang: lang,
			Confirmed: false, Features: media.FeaturesOf(cls)})
	}
	return v
}

func pick(c bool, a, b string) string {
	if c {
		return a
	}
	return b
}

// reDVP7: a name that announces a Dolby Vision profile 7 picture. The real file, once read, has the last word.
var reDVP7 = rx(`\b(?:dv|dovi)[ ._-]{0,3}(?:p7|fel|mel)\b|\bp7[ ._-]?(?:fel|mel)\b|\b(?:dv|dovi|dolby[ .]?vision)[ ._-]{0,3}profile[ ._-]?7\b`)

// IsFELBaked is true when a name announces that the Dolby Vision enhancement layer was merged into the picture.
func IsFELBaked(title string) bool { return reFELBaked.MatchString(title) }
