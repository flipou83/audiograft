package mux

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"

	"github.com/flipou83/audiograft/internal/langs"
)

// Sub is a subtitle track of a file.
type Sub struct {
	ID     int    `json:"id"` // mkvmerge's number
	Lang   string `json:"lang"`
	Forced bool   `json:"forced,omitempty"`
}

// SubDonor is a file that lends subtitles.
type SubDonor struct {
	Path    string
	IDs     []int
	DelayMs float64
	Scale   *[2]int
}

func (d SubDonor) args() []string {
	if len(d.IDs) == 0 {
		return nil
	}
	out := []string{"--no-video", "--no-audio", "--no-buttons", "--no-attachments", "--no-chapters", "--no-global-tags", "--no-track-tags",
		"--subtitle-tracks", joinInts(d.IDs)}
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
	commentName = regexp.MustCompile(`(?i)comment`)
)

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
			} `json:"properties"`
		} `json:"tracks"`
	}
	if err := json.Unmarshal([]byte(raw), &j); err != nil {
		return nil, fmt.Errorf("%w: unreadable description: %v", ErrMux, err)
	}
	var out []Sub
	for _, t := range j.Tracks {
		if t.Type == "subtitles" && !commentName.MatchString(t.P.Name) {
			out = append(out, Sub{t.ID, langs.Norm(t.P.Lang), t.P.Forced || forcedName.MatchString(t.P.Name)})
		}
	}
	return out, nil
}
