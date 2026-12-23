package engine

import (
	"regexp"
	"strings"

	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/releases"
)

var (
	reDVTagged = regexp.MustCompile(`(?i)\bP(7\.(FEL|MEL)|8\.1)\b`)
	reResWord  = regexp.MustCompile(`(?i)\b2160p\b`)
)

// withDVTag writes in a file name what was read in its Dolby Vision video (P7.FEL, P7.MEL, P8.1), and keeps the "FEL
// BAKED" claim of the release the video comes from. The words go right after "DV" (or after "2160p").
func withDVTag(title string, baked bool, v *media.Video) string {
	if title == "" || v == nil || v.DV == nil || v.DV.Profile == nil || v.Codec != "hevc" {
		return title
	}
	sep := " "
	if strings.Contains(title, ".") && !strings.Contains(title, " ") {
		sep = "."
	}
	var words []string
	switch p := *v.DV.Profile; {
	case p == 7 && v.DV.ELType != "":
		words = append(words, "P7."+strings.ToUpper(v.DV.ELType))
	case p == 8 && v.DV.Compat != nil && *v.DV.Compat == 1:
		words = append(words, "P8.1")
	}
	if reDVTagged.MatchString(title) {
		words = nil
	}
	if *v.DV.Profile != 7 && baked && !releases.IsFELBaked(title) {
		words = append(words, "FEL"+sep+"BAKED")
	}
	if len(words) == 0 {
		return title
	}
	loc := reDVWord.FindStringIndex(title)
	if loc == nil {
		loc = reResWord.FindStringIndex(title)
	}
	if loc == nil {
		return title
	}
	return title[:loc[1]] + sep + strings.Join(words, sep) + title[loc[1]:]
}
