package media

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Integrity check: the whole film is read and decoded, and nothing is written. A damaged file gives errors, or stops
// before its end.

// SystemFFmpeg is the ffmpeg of the system: the recent one kept in /config is a static build, which cannot use the
// graphics chip.
var SystemFFmpeg = "/usr/bin/ffmpeg"

// IntegrityResult is what the check found. State: ok | slight (a glitch or two: the film is fine to watch) | damaged.
type IntegrityResult struct {
	State  string
	Detail string
	GPU    bool // the graphics chip did the work
}

// GPUReads says whether the graphics chip can decode this picture. AV1 is left to the processor (chips before 2021
// cannot read it), as are the rare 10-bit H.264 and 4:2:2 / 4:4:4 pictures.
func GPUReads(v *Video) bool {
	if v == nil {
		return false
	}
	switch v.Codec {
	case "h264":
		return v.PixFmt == "yuv420p" || v.PixFmt == "yuvj420p"
	case "hevc":
		return v.PixFmt == "yuv420p" || v.PixFmt == "yuv420p10le"
	}
	return false
}

// InstallGPUDriver adds the driver of the graphics chip when the image is an older one that lacks it (set in main).
var InstallGPUDriver func()

var (
	gpuMu   sync.Mutex
	gpuSeen = map[string]string{} // device -> why it cannot be used ("" = it works)
	gpuAt   = map[string]time.Time{}
)

// GPUWorks tries the graphics chip on a tiny picture. "" = it works, otherwise the reason. Asked again every hour.
func GPUWorks(device string) string {
	gpuMu.Lock()
	defer gpuMu.Unlock()
	if at, ok := gpuAt[device]; ok && time.Since(at) < time.Hour {
		return gpuSeen[device]
	}
	why := ""
	if _, err := os.Stat(device); err == nil && InstallGPUDriver != nil {
		InstallGPUDriver()
	}
	if _, err := os.Stat(device); err != nil {
		why = "the graphics chip is not passed to the container (" + device + ")"
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, SystemFFmpeg, "-v", "error", "-nostdin", "-init_hw_device", "vaapi=v:"+device, "-f", "lavfi",
			"-i", "color=s=640x360:d=0.1", "-vf", "format=nv12,hwupload", "-filter_hw_device", "v", "-f", "null", "-").CombinedOutput()
		if err != nil {
			why = "the graphics chip does not answer: " + trimTo(strings.TrimSpace(string(out)), 160)
		}
	}
	gpuSeen[device], gpuAt[device] = why, time.Now()
	return why
}

