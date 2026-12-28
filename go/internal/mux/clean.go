package mux

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/flipou83/audiograft/internal/langs"
)

// Clean says which tracks of a file are left out: subtitles in languages nobody reads, posters stuck to the film.
type Clean struct {
	KeepSubs    []int // mkvmerge ids of the subtitles that stay (used when DropSubs > 0)
	DropSubs    int
	Subs        int   // subtitles mkvmerge can take at all (the closed captions of an .mp4 are none of them)
	KeepVideo   []int // ids of the real pictures (used when a poster is stored as a video track)
	KeepAttach  []int // ids of the attachments that stay: fonts, mostly
	DropPosters int   // posters taken out, however they are stored
	OddPosters  int   // among them, the ones that ffmpeg sees as plain attachments (image/jpg, image/webp)
	DropFonts   int   // fonts no subtitle uses
	SubOrder    []int // the subtitles that stay, in the order wanted (nil = as in the file)
	NoTitle     bool  // the title written in the file goes, with the name of its picture
	NoTags      bool
	Titled      bool // there is one
	posterTrack bool
	posterFile  bool
}

// Any says whether there is something to take out.
func (c *Clean) Any() bool {
	return c != nil && (c.DropSubs > 0 || c.DropPosters > 0 || c.DropFonts > 0 || c.SubOrder != nil)
}

func (c *Clean) args() []string {
	if c == nil {
		return nil
	}
	var out []string
	pick := func(some, none string, ids []int) {
		if len(ids) == 0 {
			out = append(out, none)
		} else {
			out = append(out, some, joinInts(ids))
		}
	}
	if c.DropSubs > 0 {
		pick("--subtitle-tracks", "--no-subtitles", c.KeepSubs)
	}
	if c.posterTrack {
		pick("--video-tracks", "--no-video", c.KeepVideo)
	}
	if c.posterFile || c.DropFonts > 0 {
		pick("--attachments", "--no-attachments", c.KeepAttach)
	}
	if c.NoTitle {
		out = append(out, "--title", "")
		for _, id := range c.KeepVideo {
			out = append(out, "--track-name", fmt.Sprintf("%d:", id))
		}
	}
	if c.NoTags {
		out = append(out, "--no-global-tags", "--no-track-tags")
	}
	return out
}

// Expected is how many of a file's subtitles must be found in the new one.
func (c *Clean) Expected(subs int) int {
	if c == nil {
		return subs
	}
	return min(subs, c.Subs) - c.DropSubs
}

// Left is what must be found of a file's posters and attachments in the new one.
func (c *Clean) Left(posters, attached int) (int, int) {
	if !c.Any() {
		return posters, attached
	}
	return posters - (c.DropPosters - c.OddPosters), attached - c.OddPosters - c.DropFonts
}

// ffmpegPicture: the attachments that ffmpeg shows as pictures; it compares the types letter by letter.
var ffmpegPicture = map[string]bool{"image/gif": true, "image/jpeg": true, "image/png": true, "image/tiff": true}

// Treat says what is wanted of the subtitles and of what is stuck to a file.
type Treat struct {
	Subs                      bool     // a choice is made among the subtitles
	Langs, Refused            []string // those that stay, in order; those that go
	Others                    bool     // a language of neither list stays
	NoSDH, NoForced, NoImages bool
	InOrder                   bool // they are put in the order of Langs
	Posters, Fonts            bool
	Title, Tags               bool
}

// PlanClean reads a file and works out what to leave out. languages: the subtitles that stay (nil = all of them).
// Subtitles without a language always stay; those of a commentary go.
func PlanClean(path string, languages []string, posters bool) (*Clean, error) {
	return PlanTreat(path, Treat{Subs: len(languages) > 0, Langs: languages, Posters: posters})
}

// PlanTreat is PlanClean with every choice.
func PlanTreat(path string, w Treat) (*Clean, error) {
	raw, err := identify(path)
	if err != nil {
		return nil, err
	}
	return planTreat([]byte(raw), w)
}

func planClean(raw []byte, languages []string, posters bool) (*Clean, error) {
	return planTreat(raw, Treat{Subs: len(languages) > 0, Langs: languages, Posters: posters})
}

type subSeen struct {
	id                  int
	lang                string
	sdh, forced, styled bool
	image               bool
	rank                int
}

var sdhName = regexp.MustCompile(`(?i)(^|[^a-z])(sdh|cc|hi|hearing|malentendants?|sourds?)($|[^a-z])`)

func isImageSub(codec string) bool {
	return strings.HasPrefix(codec, "S_HDMV") || strings.HasPrefix(codec, "S_VOBSUB") || strings.HasPrefix(codec, "S_DVBSUB") || strings.HasPrefix(codec, "S_IMAGE")
}

