// Package mux builds the final file with MKVToolNix. Streams are copied bit for bit: nothing is decoded or
// re-encoded, so Dolby Vision, HDR10+, Atmos and DTS:X data stay exactly as they were. Port of audiograft/mux.py;
// the command lines are compared with the Python ones (golden_test.go).
package mux

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/flipou83/audiograft/internal/media"
)

// ErrMux means mkvmerge failed.
var ErrMux = errors.New("mkvmerge")

func trunc(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func trackIDs(path, kind string) ([]int, error) {
	out, err := identify(path)
	if err != nil {
		// mkvmerge does not answer: the file is read by ffprobe instead, which numbers the tracks the same way in a Matroska file
		if ids, ok := trackIDsFromProbe(path, kind); ok {
			return ids, nil
		}
		return nil, err
	}
	var j struct {
		Tracks []struct {
			ID   int    `json:"id"`
			Type string `json:"type"`
		} `json:"tracks"`
	}
	if err := json.Unmarshal([]byte(out), &j); err != nil {
		return nil, fmt.Errorf("%w: unreadable answer for %s: %v", ErrMux, path, err)
	}
	var ids []int
	for _, t := range j.Tracks {
		if t.Type == kind {
			ids = append(ids, t.ID)
		}
	}
	return ids, nil
}

// identify is mkvmerge's description of a file (JSON).
func identify(path string) (string, error) {
	// A file that is still being moved or flushed by the download client can answer nothing at all: wait and ask again.
	var out, errb strings.Builder
	var last error
	for try := 0; try < 4; try++ {
		if try > 0 {
			if _, e := os.Stat(path); e != nil {
				break // nothing to wait for: the file is not there
			}
			time.Sleep(time.Duration(5*try) * time.Second)
		}
		out.Reset()
		errb.Reset()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute) // a dead network share must not block a worker for ever
		cmd := exec.CommandContext(ctx, media.Exe("mkvmerge"), "-J", path)
		cmd.Stdout, cmd.Stderr = &out, &errb
		err := cmd.Run()
		cancel()
		if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 2 {
			last = fmt.Errorf("%w cannot read %s: %s%s", ErrMux, path, trunc(out.String(), 200), trunc(errb.String(), 200))
			continue
		} else if err != nil && !ok {
			return "", fmt.Errorf("%w: %v", ErrMux, err)
		}
		if strings.TrimSpace(out.String()) == "" {
			last = fmt.Errorf("%w: mkvmerge gave no answer for %s (%v) %s", ErrMux, path, err, trunc(errb.String(), 200))
			continue
		}
		if !json.Valid([]byte(out.String())) { // cut short (the program stopped half way): ask again
			last = fmt.Errorf("%w: unreadable answer for %s: the answer was cut short (%v)", ErrMux, path, err)
			continue
		}
		last = nil
		break
	}
	return out.String(), last
}

// AudioIDs are the mkvmerge track ids of the audio tracks, in file order.
func AudioIDs(path string) ([]int, error) { return trackIDs(path, "audio") }

// VideoIDs are the track ids of the video streams of a file.
func VideoIDs(path string) ([]int, error) { return trackIDs(path, "video") }

// Donor is a file that lends audio tracks.
type Donor struct {
	Path    string
	IDs     []int
	DelayMs []float64
	Scale   *[2]int // n/d speed correction, nil = none
	Lang    []string
	Name    []string
}

// Spec describes the final file.
type Spec struct {
	Out       string
	Base      string
	BaseKeep  []int // audio ordinals of the base to keep
	KeepAll   bool  // true = keep all of them (BaseKeep ignored)
	Donors    []Donor
	Order     [][2]int // (file index, track id) of the audio tracks, best first; empty = untouched
	BaseNames map[int]string
	BaseLangs map[int]string // tracks of the base whose language is corrected
	Subs      []SubDonor
	Forced    []int  // subtitles of the base to be marked as the lines a dub does not translate
	Clean     *Clean // what leaves the base file besides its sound (nil = nothing)
	AsMarked  bool   // the "default" marks stay as they are in the files
	Chapters  string // file with the chapters of the new file ("" = those of the base)
}

