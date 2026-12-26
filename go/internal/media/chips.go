package media

import (
	"context"
	"embed"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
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
	Model  string          `json:"model,omitempty"`
	Lacks  []string        `json:"lacks,omitempty"` // what its model should read, and the test could not
}

// Chips lists the graphics chips given to this program, and what each one reads.
func Chips() []Chip {
	out := []Chip{}
	for _, d := range chipDevices() {
		c := Chip{Device: d, Name: chipName(d), Why: GPUWorks(d)}
		if c.OK = c.Why == ""; c.OK {
			c.Reads = chipReads(d)
		}
		vendor, id := chipID(d)
		c.Model = modelName(vendor, id)
		if should := expected(vendor, id); c.OK {
			for _, k := range Kinds {
				if should[k] && !c.Reads[k] {
					c.Lacks = append(c.Lacks, k)
				}
			}
		}
		out = append(out, c)
	}
	return out
}

func chipDevices() []string {
	l, _ := filepath.Glob(renderNodes)
	sort.Strings(l)
	if _, err := os.Stat(nvidiaNode); err == nil {
		l = slices.DeleteFunc(l, func(d string) bool { v, _ := chipID(d); return v == "10de" }) // the same card, twice
		l = append(l, nvidia)
	}
	return l
}

func chipName(device string) string {
	if device == nvidia {
		return "NVIDIA"
	}
	v, _ := chipID(device)
	return map[string]string{"8086": "Intel", "1002": "AMD", "10de": "NVIDIA"}[v]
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
		if _, no := refusals.Load(d + kind); no {
			continue
		}
		if tryIt[kind] { // no film of this kind to try beforehand: the chip gets the real one, and says at once if it cannot
			return d
		}
		r := chipReads(d)
		if len(r) == 0 && d == preferred { // nothing learned: what its maker says, or what most chips can do
			if should := expected(chipID(d)); should[kind] || should == nil && GPUReads(v) {
				return d
			}
		}
		if r[kind] {
			return d
		}
	}
	return ""
}

// tryIt are the kinds of the old discs and of the web that most chips read, though no small film of them is kept here.
var tryIt = map[string]bool{"mpeg2video_8": true, "vc1_8": true, "vp9_8": true, "vp9_10": true}

var refusals sync.Map // device + kind -> the chip said no to a real film of this kind

func chipRefused(device string, v *Video) {
	if k := KindOf(v); k != "" {
		refusals.Store(device+k, true)
	}
}

var (
	readsMu sync.Mutex
	reads   = map[string]map[string]bool{}
	readsAt = map[string]time.Time{}

	readsAgain = 10 * time.Minute
)

// chipReads tries the chip on each kind of film, once. What its maker says it reads and the test did not is tried again
// later: at a busy moment a test can fail, and every film of that kind would then be left to the processor.
func chipReads(device string) map[string]bool {
	readsMu.Lock()
	defer readsMu.Unlock()
	should := expected(chipID(device))
	r, ok := reads[device]
	if ok && (time.Since(readsAt[device]) < readsAgain || !slices.ContainsFunc(Kinds, func(k string) bool { return should[k] && !r[k] })) {
		return r
	}
	r = maps.Clone(r) // (another film may be looking at it)
	if r == nil {
		r = map[string]bool{}
	}
	dir, err := os.MkdirTemp("", "audiograft-chip")
	if err != nil {
		return r
	}
	defer os.RemoveAll(dir)
	for _, k := range Kinds {
		if r[k] || ok && !should[k] {
			continue
		}
		b, err := chipFilms.ReadFile("chips/" + k + ".mkv")
		p := filepath.Join(dir, k+".mkv")
		if err != nil || os.WriteFile(p, b, 0o600) != nil {
			continue
		}
		if chipTry(device, p) {
			r[k] = true
		}
	}
	reads[device], readsAt[device] = r, time.Now()
	return r
}

var chipTry = func(device, film string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	codec, _, _ := strings.Cut(filepath.Base(film), "_")
	args := append(chipArgs(device, codec), "-v", "error", "-nostdin", "-progress", "pipe:1", "-i", film, "-map", "0:v:0", "-f", "null", "-")
	out, err := exec.CommandContext(ctx, SystemFFmpeg, args...).CombinedOutput()
	m := framesRead.FindAllStringSubmatch(string(out), -1)
	if err != nil || refused.Match(out) || len(m) == 0 {
		return false
	}
	n, _ := strconv.Atoi(m[len(m)-1][1])
	return n >= 20 // of 24
}

var framesRead = regexp.MustCompile(`(?m)^frame=\s*(\d+)`)

// chipArgs makes ffmpeg decode this codec with this chip, and leave the pictures there. For AV1, ffmpeg 5 takes libdav1d, a
// decoder for the processor, without a word: every chip passed the test, and a 4K film held the line of the chip for hours.
// Its own decoder of AV1 only works with a chip, and says so when there is none.
func chipArgs(device, codec string) []string {
	args := []string{"-hwaccel", "vaapi", "-hwaccel_device", device, "-hwaccel_output_format", "vaapi"}
	if device == nvidia {
		args = []string{"-hwaccel", "cuda", "-hwaccel_output_format", "cuda"}
	}
	if codec == "av1" {
		args = append(args, "-c:v", "av1")
	}
	return args
}

// ProcessorSpeed says how many times faster than normal the processor reads a 1080p film (HEVC, 10 bits), with one core or
// with all of them (threads = 0).
func ProcessorSpeed(threads int) (float64, error) {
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
	loops := 120 // two minutes of film
	if threads == 1 {
		loops = 40
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	t0 := time.Now()
	out, err := exec.CommandContext(ctx, Exe("ffmpeg"), "-v", "error", "-nostdin", "-threads", strconv.Itoa(threads), "-stream_loop", strconv.Itoa(loops-1), "-i", f.Name(), "-f", "null", "-").CombinedOutput()
	if err != nil {
		return 0, fmt.Errorf("%w: %s", ErrMedia, trimTo(strings.TrimSpace(string(out)), 160))
	}
	return float64(loops) / time.Since(t0).Seconds() / 9, nil // (the film of the test has nine times fewer points)
}
