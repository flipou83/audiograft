package media

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var reEL = regexp.MustCompile(`Profiles?:[^\n]*?\b7 \(([^)]*)\)`)

// elTypeOf reads dovi_tool's summary: "fel" when a full enhancement layer is there, "mel" when it is the minimal one,
// "" when the text says neither.
func elTypeOf(summary string) string {
	m := reEL.FindStringSubmatch(summary)
	switch {
	case m == nil:
		return ""
	case strings.Contains(m[1], "FEL"):
		return "fel"
	case strings.Contains(m[1], "MEL"):
		return "mel"
	}
	return ""
}

// felOrMEL looks inside a profile 7 video: the first frames are copied out (nothing is re-encoded) and dovi_tool reads
// their Dolby Vision data. "" when it cannot be told (no dovi_tool, unreadable file): never a guess.
func felOrMEL(path string, stream int) string {
	dir, err := os.MkdirTemp("", "dovi-*")
	if err != nil {
		return ""
	}
	defer os.RemoveAll(dir)
	hevc, rpu := filepath.Join(dir, "v.hevc"), filepath.Join(dir, "rpu.bin")
	if _, _, err := run(5*time.Minute, "ffmpeg", "-v", "error", "-nostdin", "-i", path, "-map", "0:"+strconv.Itoa(stream),
		"-c", "copy", "-bsf:v", "hevc_mp4toannexb", "-frames:v", "240", "-f", "hevc", hevc); err != nil {
		return ""
	}
	if _, _, err := run(2*time.Minute, "dovi_tool", "extract-rpu", hevc, "-o", rpu); err != nil {
		return ""
	}
	out, _, err := run(time.Minute, "dovi_tool", "info", "-i", rpu, "--summary")
	if err != nil {
		return ""
	}
	return elTypeOf(out)
}