// BuildCommand is the mkvmerge command line for a Spec.
func BuildCommand(s Spec) ([]string, error) {
	cmd := []string{media.Exe("mkvmerge"), "--gui-mode", "-o", s.Out}
	var baseIDs []int // asked once: each question reads the file's header again
	baseAudio := func() (_ []int, err error) {
		if baseIDs == nil {
			baseIDs, err = AudioIDs(s.Base)
		}
		return baseIDs, err
	}
	if !s.KeepAll {
		ids, err := baseAudio()
		if err != nil {
			return nil, err
		}
		var parts []string
		for _, o := range s.BaseKeep {
			if o < 0 || o >= len(ids) {
				return nil, fmt.Errorf("%w: the base file has no audio track number %d", ErrMux, o)
			}
			parts = append(parts, strconv.Itoa(ids[o]))
		}
		if len(parts) == 0 {
			cmd = append(cmd, "--no-audio") // an empty list would be read by mkvmerge as a language tag and refused
		} else {
			cmd = append(cmd, "--audio-tracks", strings.Join(parts, ","))
		}
	}
	if len(s.BaseNames) > 0 {
		bids, err := baseAudio()
		if err != nil {
			return nil, err
		}
		var ords []int
		for o := range s.BaseNames {
			ords = append(ords, o)
		}
		sort.Ints(ords)
		for _, o := range ords {
			nm := s.BaseNames[o]
			if nm == "" || o >= len(bids) {
				continue
			}
			if !s.KeepAll {
				in := false
				for _, k := range s.BaseKeep {
					if k == o {
						in = true
					}
				}
				if !in {
					continue
				}
			}
			cmd = append(cmd, "--track-name", fmt.Sprintf("%d:%s", bids[o], nm))
		}
	}
	if len(s.BaseLangs) > 0 {
		bids, err := baseAudio()
		if err != nil {
			return nil, err
		}
		for o, id := range bids {
			if l := s.BaseLangs[o]; l != "" && (s.KeepAll || slices.Contains(s.BaseKeep, o)) {
				cmd = append(cmd, "--language", fmt.Sprintf("%d:%s", id, l))
			}
		}
	}
	cmd = append(cmd, s.Clean.args()...)
	for _, id := range s.Forced {
		cmd = append(cmd, "--forced-display-flag", fmt.Sprintf("%d:1", id))
	}
	if s.Chapters != "" {
		cmd = append(cmd, "--no-chapters")
	}
	cmd = append(cmd, s.Base)
	for n, d := range s.Donors {
		cmd = append(cmd, "--no-video", "--no-subtitles", "--no-buttons", "--no-attachments", "--no-chapters",
			"--no-global-tags", "--no-track-tags", "--audio-tracks", joinInts(d.IDs))
		for i, tid := range d.IDs {
			sync := fmt.Sprintf("%d:%d", tid, int(math.RoundToEven(d.DelayMs[i]))) // Python's round()
			if d.Scale != nil {
				sync += fmt.Sprintf(",%d/%d", d.Scale[0], d.Scale[1])
			}
			flag := 0
			if len(s.Order) > 0 && !s.AsMarked && s.Order[0] == [2]int{n + 1, tid} {
				flag = 1 // the best track comes first: the players that follow the "default" mark must start it
			}
			cmd = append(cmd, "--sync", sync, "--default-track-flag", fmt.Sprintf("%d:%d", tid, flag))
			if len(d.Lang) > 0 && d.Lang[i] != "" && d.Lang[i] != "und" {
				cmd = append(cmd, "--language", fmt.Sprintf("%d:%s", tid, d.Lang[i]))
			}
			if len(d.Name) > 0 && d.Name[i] != "" {
				cmd = append(cmd, "--track-name", fmt.Sprintf("%d:%s", tid, d.Name[i]))
			}
		}
		cmd = append(cmd, d.Path)
	}
	for _, d := range s.Subs {
		cmd = append(cmd, d.args()...)
	}
	if s.Chapters != "" {
		cmd = append(cmd, "--chapters", s.Chapters)
	}
	order := s.Order
	if s.Clean != nil && len(s.Clean.SubOrder) > 0 {
		if len(order) == 0 { // the sound keeps its place, before them
			ids, err := baseAudio()
			if err != nil {
				return nil, err
			}
			for o, id := range ids {
				if s.KeepAll || slices.Contains(s.BaseKeep, o) {
					order = append(order, [2]int{0, id})
				}
			}
			for n, d := range s.Donors {
				for _, id := range d.IDs {
					order = append(order, [2]int{n + 1, id})
				}
			}
		}
		order = slices.Clone(order)
		for _, id := range s.Clean.SubOrder {
			order = append(order, [2]int{0, id})
		}
	}
	if len(order) > 0 {
		vids, err := VideoIDs(s.Base)
		if err != nil {
			return nil, err
		}
		var parts []string
		for _, v := range vids {
			parts = append(parts, fmt.Sprintf("0:%d", v))
		}
		for _, o := range order {
			parts = append(parts, fmt.Sprintf("%d:%d", o[0], o[1]))
		}
		cmd = append(cmd, "--track-order", strings.Join(parts, ","))
		if s.AsMarked || len(s.Order) == 0 {
			return cmd, nil
		}
		if first := s.Order[0]; first[0] == 0 {
			at := -1
			for i, a := range cmd {
				if a == s.Base {
					at = i
					break
				}
			}
			ins := []string{"--default-track-flag", fmt.Sprintf("%d:1", first[1])}
			cmd = append(cmd[:at], append(ins, cmd[at:]...)...)
		} else { // the first one is a donor's: the tracks of the base are no longer the default one
			at := slices.Index(cmd, s.Base)
			var ins []string
			for _, o := range s.Order {
				if o[0] == 0 {
					ins = append(ins, "--default-track-flag", fmt.Sprintf("%d:0", o[1]))
				}
			}
			cmd = slices.Insert(cmd, at, ins...)
		}
	}
	return cmd, nil
}

