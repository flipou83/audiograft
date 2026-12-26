package mux

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"

	"github.com/flipou83/audiograft/internal/langs"
)

// Sub is a subtitle track of a file.
type Sub struct {
	ID     int    `json:"id"` // mkvmerge's number
	Lang   string `json:"lang"`
	Forced bool   `json:"forced,omitempty"`
	Styled bool   `json:"styled,omitempty"` // ASS/SSA: drawn with the fonts attached to its file
}

// SubDonor is a file that lends subtitles.
type SubDonor struct {
	Path    string
	IDs     []int
	DelayMs float64
	Scale   *[2]int
	Fonts   []int // attachments that go with them
}

func (d SubDonor) args() []string {
	if len(d.IDs) == 0 {
		return nil
	}
	fonts := []string{"--no-attachments"}
	if len(d.Fonts) > 0 {
		fonts = []string{"--attachments", joinInts(d.Fonts)}
	}
	out := append([]string{"--no-video", "--no-audio", "--no-buttons"}, fonts...)
	out = append(out, "--no-chapters", "--no-global-tags", "--no-track-tags", "--subtitle-tracks", joinInts(d.IDs))
	for _, id := range d.IDs {
		sync := fmt.Sprintf("%d:%d", id, int(math.RoundToEven(d.DelayMs)))
		if d.Scale != nil {
			sync += fmt.Sprintf(",%d/%d", d.Scale[0], d.Scale[1])
		}
		out = append(out, "--sync", sync)
	}
	return append(out, d.Path)
}

var (
	forcedName  = regexp.MustCompile(`(?i)forc[ée]`)
	fontFile    = regexp.MustCompile(`(?i)font|truetype|opentype|\.(ttf|otf|ttc|woff2?)$`)
	commentName = regexp.MustCompile(`(?i)comment`)
)

// Fonts are the numbers of the fonts attached to a file.
func Fonts(path string) (out []int) {
	raw, err := identify(path)
	if err != nil {
		return nil
	}
	var j struct {
		Attachments []struct {
			ID   int    `json:"id"`
			Type string `json:"content_type"`
			Name string `json:"file_name"`
		} `json:"attachments"`
	}
	_ = json.Unmarshal([]byte(raw), &j)
	for _, a := range j.Attachments {
		if fontFile.MatchString(a.Type) || fontFile.MatchString(a.Name) {
			out = append(out, a.ID)
		}
	}
	return out
}

// Subtitles lists the subtitles of a file, without those of a commentary.
func Subtitles(path string) ([]Sub, error) {
	raw, err := identify(path)
	if err != nil {
		return nil, err
	}
	var j struct {
		Tracks []struct {
			ID   int    `json:"id"`
			Type string `json:"type"`
			P    struct {
				Lang   string `json:"language"`
				Name   string `json:"track_name"`
				Forced bool   `json:"forced_track"`
				Codec  string `json:"codec_id"`
				Talk   bool   `json:"flag_commentary"`
			} `json:"properties"`
		} `json:"tracks"`
	}
	if err := json.Unmarshal([]byte(raw), &j); err != nil {
		return nil, fmt.Errorf("%w: unreadable description: %v", ErrMux, err)
	}
	var out []Sub
	for _, t := range j.Tracks {
		if t.Type == "subtitles" && !t.P.Talk && !commentName.MatchString(t.P.Name) {
			out = append(out, Sub{t.ID, langs.Norm(t.P.Lang), t.P.Forced || forcedName.MatchString(t.P.Name), strings.HasPrefix(t.P.Codec, "S_TEXT/ASS") || strings.HasPrefix(t.P.Codec, "S_TEXT/SSA")})
		}
	}
	return out, nil
}
