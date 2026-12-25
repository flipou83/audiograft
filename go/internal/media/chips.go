package media

import (
	"context"
	"embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// What each graphics chip can read. Nobody has to know its model: it is given a tiny film of each kind, with the very
// command the checks use.

//go:embed chips/*.mkv
var chipFilms embed.FS

// Kinds of pictures the films are made of: codec and depth.
var Kinds = []string{"h264_8", "h264_10", "hevc_8", "hevc_10", "av1_8", "av1_10"}

// KindOf names the kind of a picture ("" = a rare one, 4:2:2 for example: left to the processor).
func KindOf(v *Video) string {
	if v == nil {
		return ""
	}
	switch v.PixFmt {
	case "yuv420p", "yuvj420p":
		return v.Codec + "_8"
	case "yuv420p10le":
		return v.Codec + "_10"
	}
	return ""
}

const nvidia = "cuda" // an NVIDIA card is not used through /dev/dri

var (
	renderNodes = "/dev/dri/renderD*"
	nvidiaNode  = "/dev/nvidia0"
	drmClass    = "/sys/class/drm"
)

// Chip is a graphics chip of this machine.
type Chip struct {
	Device string          `json:"device"`
	Name   string          `json:"name"`
	OK     bool            `json:"ok"`
	Why    string          `json:"why,omitempty"` // why it does not work
	Reads  map[string]bool `json:"reads"`
}

// Chips lists the graphics chips given to this program, and what each one reads.
func Chips() []Chip {
	out := []Chip{}
	for _, d := range chipDevices() {
		c := Chip{Device: d, Name: chipName(d), Why: GPUWorks(d)}
		if c.OK = c.Why == ""; c.OK {
			c.Reads = chipReads(d)
		}
		out = append(out, c)
	}
	return out
}

func chipDevices() []string {
	l, _ := filepath.Glob(renderNodes)
	sort.Strings(l)
	if _, err := os.Stat(nvidiaNode); err == nil {
		l = append(l, nvidia)
	}
	return l
}

func chipName(device string) string {
	if device == nvidia {
		return "NVIDIA"
	}
	v, _ := os.ReadFile(filepath.Join(drmClass, filepath.Base(device), "device", "vendor"))
	return map[string]string{"0x8086": "Intel", "0x1002": "AMD", "0x10de": "NVIDIA"}[strings.TrimSpace(string(v))]
}

// ChipFor picks the chip that reads this picture ("" = none does): the preferred one if it can, else any other.
func ChipFor(v *Video, preferred string) string {
	kind := KindOf(v)
	if kind == "" || preferred == "" {
		return ""
	}
	for _, d := range append([]string{preferred}, chipDevices()...) {
		if GPUWorks(d) != "" {
			continue
		}
		r := chipReads(d)
		if len(r) == 0 && d == preferred && GPUReads(v) || r[kind] { // (nothing learned: what most chips can do)
			return d
		}
	}
	return ""
}

var (
	readsMu sync.Mutex
	reads   = map[string]map[string]bool{}
)

// chipReads tries the chip on each kind of film, once.
func chipReads(device string) map[string]bool {
	readsMu.Lock()
	defer readsMu.Unlock()
	if r, ok := reads[device]; ok {
		return r
	}
	r := map[string]bool{}
	dir, err := os.MkdirTemp("", "audiograft-chip")
	if err != nil {
		return r
	}
	defer os.RemoveAll(dir)
	for _, k := range Kinds {
		b, err := chipFilms.ReadFile("chips/" + k + ".mkv")
		p := filepath.Join(dir, k+".mkv")
		if err != nil || os.WriteFile(p, b, 0o600) != nil {
			continue
		}
		if chipTry(device, p) {
			r[k] = true
		}
	}
	reads[device] = r
	return r
}

var chipTry = func(device, film string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	args := append(chipArgs(device), "-v", "error", "-nostdin", "-progress", "pipe:1", "-i", film, "-map", "0:v:0", "-f", "null", "-")
	out, err := exec.CommandContext(ctx, SystemFFmpeg, args...).CombinedOutput()
	m := framesRead.FindAllStringSubmatch(string(out), -1)
	if err != nil || refused.Match(out) || len(m) == 0 {
		return false
	}
	n, _ := strconv.Atoi(m[len(m)-1][1])
	return n >= 20 // of 24
}

var framesRead = regexp.MustCompile(`(?m)^frame=\s*(\d+)`)

// chipArgs makes ffmpeg decode with this chip, and leave the pictures there.
func chipArgs(device string) []string {
	if device == nvidia {
		return []string{"-hwaccel", "cuda", "-hwaccel_output_format", "cuda"}
	}
	return []string{"-hwaccel", "vaapi", "-hwaccel_device", device, "-hwaccel_output_format", "vaapi"}
}

// ProcessorSpeed says how many times faster than normal the processor reads a 1080p film (HEVC, 10 bits), all its cores
// together.
func ProcessorSpeed() (float64, error) {
	b, err := chipFilms.ReadFile("chips/hevc_10.mkv")
	if err != nil {
		return 0, err
	}
	f, err := os.CreateTemp("", "audiograft-cpu*.mkv")
	if err != nil {
		return 0, err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return 0, err
	}
	const loops = 120 // two minutes of film
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	t0 := time.Now()
	out, err := exec.CommandContext(ctx, Exe("ffmpeg"), "-v", "error", "-nostdin", "-stream_loop", strconv.Itoa(loops-1), "-i", f.Name(), "-f", "null", "-").CombinedOutput()
	if err != nil {
		return 0, fmt.Errorf("%w: %s", ErrMedia, trimTo(strings.TrimSpace(string(out)), 160))
	}
	return loops / time.Since(t0).Seconds() / 9, nil // (the film of the test has nine times fewer points)
}