func trimTo(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// harmless are messages that say nothing about the content: time stamps, containers, repeated lines.
var harmless = regexp.MustCompile(`(?i)non.?monoton|deprecated|last message repeated|queue input is backward|timestamps are unset|unknown-sized|invalid dts|dts .* out of order|application provided|estimating duration|starting new cluster`)

// glitches turns the times of the errors into moments: errors within two seconds are one and the same damage. What
// comes in the first second is left out: many films begin in the middle of a group of pictures.
func glitches(times []float64) (n int, first float64) {
	last := math.Inf(-1)
	for _, t := range times {
		if t < 1 {
			continue
		}
		if t-last > 2 {
			n++
			if n == 1 {
				first = t
			}
		}
		last = t
	}
	return n, first
}

func judge(times []float64, end, dur float64, sample string) IntegrityResult {
	if miss := dur - end; dur > 0 && miss > math.Max(20, dur/100) {
		return IntegrityResult{State: "damaged", Detail: fmt.Sprintf("the film stops at %s instead of %s", clock(end), clock(dur))}
	}
	n, first := glitches(times)
	switch {
	case n == 0:
		return IntegrityResult{State: "ok"}
	case n < 3:
		return IntegrityResult{State: "slight", Detail: fmt.Sprintf("%d small glitch(es), the first at %s: %s", n, clock(first), sample)}
	}
	return IntegrityResult{State: "damaged", Detail: fmt.Sprintf("%d damaged places, the first at %s: %s", n, clock(first), sample)}
}

func clock(s float64) string {
	t := int(s)
	return fmt.Sprintf("%d:%02d:%02d", t/3600, t/60%60, t%60)
}

// CheckOptions of CheckIntegrity.
type CheckOptions struct {
	Device string // graphics chip to use ("" = the processor)
	Audio  []int  // only these audio tracks, and no picture (nil = everything)
	Stop   func() bool
}

// CheckIntegrity reads and decodes a file. An error seen by the graphics chip is confirmed with the processor before the
// file is called damaged: some chips stumble over perfectly good films.
func CheckIntegrity(path string, mi *Info, o CheckOptions, cb Progress) (IntegrityResult, error) {
	if o.Device != "" && o.Audio == nil {
		r, err := decodeAll(path, mi, o, cb)
		if err != nil || r.State == "ok" {
			r.GPU = true
			return r, err
		}
		o.Device = ""
	}
	return decodeAll(path, mi, o, cb)
}

// QuickCheck decodes only the first and the last twenty seconds. It finds a file cut short, an empty end, a wrong header;
// not a damage in the middle.
func QuickCheck(path string, mi *Info) (IntegrityResult, error) {
	end, err := VideoEnd(path, mi.Duration)
	if err != nil {
		if _, e := os.Stat(path); e != nil {
			return IntegrityResult{}, e
		}
		return IntegrityResult{State: "damaged", Detail: "its picture cannot be read to the end"}, nil
	}
	if miss := mi.Duration - end; miss > math.Max(20, mi.Duration/100) {
		return IntegrityResult{State: "damaged", Detail: fmt.Sprintf("the film stops at %s instead of %s", clock(end), clock(mi.Duration))}, nil
	}
	bad, sample := 0, ""
	for _, from := range []float64{0, math.Max(0, end-20)} {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		var out, prog bytes.Buffer
		cmd := exec.CommandContext(ctx, "nice", "-n", "19", Exe("ffmpeg"), "-threads", "2", "-v", "error", "-nostdin", "-progress", "pipe:1", "-ss", strconv.FormatFloat(from, 'f', 3, 64),
			"-i", path, "-t", "20", "-map", "0:v:0", "-map", "0:a?", "-fps_mode", "passthrough", "-f", "null", "-")
		cmd.Stdout, cmd.Stderr = &prog, &out
		err := cmd.Run()
		late := ctx.Err() != nil
		cancel()
		if _, e := os.Stat(path); e != nil {
			return IntegrityResult{}, e
		}
		if late {
			return IntegrityResult{}, fmt.Errorf("%w: the check took too long", ErrMedia)
		}
		if err != nil && from == 0 && out.Len() == 0 {
			return IntegrityResult{}, fmt.Errorf("%w: the check could not run (%v)", ErrMedia, err)
		}
		n := 0
		for _, l := range strings.Split(out.String(), "\n") {
			if l = strings.TrimSpace(l); l != "" && !harmless.MatchString(l) {
				n++
				if sample == "" {
					sample = trimTo(l, 140)
				}
			}
		}
		// a seek can land inside a group of pictures: a few complaints are normal
		frames := 0
		if i := strings.LastIndex(prog.String(), "frame="); i >= 0 {
			_, _ = fmt.Sscanf(prog.String()[i:], "frame=%d", &frames)
		}
		want := 0.0
		if mi.Video != nil {
			var a, b float64
			if n, _ := fmt.Sscanf(mi.Video.FPS, "%f/%f", &a, &b); n == 2 && b > 0 {
				want = math.Min(20, end-from) * a / b
			}
		}
		if n > 40 || (err != nil && n > 0) || (n > 0 && float64(frames) < want*0.7) {
			if sample == "" {
				sample = "pictures are missing"
			}
			bad++
		}
	}
	if bad > 0 {
		return IntegrityResult{State: "damaged", Detail: "the start or the end cannot be read: " + sample}, nil
	}
	return IntegrityResult{State: "ok"}, nil
}

// stallAfter: a decoder that shows no new picture for so long is stopped, so that it never holds the line.
var stallAfter = 15 * time.Minute

// ErrStopped means the check was interrupted on purpose: nothing is known of the file.
var ErrStopped = fmt.Errorf("%w: stopped", ErrMedia)

func decodeAll(path string, mi *Info, o CheckOptions, cb Progress) (IntegrityResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Hour)
	defer cancel()
	// nice: the check gives way to everything else on the machine
	args := []string{"-n", "19"}
	if o.Device != "" {
		args = append(args, SystemFFmpeg, "-hwaccel", "vaapi", "-hwaccel_device", o.Device, "-hwaccel_output_format", "vaapi")
	} else {
		args = append(args, Exe("ffmpeg"), "-threads", "2")
	}
	args = append(args, "-v", "error", "-nostdin", "-progress", "pipe:2", "-stats_period", "0.1", "-nostats", "-i", path)
	if o.Audio == nil {
		args = append(args, "-map", "0:v:0", "-map", "0:a?")
	} else {
		for _, a := range o.Audio {
			args = append(args, "-map", fmt.Sprintf("0:a:%d", a))
		}
	}
	cmd := exec.CommandContext(ctx, "nice", append(args, "-f", "null", "-")...)
	pipe, err := cmd.StderrPipe()
	if err != nil {
		return IntegrityResult{}, err
	}
	if err := cmd.Start(); err != nil {
		return IntegrityResult{}, err
	}
	done := false
	defer func() { // the caller may stop the work by panicking
		if !done {
			cancel()
			_ = cmd.Wait()
		}
	}()
	var times []float64
	var end float64
	sample := ""
	sc := bufio.NewScanner(pipe)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	var stalled atomic.Bool
	idle := time.AfterFunc(stallAfter, func() { stalled.Store(true); cancel() })
	defer idle.Stop()
	for sc.Scan() {
		line := sc.Text()
		if v, ok := strings.CutPrefix(line, "out_time_us="); ok {
			if us, e := strconv.ParseFloat(v, 64); e == nil && us > 0 {
				if us/1e6 > end {
					idle.Reset(stallAfter)
				}
				end = us / 1e6
				if cb != nil && mi.Duration > 0 {
					cb(min(1, end/mi.Duration))
				}
			}
			if o.Stop != nil && o.Stop() {
				return IntegrityResult{}, ErrStopped
			}
			continue
		}
		if i := strings.IndexByte(line, '='); (i >= 0 && !strings.Contains(line[:i], " ")) || strings.TrimSpace(line) == "" || harmless.MatchString(line) {
			continue
		}
		if len(times) < 100000 {
			times = append(times, end)
		}
		if end >= 1 && sample == "" {
			sample = trimTo(line, 140)
		}
	}
	err = cmd.Wait()
	done = true
	DropCache(path)
	if _, e := os.Stat(path); e != nil {
		return IntegrityResult{}, e // the file went away: that says nothing about its content
	}
	if ctx.Err() != nil {
		if stalled.Load() {
			return IntegrityResult{}, fmt.Errorf("%w: the check stopped moving (graphics chip or disk)", ErrMedia)
		}
		return IntegrityResult{}, fmt.Errorf("%w: the check took too long", ErrMedia)
	}
	if err != nil && end == 0 {
		return IntegrityResult{}, fmt.Errorf("%w: the check could not run (%v) %s", ErrMedia, err, sample)
	}
	return judge(times, end, mi.Duration, sample), nil
}
