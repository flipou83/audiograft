package engine

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	reNFOBaked = regexp.MustCompile(`(?i)\bfel\b[^\n.]{0,30}\bbaked?\b|\bbaked?\b[^\n.]{0,12}\bfel\b`)
	reNFONot   = regexp.MustCompile(`(?i)\b(not|no|never|without)\b[^\n.]{0,20}\bbaked?\b`)
)

// nfoSaysBaked looks at the release note (.nfo) that came with a video file: many releases say there, and not in their
// name, that the FEL was merged into the picture. Only the note of the same name, or the only note of a folder.
func nfoSaysBaked(video string) bool {
	if video == "" {
		return false
	}
	p := strings.TrimSuffix(video, filepath.Ext(video)) + ".nfo"
	if _, err := os.Stat(p); err != nil {
		var found []string
		entries, _ := os.ReadDir(filepath.Dir(video))
		videos := 0
		for _, e := range entries {
			switch strings.ToLower(filepath.Ext(e.Name())) {
			case ".nfo":
				found = append(found, filepath.Join(filepath.Dir(video), e.Name()))
			case ".mkv", ".mp4", ".m2ts":
				videos++
			}
		}
		if len(found) != 1 || videos != 1 {
			return false
		}
		p = found[0]
	}
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 256<<10))
	return err == nil && reNFOBaked.Match(b) && !reNFONot.Match(b)
}
