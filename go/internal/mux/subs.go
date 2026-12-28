package mux

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/flipou83/audiograft/internal/langs"
	"github.com/flipou83/audiograft/internal/media"
)

// Sub is a subtitle track of a file.
type Sub struct {
	ID     int    `json:"id"` // mkvmerge's number
	Lang   string `json:"lang"`
	Forced bool   `json:"forced,omitempty"`
	Styled bool   `json:"styled,omitempty"` // ASS/SSA: drawn with the fonts attached to its file
	// Unsaid: it holds only the few lines a dub does not translate, but the file does not say so: players do not show it by themselves.
	Unsaid bool `json:"unsaid,omitempty"`
	Number int  `json:"number,omitempty"` // of the track, as mkvpropedit counts
	lines  int
}

// SubDonor is a file that lends subtitles.
type SubDonor struct {
	Path    string
	IDs     []int
	DelayMs float64
	Scale   *[2]int
	Fonts   []int // attachments that go with them
	Forced  []int // among them, those to be marked as the lines a dub does not translate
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
		if slices.Contains(d.Forced, id) {
			out = append(out, "--forced-display-flag", fmt.Sprintf("%d:1", id))
		}
	}
	return append(out, d.Path)
}

var (
	forcedName  = regexp.MustCompile(`(?i)forc[ée]`)
	fontFile    = regexp.MustCompile(`(?i)font|truetype|opentype|\.(ttf|otf|ttc|woff2?)$`)
	commentName = regexp.MustCompile(`(?i)comment`)
)

// fewLines finds the subtitles that hold a few lines only, beside others of the same language that hold them all.
func fewLines(l []Sub) {
	most := map[string]int{}
	for _, s := range l {
		most[s.Lang] = max(most[s.Lang], s.lines)
	}
	for i := range l {
		if s := &l[i]; !s.Forced && s.lines > 0 && most[s.Lang] >= 300 && s.lines*5 <= most[s.Lang] {
			s.Forced, s.Unsaid = true, true
		}
	}
}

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
				Number int    `json:"number"`
				Lines  int    `json:"num_index_entries"` // each line of a subtitle has its place in the index
			} `json:"properties"`
		} `json:"tracks"`
	}
	if err := json.Unmarshal([]byte(raw), &j); err != nil {
		return nil, fmt.Errorf("%w: unreadable description: %v", ErrMux, err)
	}
	var out []Sub
	for _, t := range j.Tracks {
		if t.Type == "subtitles" && !t.P.Talk && !commentName.MatchString(t.P.Name) {
			s := Sub{ID: t.ID, Lang: langs.Norm(t.P.Lang), Forced: t.P.Forced, Styled: strings.HasPrefix(t.P.Codec, "S_TEXT/ASS") || strings.HasPrefix(t.P.Codec, "S_TEXT/SSA"), Number: t.P.Number, lines: t.P.Lines}
			if !s.Forced && forcedName.MatchString(t.P.Name) {
				s.Forced, s.Unsaid = true, true
			}
			out = append(out, s)
		}
	}
	fewLines(out)
	return out, nil
}

// TextSub is a subtitle that can be written as a simple text.
type TextSub struct {
	ID          int // as ffmpeg counts the subtitles
	Lang        string
	SDH, Forced bool
}

// TextSubtitles are the subtitles of a film that hold text (not pictures), without those of a commentary.
func TextSubtitles(path string) (out []TextSub, err error) {
	raw, err := identify(path)
	if err != nil {
		return nil, err
	}
	var j struct {
		Tracks []struct {
			Type string `json:"type"`
			P    struct {
				Lang   string `json:"language"`
				Name   string `json:"track_name"`
				Codec  string `json:"codec_id"`
				Talk   bool   `json:"flag_commentary"`
				SDH    bool   `json:"flag_hearing_impaired"`
				Forced bool   `json:"forced_track"`
			} `json:"properties"`
		} `json:"tracks"`
	}
	if err := json.Unmarshal([]byte(raw), &j); err != nil {
		return nil, fmt.Errorf("%w: unreadable description: %v", ErrMux, err)
	}
	n := -1
	for _, t := range j.Tracks {
		if t.Type != "subtitles" {
			continue
		}
		n++
		if !strings.HasPrefix(t.P.Codec, "S_TEXT") || t.P.Talk || commentName.MatchString(t.P.Name) {
			continue
		}
		out = append(out, TextSub{ID: n, Lang: langs.Norm(t.P.Lang), SDH: t.P.SDH || sdhName.MatchString(t.P.Name), Forced: t.P.Forced || forcedName.MatchString(t.P.Name)})
	}
	return out, nil
}

// Extract writes subtitles in files of their own (.srt), all in one reading of the film.
func Extract(path string, to map[int]string) error {
	args := []string{"-nostdin", "-v", "error", "-n", "-i", path}
	for _, id := range slices.Sorted(maps.Keys(to)) {
		args = append(args, "-map", fmt.Sprintf("0:s:%d", id), "-c:s", "srt", "-f", "srt", to[id])
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()
	b, err := exec.CommandContext(ctx, media.Exe("ffmpeg"), args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("ffmpeg: %v %s", err, trunc(strings.TrimSpace(string(b)), 200))
	}
	return nil
}
