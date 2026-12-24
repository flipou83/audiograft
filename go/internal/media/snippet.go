package media

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

// Snippet writes a short moment of a sound track as a small WAV file (16 kHz, one channel). The voices are in the
// centre of a surround track: only that channel is taken when there is one.
func Snippet(path string, ordinal int, start, secs float64, channels int, out string) error {
	args := func(filter ...string) []string {
		a := append([]string{"-v", "error", "-nostdin", "-y", "-ss", strconv.FormatFloat(start, 'f', 2, 64), "-t", strconv.FormatFloat(secs, 'f', 2, 64),
			"-i", path, "-map", fmt.Sprintf("0:a:%d", ordinal), "-vn"}, filter...)
		return append(a, "-ac", "1", "-ar", "16000", "-c:a", "pcm_s16le", "-bitexact", out)
	}
	if channels >= 6 {
		if _, _, err := run(3*time.Minute, "ffmpeg", args("-af", "pan=mono|c0=FC")...); err == nil && size(out) > 1000 {
			return nil
		}
	}
	if _, se, err := run(3*time.Minute, "ffmpeg", args()...); err != nil || size(out) <= 1000 {
		return fmt.Errorf("%w: no sound there: %s", ErrMedia, trimTo(se, 100))
	}
	return nil
}

func size(p string) int64 {
	if fi, err := os.Stat(p); err == nil {
		return fi.Size()
	}
	return 0
}