// chooseSubs is what stays among the subtitles. A language never loses its last complete one because of its sort.
func (w Treat) chooseSubs(l []subSeen) (keep []subSeen) {
	place := func(lang string) (int, bool) {
		for i, x := range w.Langs {
			if langs.Norm(x) == lang {
				return i, true
			}
		}
		if lang == "und" || lang == "" || lang == "mis" || lang == "mul" || lang == "zxx" {
			return len(w.Langs), true
		}
		refused := slices.ContainsFunc(w.Refused, func(x string) bool { return langs.Norm(x) == lang })
		return len(w.Langs) + 1, w.Others && !refused
	}
	byLang := map[string][]subSeen{}
	var order []string
	for _, s := range l {
		r, ok := place(s.lang)
		if !ok || s.forced && w.NoForced {
			continue
		}
		s.rank = r
		if s.forced {
			if !(s.image && w.NoImages) {
				keep = append(keep, s)
			}
			continue
		}
		if byLang[s.lang] == nil {
			order = append(order, s.lang)
		}
		byLang[s.lang] = append(byLang[s.lang], s)
	}
	for _, g := range order {
		all := byLang[g]
		left := slices.DeleteFunc(slices.Clone(all), func(s subSeen) bool { return s.sdh && w.NoSDH || s.image && w.NoImages })
		if len(left) == 0 {
			best := all[0]
			for _, s := range all[1:] {
				if best.image && !s.image {
					best = s
				}
			}
			left = []subSeen{best}
		}
		keep = append(keep, left...)
	}
	slices.SortFunc(keep, func(a, b subSeen) int { return a.id - b.id })
	return keep
}

func planTreat(raw []byte, w Treat) (*Clean, error) {
	var j struct {
		Container struct {
			P struct {
				Title string `json:"title"`
			} `json:"properties"`
		} `json:"container"`
		Tracks []struct {
			ID    int    `json:"id"`
			Type  string `json:"type"`
			Codec string `json:"codec"`
			P     struct {
				Lang   string `json:"language"`
				Name   string `json:"track_name"`
				Codec  string `json:"codec_id"`
				Talk   bool   `json:"flag_commentary"`
				SDH    bool   `json:"flag_hearing_impaired"`
				Forced bool   `json:"forced_track"`
			} `json:"properties"`
		} `json:"tracks"`
		Attachments []struct {
			ID   int    `json:"id"`
			Type string `json:"content_type"`
			Name string `json:"file_name"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal(raw, &j); err != nil {
		return nil, fmt.Errorf("%w: unreadable description: %v", ErrMux, err)
	}
	c := &Clean{NoTitle: w.Title, NoTags: w.Tags, Titled: j.Container.P.Title != ""}
	var seen []subSeen
	styled := false
	for _, t := range j.Tracks {
		switch t.Type {
		case "subtitles":
			c.Subs++
			s := subSeen{id: t.ID, lang: langs.Norm(t.P.Lang), sdh: t.P.SDH || sdhName.MatchString(t.P.Name), forced: t.P.Forced || forcedName.MatchString(t.P.Name),
				styled: strings.HasPrefix(t.P.Codec, "S_TEXT/ASS") || strings.HasPrefix(t.P.Codec, "S_TEXT/SSA"), image: isImageSub(t.P.Codec)}
			if w.Subs && (t.P.Talk || commentName.MatchString(t.P.Name)) {
				continue
			}
			seen = append(seen, s)
			styled = styled || s.styled
		case "video":
			id := strings.ToLower(t.Codec + " " + t.P.Codec)
			if w.Posters && len(c.KeepVideo) > 0 && (strings.Contains(id, "jpeg") || strings.Contains(id, "png")) {
				c.DropPosters++
				c.posterTrack = true
			} else {
				c.KeepVideo = append(c.KeepVideo, t.ID)
				c.Titled = c.Titled || t.P.Name != ""
			}
		}
	}
	if w.Subs {
		keep := w.chooseSubs(seen)
		styled = false
		for _, s := range keep {
			c.KeepSubs = append(c.KeepSubs, s.id)
			styled = styled || s.styled
		}
		c.DropSubs = c.Subs - len(keep)
		if w.InOrder {
			slices.SortStableFunc(keep, func(a, b subSeen) int { return a.rank - b.rank })
			var order []int
			for _, s := range keep {
				order = append(order, s.id)
			}
			if !slices.Equal(order, c.KeepSubs) {
				c.SubOrder = order
			}
		}
	}
	for _, a := range j.Attachments {
		switch {
		case w.Posters && strings.HasPrefix(strings.ToLower(a.Type), "image/"):
			c.DropPosters++
			c.posterFile = true
			if !ffmpegPicture[a.Type] {
				c.OddPosters++
			}
		case w.Fonts && !styled && (fontFile.MatchString(a.Type) || fontFile.MatchString(a.Name)):
			c.DropFonts++
		default:
			c.KeepAttach = append(c.KeepAttach, a.ID)
		}
	}
	return c, nil
}
