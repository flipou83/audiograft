package media

import (
	"bufio"
	"bytes"
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Progress is told how far a long reading is (0 to 1). It is called by the goroutine that asked for the reading, so it
// may stop the work by panicking (that is how "Cancel" works): the program being run is then ended.
type Progress func(frac float64)

// runProgress is run() for ffmpeg, telling how far the reading is when the length of the film (seconds) is known.
func runProgress(timeout time.Duration, dur float64, cb Progress, args ...string) (string, string) {
	if cb == nil || dur <= 0 {
		out, stderr, _ := run(timeout, "ffmpeg", args...)
		return out, stderr
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, Exe("ffmpeg"), append([]string{"-progress", "pipe:2", "-nostats"}, args...)...)
	var out, errText bytes.Buffer
	cmd.Stdout = &out
	pipe, err := cmd.StderrPipe()
	if err != nil {
		return "", err.Error()
	}
	if err := cmd.Start(); err != nil {
		return "", err.Error()
	}
	done := false
	defer func() {
		if !done {
			cancel()
			_ = cmd.Wait()
		}
	}()
	sc := bufio.NewScanner(pipe)
	for sc.Scan() {
		line := sc.Text()
		if v, ok := strings.CutPrefix(line, "out_time_us="); ok {
			if us, e := strconv.ParseFloat(v, 64); e == nil && us > 0 {
				cb(min(1, us/1e6/dur))
			}
		} else if strings.Contains(line, "Input stream #") { // the count of what was read comes last: never cut
			errText.WriteString(line + "\n")
		} else if i := strings.IndexByte(line, '='); (i < 0 || strings.Contains(line[:i], " ")) && errText.Len() < 4000 {
			errText.WriteString(line + "\n")
		}
	}
	_ = cmd.Wait()
	done = true
	return out.String(), errText.String()
}
