package media

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"sort"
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
	State      string
	Detail     string
	GPU        bool // the graphics chip did the work
	Complaints int  `json:"complaints,omitempty"` // of the decoder, when only sound tracks were read (one place often gives several)
}

// GPUReads says whether most graphics chips can decode this picture, for one that could not be tried (see ChipFor). Not
// AV1 (chips before 2021 cannot read it), nor the rare 10-bit H.264 and 4:2:2 / 4:4:4 pictures.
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
	node, start := device, []string{"-init_hw_device", "vaapi=v:" + device}
	if device == nvidia {
		node, start = nvidiaNode, []string{"-init_hw_device", "cuda=v"}
	}
	if _, err := os.Stat(node); err == nil && InstallGPUDriver != nil && device != nvidia {
		InstallGPUDriver()
	}
	if _, err := os.Stat(node); err != nil {
		why = "the graphics chip is not passed to the container (" + device + ")"
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, SystemFFmpeg, append(append([]string{"-v", "error", "-nostdin"}, start...), "-f", "lavfi",
			"-i", "color=s=640x360:d=0.1", "-vf", "format=nv12,hwupload", "-filter_hw_device", "v", "-f", "null", "-")...).CombinedOutput()
		if err != nil {
			why = "the graphics chip does not answer: " + trimTo(strings.TrimSpace(string(out)), 160)
		}
	}
	gpuSeen[device], gpuAt[device] = why, time.Now()
	if why != "" { // perhaps a busy moment only: asked again soon
		gpuAt[device] = time.Now().Add(2*time.Minute - time.Hour)
	}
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

// gluedProgress: ffmpeg writes a message in several pieces on the same channel as its progress, which can land between the
// name of the part that speaks ("[null @ 0x...] ") and its words. The words come on a line of their own.
var gluedProgress = regexp.MustCompile(`^(?:\[[^\]]+ @ (?:0x)?[0-9a-fA-F]+\] *(?:\[[a-z]+\] *)?)+((?:frame|fps|stream_\d+_\d+_q|bitrate|total_size|out_time_us|out_time_ms|out_time|dup_frames|drop_frames|speed|progress)=.*)$`)

// glitches turns the times of the errors into moments: errors within two seconds are one and the same damage. What
// comes in the first second is left out: many films begin in the middle of a group of pictures.
func glitches(times []float64) (n int, first float64) {
	l := places(times)
	if len(l) > 0 {
		first = l[0]
	}
	return len(l), first
}

// oneGroup is about the longest group of pictures: a damaged picture spoils the following ones up to the end of its group.
const oneGroup = 12