func joinInts(l []int) string {
	p := make([]string, len(l))
	for i, v := range l {
		p[i] = strconv.Itoa(v)
	}
	return strings.Join(p, ",")
}

// StallAfter is how long mkvmerge may show no progress at all before it is stopped (the file is assembled again later).
var StallAfter = 2 * time.Hour

// ErrStalled: mkvmerge did not move any more.
var ErrStalled = fmt.Errorf("%w was stopped: no progress at all", ErrMux)

var progressRx = regexp.MustCompile(`^#GUI#progress (\d+)%`)

// Run runs mkvmerge and reports its progress. Exit code 2 (error) gives an error with the last lines; 1 (warnings) is
// returned with the warning lines.
func Run(cmd []string, progress func(int)) (int, []string, error) {
	var b RunBack
	var err error
	w := media.Work{Name: "glue", Do: "glue", Args: cmd, Reply: &b, Cores: 1, Big: true, Same: true}
	if len(cmd) > 1 {
		w.In, w.Out = filesOf(cmd)
	}
	if progress != nil {
		w.Tell = func(t media.Told) { progress(int(t.P * 100)) }
	}
	if e := media.ShareWork(w, func() { b.Code, b.Warns, err = RunHere(cmd, progress) }); e != nil {
		return 0, nil, e
	}
	return b.Code, b.Warns, err
}

// RunBack is what Run answers, from another computer.
type RunBack struct {
	Code  int
	Warns []string
}

// filesOf finds the files a command of mkvmerge reads and the one it writes.
func filesOf(cmd []string) (in []string, out string) {
	for i, a := range cmd[1:] { // (cmd[i] is the word before)
		switch {
		case !filepath.IsAbs(a) || cmd[i] == "--track-name":
		case cmd[i] == "-o":
			out = a
		default:
			if fi, err := os.Stat(a); err == nil && !fi.IsDir() {
				in = append(in, a)
			}
		}
	}
	return
}

// RunHere runs mkvmerge on this computer.
func RunHere(cmd []string, progress func(int)) (int, []string, error) {
	c := exec.Command(cmd[0], cmd[1:]...)
	r, w, err := os.Pipe()
	if err != nil {
		return 0, nil, err
	}
	c.Stdout, c.Stderr = w, w // both streams in one pipe, like Python's stderr=STDOUT
	if err := c.Start(); err != nil {
		r.Close()
		w.Close()
		return 0, nil, fmt.Errorf("%w: %v", ErrMux, err)
	}
	w.Close()
	var stalled atomic.Bool
	idle := time.AfterFunc(StallAfter, func() { // a dead disk or share: without this the place would be taken for ever
		stalled.Store(true)
		_ = c.Process.Kill()
		_ = r.SetReadDeadline(time.Now()) // the pipe stays open while the system cannot end the program
	})
	defer idle.Stop()
	ended := false
	defer func() {
		// "Cancel" reaches us as a panic out of the progress callback: mkvmerge must not be left running (or stuck on
		// a pipe nobody reads), still writing a file of many gigabytes
		if !ended {
			_ = c.Process.Kill()
			_ = c.Wait()
			r.Close()
		}
	}()
	var tail []string
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		idle.Reset(StallAfter)
		if m := progressRx.FindStringSubmatch(line); m != nil && progress != nil {
			n, _ := strconv.Atoi(m[1])
			progress(n)
		} else if t := strings.TrimSpace(line); t != "" {
			tail = append(tail, t)
			if len(tail) > 8 {
				tail = tail[len(tail)-8:]
			}
		}
	}
	r.Close()
	ended = true
	if stalled.Load() {
		go func() { _ = c.Wait() }()
		return 0, nil, fmt.Errorf("%w for %s", ErrStalled, StallAfter)
	}
	code := 0
	if err := c.Wait(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			return 0, nil, err
		}
	}
	if code != 0 && code != 1 { // 1 = done with warnings; 2 = error; -1 = stopped from outside (out of memory, restart)
		return code, nil, fmt.Errorf("%w failed: %s", ErrMux, strings.Join(tail, " | "))
	}
	var warns []string
	for _, l := range tail {
		if strings.Contains(strings.ToLower(l), "warning") {
			warns = append(warns, l)
		}
	}
	return code, warns, nil
}

// trackIDsFromProbe is the fallback when mkvmerge cannot describe a file: the stream numbers given by ffprobe.
func trackIDsFromProbe(path, kind string) ([]int, bool) {
	if !strings.HasSuffix(strings.ToLower(path), ".mkv") && !strings.HasSuffix(strings.ToLower(path), ".mka") {
		return nil, false
	}
	mi, err := media.Probe(path, media.Options{})
	if err != nil || mi == nil {
		return nil, false
	}
	var ids []int
	switch kind {
	case "audio":
		for _, a := range mi.Audio {
			ids = append(ids, a.Index)
		}
	case "video":
		if mi.Video != nil {
			ids = append(ids, mi.Video.Index)
		}
	}
	return ids, len(ids) > 0
}
