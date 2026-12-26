package mux

import (
	"encoding/json"
	"fmt"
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
	posterTrack bool
	posterFile  bool
}

// Any says whether there is something to take out.
func (c *Clean) Any() bool { return c != nil && (c.DropSubs > 0 || c.DropPosters > 0) }

func (c *Clean) args() []string {
	if !c.Any() {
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
	if c.posterFile {
		pick("--attachments", "--no-attachments", c.KeepAttach)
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
	return posters - (c.DropPosters - c.OddPosters), attached - c.OddPosters
}

// ffmpegPicture: the attachments that ffmpeg shows as pictures; it compares the types letter by letter.
var ffmpegPicture = map[string]bool{"image/gif": true, "image/jpeg": true, "image/png": true, "image/tiff": true}

// PlanClean reads a file and works out what to leave out. languages: the subtitles that stay (nil = all of them).
// Subtitles without a language always stay; those of a commentary go.
func PlanClean(path string, languages []string, posters bool) (*Clean, error) {
	raw, err := identify(path)
	if err != nil {
		return nil, err
	}
	return planClean([]byte(raw), languages, posters)
}

func planClean(raw []byte, languages []string, posters bool) (*Clean, error) {
	var j struct {
		Tracks []struct {
			ID    int    `json:"id"`
			Type  string `json:"type"`
			Codec string `json:"codec"`
			P     struct {
				Lang  string `json:"language"`
				Name  string `json:"track_name"`
				Codec string `json:"codec_id"`
				Talk  bool   `json:"flag_commentary"`
			} `json:"properties"`
		} `json:"tracks"`
		Attachments []struct {
			ID   int    `json:"id"`
			Type string `json:"content_type"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal(raw, &j); err != nil {
		return nil, fmt.Errorf("%w: unreadable description: %v", ErrMux, err)
	}
	want := map[string]bool{"und": true, "": true, "mis": true, "mul": true, "zxx": true}
	for _, l := range languages {
		want[langs.Norm(l)] = true
	}
	c := &Clean{}
	for _, t := range j.Tracks {
		switch t.Type {
		case "subtitles":
			c.Subs++
			if len(languages) == 0 {
				continue
			}
			if want[langs.Norm(t.P.Lang)] && !t.P.Talk && !strings.Contains(strings.ToLower(t.P.Name), "comment") {
				c.KeepSubs = append(c.KeepSubs, t.ID)
			} else {
				c.DropSubs++
			}
		case "video":
			id := strings.ToLower(t.Codec + " " + t.P.Codec)
			if posters && len(c.KeepVideo) > 0 && (strings.Contains(id, "jpeg") || strings.Contains(id, "png")) {
				c.DropPosters++
				c.posterTrack = true
			} else {
				c.KeepVideo = append(c.KeepVideo, t.ID)
			}
		}
	}
	for _, a := range j.Attachments {
		if posters && strings.HasPrefix(strings.ToLower(a.Type), "image/") {
			c.DropPosters++
			c.posterFile = true
			if !ffmpegPicture[a.Type] {
				c.OddPosters++
			}
		} else {
			c.KeepAttach = append(c.KeepAttach, a.ID)
		}
	}
	return c, nil
}