// places are the moments themselves. Errors that go on after a group of pictures are one more place: a film damaged all
// along, read slowly, gives errors without a break.
func places(times []float64) (l []float64) {
	last := math.Inf(-1)
	for _, t := range times {
		if t < 1 {
			continue
		}
		if t-last > 2 || t-l[len(l)-1] > oneGroup {
			l = append(l, t)
		}
		last = max(last, t)
	}
	return l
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

// maxHole is how many seconds of pictures may be missing in all (your choice): beyond, the film is damaged.
const maxHole = 2.0

// withHoles looks for missing pictures in a film that gave at least one error: a big hole is one error only, and was
// taken for a small glitch.
func withHoles(path string, r IntegrityResult, times []float64) (IntegrityResult, error) {
	if n, _ := glitches(times); r.State == "damaged" || n == 0 {
		return r, nil
	}
	secs, at, err := holes(path)
	if err != nil {
		return IntegrityResult{}, err
	}
	if secs > maxHole {
		return IntegrityResult{State: "damaged", GPU: r.GPU, Detail: fmt.Sprintf("%.0f s of pictures are missing, the first at %s", secs, clock(at))}, nil
	}
	return r, nil
}

// holes adds up the places where no picture is stored for more than a second.
func holes(path string) (secs, first float64, err error) {
	out, se, err := run(time.Hour, "ffprobe", "-v", "error", "-select_streams", "v:0", "-show_entries", "packet=pts_time", "-of", "csv=p=0", path)
	if err != nil || readTrouble(se) {
		return 0, 0, fmt.Errorf("%w: the file could not be read to the end", ErrMedia)
	}
	var ts []float64
	for _, l := range strings.Split(out, "\n") {
		if t, e := strconv.ParseFloat(strings.Trim(l, ", \r"), 64); e == nil {
			ts = append(ts, t)
		}
	}
	sort.Float64s(ts)
	for i := 1; i < len(ts); i++ {
		if d := ts[i] - ts[i-1]; d > 1 {
			if secs == 0 {
				first = ts[i-1]
			}
			secs += d
		}
	}
	return secs, first, nil
}

func clock(s float64) string {
	t := int(s)
	return fmt.Sprintf("%d:%02d:%02d", t/3600, t/60%60, t%60)
}

// CheckOptions of CheckIntegrity.
type CheckOptions struct {
	Device   string        // graphics chip to use ("" = the processor)
	ChipFree func()        // called once the chip has done its part (what is left is for the processor)
	Sound    func(float64) // called after that, with how far the reading of the sound is (0..1)
	Quiet    bool          // the processor reads a picture the chip cannot: slowly, but without being starved
	Refusal  bool          // when the chip cannot read this kind of film: say so (ErrNotForChip) instead of leaving it all to the processor
	Beside   bool          // (inside) the sound of a film whose picture the chip is reading
	Audio    []int         // only these audio tracks, and no picture (nil = everything)
	Stop     func() bool
	Care     bool // a film of the library, not one being made
	Away     bool // by the chip of another computer, or not at all (ErrNobody)
	Front    bool // films wait behind this one: it does not give way to the rest of the machine
	Rate     func(Rate)
}

// Rate is how fast the check goes.
type Rate struct {
	FPS    float64 // pictures per second
	Speed  float64 // times the normal speed of the film
	Left   float64 // seconds, if it goes on like this
	GPU    bool
	Reason string // why the graphics chip does not do it, when it should have
}

// CheckIntegrity decodes everything (or only some sound tracks). With the graphics chip, the picture and the sound are
// read by two programs side by side: the sound is always the work of the processor, and in one program it held the
// picture back. The places the chip complains about are looked at again by the processor: a chip can stumble on a
// picture that is perfectly good.
func CheckIntegrity(path string, mi *Info, o CheckOptions, cb Progress) (IntegrityResult, error) {
	w := Work{Name: "slow", Do: "check", In: []string{path}, Cores: 3, Chip: o.Device != "" && o.Audio == nil, Video: mi.Video, Only: o.Away, Care: o.Care, Stop: o.Stop,
		Args: CheckArgs{path, mi, o.Quiet, o.Front, o.Refusal, o.Audio}}
	switch {
	case o.Audio != nil:
		w.Name, w.Cores, w.Big = "sound", 1, true
	case w.Chip:
		w.Name, w.Cores = "video", 1
	}
	var r IntegrityResult
	var err error
	w.Reply = &r
	w.Tell = func(t Told) {
		if t.Rate != nil && o.Rate != nil {
			o.Rate(*t.Rate)
		}
		if t.ChipFree && o.ChipFree != nil {
			o.ChipFree()
		}
		if t.Sound > 0 && o.Sound != nil {
			o.Sound(t.Sound)
		} else if (t.P > 0 || t.Wait) && cb != nil {
			cb(t.P)
		}
	}
	free := o.ChipFree
	e := share(w, func() {
		if w.Chip { // (the line of the chips must know as well)
			o.ChipFree = func() {
				chipDone(path)
				if free != nil {
					free()
				}
			}
		}
		r, err = checkHere(path, mi, o, cb)
	})
	if e != nil {
		return IntegrityResult{}, e
	}
	return r, err
}

// ChipDone is told that the chip of this computer has done its part of a film (set by the engine).
var ChipDone func(path string)

func chipDone(path string) {
	if ChipDone != nil {
		ChipDone(path)
	}
}

func checkHere(path string, mi *Info, o CheckOptions, cb Progress) (IntegrityResult, error) {
	r, err := decodeAll(path, mi, o, cb)
	if err != nil || r.State == "damaged" || o.Audio != nil {
		return r, err
	}
	// the sound may go on alone after the last picture, or the contrary: neither gives an error
	if cut, _, err := cutShort(path, mi); err != nil || cut.State == "damaged" {
		cut.GPU = r.GPU
		return cut, err
	}
	if at := soundEnds(path, mi); at > 0 {
		return IntegrityResult{State: "damaged", GPU: r.GPU, Detail: fmt.Sprintf("there is no sound any more at %s", clock(at))}, nil
	}
	return r, nil
}

// soundEnds looks near the end of the film for its sound. 0 = it is there (in one track at least), otherwise a time
// without any.
func soundEnds(path string, mi *Info) float64 {
	tracks := map[string]bool{}
	for _, t := range mi.Audio {
		if !t.Comment {
			tracks[strconv.Itoa(t.Index)] = true
		}
	}
	if len(tracks) == 0 || mi.Duration < 60 {
		return 0
	}
	start := startOf(path)
	for _, part := range []float64{0.96, 0.9} {
		at := start + part*mi.Duration
		out, se, err := run(30*time.Minute, "ffprobe", "-v", "error", "-select_streams", "a", "-show_entries", "packet=stream_index,pts_time", "-read_intervals",
			fmt.Sprintf("%.3f%%+20", at), "-of", "csv=p=0", path)
		if err != nil || strings.TrimSpace(se) != "" { // (a place that cannot be reached says nothing)
			return 0
		}
		for _, l := range strings.Split(out, "\n") {
			track, ts, _ := strings.Cut(strings.TrimSpace(l), ",")
			if t, e := strconv.ParseFloat(strings.Trim(ts, ","), 64); tracks[track] && e == nil && t > at { // (or it is the last sound before)
				return 0
			}
		}
	}
	return 0.9 * mi.Duration
}

// manyComplaints: a damaged place in a sound track gives a few lines, so this many are never a small glitch.
const manyComplaints = 100

// soundTooBad: sound read alone goes so fast that a whole hour of damage looks like one or two places.
func soundTooBad(p pass) (IntegrityResult, bool) {
	if len(p.times) < manyComplaints {
		return IntegrityResult{}, false
	}
	return IntegrityResult{State: "damaged", Complaints: len(p.times), Detail: fmt.Sprintf("the sound gives %d errors: %s", len(p.times), or(p.sample, p.first))}, true
}

func decodeAll(path string, mi *Info, o CheckOptions, cb Progress) (IntegrityResult, error) {
	if o.Device == "" || o.Audio != nil {
		p, err := decode(context.Background(), path, mi, o, "", cb)
		if err != nil {
			return IntegrityResult{}, err
		}
		r := judge(p.times, p.end, mi.Duration, p.sample)
		if o.Audio != nil {
			if bad, yes := soundTooBad(p); yes && r.State != "damaged" {
				return bad, nil
			}
			r.Complaints = len(p.times)
			return r, nil
		}
		return withHoles(path, r, p.times)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type heard struct {
		p   pass
		err error
	}
	var listened atomic.Uint64 // how far the sound is (0..1)
	sound := make(chan heard, 1)
	if len(mi.Audio) > 0 {
		so := o
		so.Device, so.Stop, so.Rate, so.Audio, so.Beside = "", nil, nil, nil, o.Front
		for i := range mi.Audio {
			so.Audio = append(so.Audio, i)
		}
		go func() {
			p, err := decode(ctx, path, mi, so, "", func(p float64) { listened.Store(math.Float64bits(p)) })
			sound <- heard{p, err}
		}()
	} else {
		sound <- heard{}
	}
	why := ""
	t0 := time.Now()
	pic, err := decode(ctx, path, mi, o, o.Device, cb)
	if errors.Is(err, ErrMedia) && pic.soft == "" && time.Since(t0) < chipHiccup { // it could not even start: a busy moment
		time.Sleep(chipPause)
		pic, err = decode(ctx, path, mi, o, o.Device, cb)
	}
	if err != nil {
		if errors.Is(err, ErrStopped) {
			return IntegrityResult{}, err
		}
		if _, e := os.Stat(path); e != nil {
			return IntegrityResult{}, e
		}
		why = strings.TrimPrefix(err.Error(), ErrMedia.Error()+": ")
		if pic.soft != "" {
			chipRefused(o.Device, mi.Video)
			if o.Refusal {
				return IntegrityResult{}, ErrNotForChip
			}
		}
	}
	if o.ChipFree != nil { // what follows is for the processor: the next film can have the chip
		o.ChipFree()
	}
	var snd heard
	for got := false; !got; { // the sound is nearly always done long before
		select {
		case snd = <-sound:
			got = true
		case <-time.After(time.Second):
			if o.Stop != nil && o.Stop() {
				return IntegrityResult{}, ErrStopped
			}
			if o.Sound != nil && why == "" {
				o.Sound(math.Float64frombits(listened.Load()))
			} else if cb != nil && why == "" { // the last percent follows the sound: a check that goes on is never seen as stopped
				cb(0.99 + 0.0099*math.Float64frombits(listened.Load()))
			}
		}
	}
	if snd.err != nil {
		return IntegrityResult{}, snd.err
	}
	if bad, yes := soundTooBad(snd.p); yes {
		bad.GPU = why == ""
		return bad, nil
	}
	end := max(pic.end, snd.p.end)
	if why == "" && mi.Duration-pic.end > math.Max(20, mi.Duration/100) && mi.Duration-snd.p.end <= math.Max(20, mi.Duration/100) {
		why = "it stopped before the end of the film"
	}
	if why != "" { // the chip could not do it: the processor reads the picture, one film at a time and giving way
		for got := false; !got; {
			select {
			case byProcessor <- struct{}{}:
				got = true
			case <-time.After(time.Second):
				if o.Stop != nil && o.Stop() {
					return IntegrityResult{}, ErrStopped
				}
			}
		}
		defer func() { <-byProcessor }()
		po := o
		po.Device, po.Front = "", false
		if o.Rate != nil {
			po.Rate = func(r Rate) { r.Reason = why; o.Rate(r) }
		}
		if pic, err = decode(ctx, path, mi, po, "picture", cb); err != nil {
			return IntegrityResult{}, err
		}
		end = max(pic.end, snd.p.end)
		all := append(pic.times, snd.p.times...)
		sort.Float64s(all)
		return withHoles(path, judge(all, end, mi.Duration, or(pic.sample, snd.p.sample)), all)
	}
	n, _ := glitches(pic.times)
	real, sample := pic.times, pic.sample
	if n > 0 {
		if real, sample, err = lookAgain(ctx, path, pic.times, pic.sample, o); err != nil {
			return IntegrityResult{}, err
		}
	}
	all := append(real, snd.p.times...)
	sort.Float64s(all)
	r := judge(all, end, mi.Duration, or(sample, snd.p.sample))
	r.GPU = true
	return withHoles(path, r, append(append([]float64(nil), pic.times...), all...))
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// killed: ended by a signal (out of memory, container stopping) rather than by the file.
func killed(err error) bool {
	var ee *exec.ExitError
	return errors.As(err, &ee) && (!ee.Exited() || ee.ExitCode() == 255)
}

const maxLooks = 6

// lookAgain has the processor decode half a minute around the places the graphics chip complained about, and keeps the
// ones that are really damaged. With many places, a few of them, spread over the film, speak for all.
func lookAgain(ctx context.Context, path string, times []float64, sample string, o CheckOptions) ([]float64, string, error) {
	all := places(times)
	pick := all
	if len(all) > maxLooks {
		pick = nil
		for i := 0; i < maxLooks; i++ {
			pick = append(pick, all[i*(len(all)-1)/(maxLooks-1)])
		}
	}
	var bad []float64
	why := ""
	for _, t := range pick {
		if o.Stop != nil && o.Stop() {
			return nil, "", ErrStopped
		}
		from := math.Max(0, t-15)
		c, cancel := context.WithTimeout(ctx, 15*time.Minute)
		var out bytes.Buffer
		cmd := exec.CommandContext(c, "nice", "-n", "10", Exe("ffmpeg"), "-threads", "2", "-v", "error", "-nostdin", "-progress", "pipe:2", "-stats_period", "0.1", "-nostats",
			"-ss", strconv.FormatFloat(from, 'f', 3, 64), "-i", path, "-t", "30", "-map", "0:v:0", "-f", "null", "-")
		cmd.Stderr = &out
		err := cmd.Run()
		late := c.Err() != nil
		cancel()
		if _, e := os.Stat(path); e != nil {
			return nil, "", e
		}
		if late {
			return nil, "", fmt.Errorf("%w: the check took too long", ErrMedia)
		}
		p := pass{}
		for _, l := range strings.Split(out.String(), "\n") {
			p.read(l)
		}
		if p.trouble || killed(err) {
			return nil, "", fmt.Errorf("%w: the check could not read the file (%v)", ErrMedia, err)
		}
		var here []float64
		for _, x := range p.times {
			if from > 0 && x < 1 || from == 0 && x == 0 && t >= 1 && p.end > 1 {
				continue // the pictures before the place asked for: their references are missing
			}
			here = append(here, x)
		}
		if len(here) > 0 || err != nil {
			bad = append(bad, t)
			why = or(why, p.first)
		}
	}
	if len(bad) == len(pick) {
		return times, or(why, sample), nil
	}
	return bad, or(why, sample), nil
}

// cutShort compares the last picture with the announced length. end is the time of that picture.
func cutShort(path string, mi *Info) (IntegrityResult, float64, error) {
	if mi.Video == nil {
		return IntegrityResult{State: "ok"}, mi.Duration, nil
	}
	end, err := VideoEnd(path, mi.Duration)
	if err == nil && mi.Duration-end > math.Max(20, mi.Duration/100) {
		// "cut short" is only said of a file that can be read: a failing share gives the same short answer
		if _, se, e := run(30*time.Minute, "ffmpeg", "-v", "error", "-nostdin", "-i", path, "-map", "0:v:0", "-c", "copy", "-f", "null", "-"); e != nil || readTrouble(se) {
			return IntegrityResult{}, 0, fmt.Errorf("%w: the file could not be read to the end", ErrMedia)
		}
	}
	if err != nil {
		if _, e := os.Stat(path); e != nil {
			return IntegrityResult{}, 0, e
		}
		return IntegrityResult{State: "damaged", Detail: "its picture cannot be read to the end"}, end, nil
	}
	if miss := mi.Duration - end; miss > math.Max(20, mi.Duration/100) {
		return IntegrityResult{State: "damaged", Detail: fmt.Sprintf("the film stops at %s instead of %s", clock(end), clock(mi.Duration))}, end, nil
	}
	return IntegrityResult{State: "ok"}, end, nil
}

// QuickCheck decodes only the first and the last twenty seconds. It finds a file cut short, an empty end, a wrong header;
// not a damage in the middle.
func QuickCheck(path string, mi *Info) (IntegrityResult, error) {
	r, end, err := cutShort(path, mi)
	if err != nil || r.State == "damaged" {
		return r, err
	}
	bad, sample := 0, ""
	for _, from := range []float64{0, math.Max(0, end-20)} {
		var out, prog bytes.Buffer
		var err error
		var without []string // sound tracks with nothing to read in this stretch
		for {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
			out.Reset()
			prog.Reset()
			args := []string{"-n", "19", Exe("ffmpeg"), "-threads", "2", "-v", "error", "-nostdin", "-progress", "pipe:1", "-ss",
				strconv.FormatFloat(from, 'f', 3, 64), "-i", path, "-t", "20", "-map", "0:v:0", "-map", "0:a?"}
			for _, track := range without {
				args = append(args, "-map", "-0:"+track)
			}
			cmd := exec.CommandContext(ctx, "nice", append(args, "-fps_mode", "passthrough", "-f", "null", "-")...)
			cmd.Stdout, cmd.Stderr = &prog, &out
			err = cmd.Run()
			late := ctx.Err() != nil
			cancel()
			if _, e := os.Stat(path); e != nil {
				return IntegrityResult{}, e
			}
			if late {
				return IntegrityResult{}, fmt.Errorf("%w: the check took too long", ErrMedia)
			}
			if readTrouble(out.String()) || killed(err) {
				return IntegrityResult{}, fmt.Errorf("%w: the check could not read the file (%v)", ErrMedia, err)
			}
			m := noSound.FindStringSubmatch(out.String())
			if m == nil || slices.Contains(without, m[1]) || !silent(path, mi, m[1], from) {
				break
			}
			without = append(without, m[1])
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

// noSound: ffmpeg gives up when a sound track whose kind it could not learn at the start of the file (DTS, TrueHD) has
// nothing in the stretch asked for.
var noSound = regexp.MustCompile(`Cannot determine format of input (?:stream )?0:(\d+) after EOF`)

// silent says that this sound track has no packet in the twenty seconds from "from": it ends before the picture, or
// begins after it. That is not a damaged film.
func silent(path string, mi *Info, track string, from float64) bool {
	i, e := strconv.Atoi(track)
	if e != nil || !slices.ContainsFunc(mi.Audio, func(t AudioTrack) bool { return t.Index == i }) {
		return false
	}
	at := startOf(path) + from
	out, se, err := run(30*time.Minute, "ffprobe", "-v", "error", "-select_streams", track, "-show_entries", "packet=pts_time", "-read_intervals",
		fmt.Sprintf("%.3f%%%.3f", at, at+20), "-of", "csv=p=0", path)
	if err != nil || strings.TrimSpace(se) != "" {
		return false
	}
	for _, l := range strings.Split(out, "\n") {
		if t, e := strconv.ParseFloat(strings.Trim(l, ", \r"), 64); e == nil && t >= at && t < at+20 {
			return false
		}
	}
	return true
}

// stallAfter: a decoder that shows no new picture for so long is stopped, so that it never holds the line.
var stallAfter = 15 * time.Minute

// ErrNotForChip: the graphics chip cannot read this kind of film.
var ErrNotForChip = fmt.Errorf("%w: not for this graphics chip", ErrMedia)

// ErrStopped means the check was interrupted on purpose: nothing is known of the file.
var ErrStopped = fmt.Errorf("%w: stopped", ErrMedia)

// pass is what one reading of the film gave.
type pass struct {
	times  []float64 // when each complaint came
	end    float64   // the last second that was decoded
	frames float64
	sample string // the first complaint, after the first second
	first  string // the first one of all
	soft   string // the graphics chip refused this film: ffmpeg would go on with the processor without a word

	trouble bool // a disk or network error
}

var refused = regexp.MustCompile(`(?i)failed setup for format|hwaccel initiali[sz]ation|no support for codec|no usable (encoding|decoding)|impossible to convert between|device creation failed|support hardware accelerated`)

// read takes one line of ffmpeg. true = it says how far the reading is.
func (p *pass) read(line string) bool {
	if m := gluedProgress.FindStringSubmatch(line); m != nil {
		line = m[1] // the name alone says nothing: its words are read when they come
	}
	if v, ok := strings.CutPrefix(line, "out_time_us="); ok {
		if us, e := strconv.ParseFloat(v, 64); e == nil && us > 0 {
			p.end = max(p.end, us/1e6)
		}
		return true
	}
	if v, ok := strings.CutPrefix(line, "frame="); ok {
		if n, e := strconv.ParseFloat(strings.TrimSpace(v), 64); e == nil {
			p.frames = n
		}
		return false
	}
	if i := strings.IndexByte(line, '='); (i >= 0 && !strings.Contains(line[:i], " ")) || strings.TrimSpace(line) == "" || harmless.MatchString(line) {
		return false
	}
	p.trouble = p.trouble || readTrouble(line)
	if p.soft == "" && refused.MatchString(line) {
		p.soft = trimTo(strings.TrimSpace(line), 140)
	}
	if len(p.times) < 100000 {
		p.times = append(p.times, p.end)
	}
	if p.first == "" {
		p.first = trimTo(line, 140)
	}
	if p.end >= 1 && p.sample == "" {
		p.sample = trimTo(line, 140)
	}
	return false
}

// decode reads the film once. device: "" = picture and sound (or o.Audio) with the processor, "picture" = the picture
// alone with the processor, otherwise the graphics chip, which only gets the picture.
func decode(parent context.Context, path string, mi *Info, o CheckOptions, device string, cb Progress) (pass, error) {
	ctx, cancel := context.WithTimeout(parent, 12*time.Hour)
	defer cancel()
	chip := device != "" && device != "picture"
	var args []string
	switch {
	case chip: // it needs very little of the processor, but at once: when it had to give way, the chip slept
		args = []string{"-n", "0", SystemFFmpeg}
		codec := ""
		if mi.Video != nil {
			codec = mi.Video.Codec
		}
		args = append(args, chipArgs(device, codec)...)
	case o.Beside: // the sound of a film the chip is reading: starved, it would be last by far and hold the film back
		args = []string{"-n", "2", Exe("ffmpeg"), "-threads", "2"}
	case o.Quiet || device == "picture":
		args = []string{"-n", "10", Exe("ffmpeg"), "-threads", "2"}
	case o.Front:
		args = []string{"-n", "5", Exe("ffmpeg"), "-threads", strconv.Itoa(max(2, runtime.NumCPU()-1))}
	default: // it gives way to everything else on the machine
		args = []string{"-n", "19", Exe("ffmpeg"), "-threads", "2"}
	}
	period := "0.25"
	if o.Audio != nil && device == "" {
		period = "0.02" // sound goes hundreds of times faster than normal: the places must be told apart
	}
	args = append(args, "-v", "error", "-nostdin", "-progress", "pipe:2", "-stats_period", period, "-nostats", "-i", path)
	switch {
	case device != "":
		args = append(args, "-map", "0:v:0")
	case o.Audio == nil:
		args = append(args, "-map", "0:v:0", "-map", "0:a?")
	default:
		for _, a := range o.Audio {
			args = append(args, "-map", fmt.Sprintf("0:a:%d", a))
		}
	}
	cmd := exec.CommandContext(ctx, "nice", append(args, "-f", "null", "-")...)
	var p pass
	pipe, err := cmd.StderrPipe()
	if err != nil {
		return p, err
	}
	if err := cmd.Start(); err != nil {
		return p, err
	}
	done := false
	defer func() { // the caller may stop the work by panicking
		if !done {
			cancel()
			_ = cmd.Wait()
		}
	}()
	sc := bufio.NewScanner(pipe)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	var stalled atomic.Bool
	idle := time.AfterFunc(stallAfter, func() { stalled.Store(true); cancel() })
	defer idle.Stop()
	at, was, told := time.Now(), pass{}, time.Time{}
	var rate Rate
	for sc.Scan() {
		before := p.end
		tick := p.read(sc.Text())
		if chip && p.soft != "" {
			return p, fmt.Errorf("%w: the graphics chip cannot read this film (%s)", ErrMedia, p.soft)
		}
		if !tick {
			continue
		}
		if p.end > before {
			idle.Reset(stallAfter)
			if cb != nil && mi.Duration > 0 && time.Since(told) > 200*time.Millisecond {
				told = time.Now()
				cb(min(1, p.end/mi.Duration))
			}
		}
		if d := time.Since(at).Seconds(); o.Rate != nil && d >= rateEvery.Seconds() {
			x := (p.end - was.end) / d
			fps := (p.frames - was.frames) / d
			if rate.Speed > 0 { // smoothed: a film has easy and hard moments
				x, fps = 0.7*rate.Speed+0.3*x, 0.7*rate.FPS+0.3*fps
			}
			rate = Rate{FPS: fps, Speed: x, GPU: chip}
			if x > 0 {
				rate.Left = max(0, mi.Duration-p.end) / x
			}
			at, was = time.Now(), p
			o.Rate(rate)
		}
		if o.Stop != nil && o.Stop() {
			return p, ErrStopped
		}
	}
	err = cmd.Wait()
	done = true
	if chip || device == "" {
		DropCache(path)
	}
	if _, e := os.Stat(path); e != nil {
		return p, e // the file went away: that says nothing about its content
	}
	if ctx.Err() != nil {
		if stalled.Load() {
			return p, fmt.Errorf("%w: the check stopped moving (graphics chip or disk)", ErrMedia)
		}
		return p, fmt.Errorf("%w: the check took too long", ErrMedia)
	}
	if err != nil && p.end == 0 {
		return p, fmt.Errorf("%w: the check could not run (%v) %s", ErrMedia, err, p.first)
	}
	if p.trouble { // it says nothing about the film
		return p, fmt.Errorf("%w: the file could not be read to the end (disk or network error)", ErrMedia)
	}
	if killed(err) {
		return p, fmt.Errorf("%w: the decoder was stopped from outside (%v)", ErrMedia, err)
	}
	return p, nil
}

var (
	rateEvery   = 3 * time.Second
	chipHiccup  = time.Minute
	chipPause   = 5 * time.Second
	byProcessor = make(chan struct{}, 1) // the pictures the chip could not read
)
