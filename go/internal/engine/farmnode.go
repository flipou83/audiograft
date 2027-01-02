//go:build cgo

package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/mux"
)

// The side of a computer that helps: it calls the main program, takes its orders, does them with the very same
// functions, and answers. It keeps nothing: no settings, no password, no database.

// FarmNode is this program when it helps another one.
type FarmNode struct {
	Hub, Code, Name string
	Dir             string // where the program and ffmpeg given by the main one are kept

	boot    string
	mu      sync.Mutex
	jobs    map[string]*nodeJob
	done    []FarmDone
	epoch   string
	info    *FarmInfo
	told    bool // the main program has the check-up
	roots   []FarmRoot
	asked   string // the folders the check-up was made for
	looking atomic.Bool
	look    time.Time
	paused  bool
	probe   serverProbe
	http    http.Client
	ready   chan struct{}
}

type nodeJob struct {
	job    *FarmJob
	told   []media.Told
	cancel bool
}

type nodeStop struct{} // thrown out of a progress to stop the work

var (
	nodeLost  = 30 * time.Second // no answer for so long: everything stops, for the main program does it itself
	nodeEvery = 2 * time.Second
)

// Run never comes back.
func (n *FarmNode) Run(stop <-chan struct{}) {
	n.boot = randomHex(8)
	n.jobs = map[string]*nodeJob{}
	n.ready = make(chan struct{}, 1)
	n.http.Timeout = 25 * time.Second
	heard, silent := time.Now(), false
	for {
		o, err := n.beat()
		if err != nil {
			if !silent {
				silent = true
				log.Printf("the main Audiograft (%s) does not answer: %v", n.Hub, err)
			}
			if time.Since(heard) > nodeLost {
				n.stopAll()
			}
		} else {
			heard = time.Now()
			if silent || n.epoch == "" {
				log.Printf("connected to %s as '%s'", n.Hub, n.Name)
			}
			silent = false
			n.obey(o)
		}
		wait := nodeEvery / 2
		if err == nil && len(o.Start) > 0 {
			wait = 100 * time.Millisecond
		}
		select {
		case <-stop:
			n.stopAll()
			return
		case <-n.ready:
		case <-time.After(wait):
		}
	}
}

func (n *FarmNode) ask(method, path string, body io.Reader) (*http.Response, error) {
	r, err := http.NewRequest(method, strings.TrimRight(n.Hub, "/")+path, body)
	if err != nil {
		return nil, err
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Audiograft-Code", n.Code)
	resp, err := n.http.Do(r)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		resp.Body.Close()
		if resp.StatusCode == http.StatusForbidden {
			return nil, nodeErr("the code is not the right one")
		}
		return nil, fmt.Errorf("%s %s", resp.Status, strings.TrimSpace(string(b)))
	}
	return resp, nil
}

func (n *FarmNode) beat() (o FarmOrder, err error) {
	b := FarmBeat{Name: n.Name, Boot: n.boot, Version: ProgramVersion, Load: n.load(), Running: map[string][]media.Told{}}
	n.mu.Lock()
	for id, j := range n.jobs {
		b.Running[id] = j.told
		j.told = nil
	}
	b.Done = slices.Clone(n.done)
	if !n.told {
		b.Info = n.info
	}
	b.Roots = n.roots
	n.mu.Unlock()
	text, err := json.Marshal(b)
	if err != nil {
		return o, err
	}
	resp, err := n.ask("POST", "/api/node/beat", bytes.NewReader(text))
	if err != nil {
		return o, err
	}
	defer resp.Body.Close()
	if err = json.NewDecoder(resp.Body).Decode(&o); err != nil {
		return o, err
	}
	n.mu.Lock()
	n.done = slices.DeleteFunc(n.done, func(d FarmDone) bool {
		return slices.ContainsFunc(b.Done, func(x FarmDone) bool { return x.ID == d.ID })
	})
	if b.Info != nil {
		n.told = true
	}
	n.mu.Unlock()
	return o, nil
}

func (n *FarmNode) obey(o FarmOrder) {
	if o.Refuse != "" {
		log.Printf("refused: %s", o.Refuse)
		time.Sleep(5 * time.Second)
		return
	}
	if o.Version != ProgramVersion {
		n.stopAll()
		n.takeProgram(o.Version)
		return
	}
	if n.epoch != "" && n.epoch != o.Epoch { // the main program has started again: it knows nothing of this work any more
		n.stopAll()
	}
	n.epoch = o.Epoch
	for _, id := range o.Cancel {
		n.mu.Lock()
		if j := n.jobs[id]; j != nil {
			j.cancel = true
		}
		n.mu.Unlock()
	}
	n.pause(o.Pause)
	asked, _ := json.Marshal(o.Roots)
	if o.Look || string(asked) != n.asked || time.Since(n.look) > farmRoots {
		n.asked, n.look = string(asked), time.Now()
		if !n.looking.Swap(true) {
			go func() { // (a chip to try or a share that does not answer may take long)
				defer n.looking.Store(false)
				n.takeFFmpeg(o.FFmpeg)
				n.checkUp(o.Roots)
			}()
		}
	}
	for _, j := range o.Start {
		n.mu.Lock()
		_, has := n.jobs[j.ID]
		has = has || slices.ContainsFunc(n.done, func(d FarmDone) bool { return d.ID == j.ID })
		if !has {
			n.jobs[j.ID] = &nodeJob{job: j}
			go n.work(n.jobs[j.ID])
		}
		n.mu.Unlock()
	}
}

func (n *FarmNode) stopAll() {
	n.mu.Lock()
	for _, j := range n.jobs {
		j.cancel = true
	}
	n.mu.Unlock()
	n.pause(false)
	for i := 0; i < 50; i++ { // what is being written must not go on behind the back of the main program
		n.mu.Lock()
		left := len(n.jobs)
		n.mu.Unlock()
		if left == 0 {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// ---- the work

func (n *FarmNode) work(j *nodeJob) {
	d := FarmDone{ID: j.job.ID}
	over := make(chan struct{})
	go n.watch(j, over)
	func() {
		defer func() {
			if r := recover(); r != nil {
				d.Kind, d.Text = "stopped", "stopped"
				if _, ours := r.(nodeStop); !ours {
					d.Kind, d.Text = "error", fmt.Sprint(r)
				}
			}
		}()
		reply, err := n.do(j)
		if err != nil {
			d.Kind, d.Text = kindOf(err), err.Error()
			return
		}
		d.Reply, err = json.Marshal(reply)
		if err != nil {
			d.Kind, d.Text = "error", err.Error()
		}
		if j.job.Out != "" {
			if fi, e := os.Stat(j.job.Out); e == nil {
				d.Size = fi.Size()
			}
		}
	}()
	close(over)
	n.mu.Lock()
	delete(n.jobs, j.job.ID)
	n.done = append(n.done, d)
	n.mu.Unlock()
	select {
	case n.ready <- struct{}{}:
	default:
	}
}

// watch ends the programs of a work that is cancelled while they say nothing (a progress may be long to come).
func (n *FarmNode) watch(j *nodeJob, over chan struct{}) {
	for {
		select {
		case <-over:
			return
		case <-time.After(time.Second):
		}
		n.mu.Lock()
		stop := j.cancel
		n.mu.Unlock()
		if !stop {
			continue
		}
		select {
		case <-over:
			return
		case <-time.After(3 * time.Second):
		}
		for _, p := range childrenWith(append(filesIn(j.job), j.job.Out)...) {
			_ = syscall.Kill(p, syscall.SIGKILL)
		}
	}
}

func filesIn(j *FarmJob) (out []string) {
	for _, f := range j.In {
		out = append(out, f.Path)
	}
	return
}

// childrenWith are the programs started from here whose command holds one of these words.
func childrenWith(words ...string) (out []int) {
	me := fmt.Sprint(os.Getpid())
	l, _ := filepath.Glob("/proc/[0-9]*/stat")
	for _, p := range l {
		b, _ := os.ReadFile(p)
		s := string(b)
		f := strings.Fields(s[strings.LastIndexByte(s, ')')+1:])
		if len(f) < 2 || f[1] != me {
			continue
		}
		cmd, _ := os.ReadFile(filepath.Join(filepath.Dir(p), "cmdline"))
		args := strings.Split(string(cmd), "\x00")
		if slices.ContainsFunc(words, func(w string) bool { return w != "" && slices.Contains(args, w) }) {
			pid := 0
			_, _ = fmt.Sscan(filepath.Base(filepath.Dir(p)), &pid)
			if pid > 1 {
				out = append(out, pid)
			}
		}
	}
	return
}

// nodeErr is a trouble told in the log of that computer, in English only.
type nodeErr string

func (e nodeErr) Error() string { return string(e) }

func kindOf(err error) string {
	switch {
	case errors.Is(err, media.ErrNotForChip):
		return "chip"
	case errors.Is(err, media.ErrStopped):
		return "stopped"
	case errors.Is(err, errUnseen):
		return "unseen"
	}
	return "error"
}

var errUnseen = nodeErr("this computer does not see the same file")

// do runs one piece of work with the function the main program would have used.
func (n *FarmNode) do(j *nodeJob) (any, error) {
	stopped := func() bool {
		n.mu.Lock()
		defer n.mu.Unlock()
		return j.cancel
	}
	tell := func(t media.Told) {
		n.mu.Lock()
		stop := j.cancel
		if k := len(j.told); k > 0 && !j.told[k-1].ChipFree && t.Rate == nil && j.told[k-1].Rate == nil && t.Sound == 0 && j.told[k-1].Sound == 0 {
			j.told[k-1] = t // only the last one matters
		} else if k > 40 && !t.ChipFree {
			j.told = append(slices.DeleteFunc(j.told, func(x media.Told) bool { return !x.ChipFree }), t)
		} else {
			j.told = append(j.told, t)
		}
		n.mu.Unlock()
		if stop {
			panic(nodeStop{})
		}
	}
	cb := func(p float64) { tell(media.Told{P: p}) }
	for _, f := range j.job.In {
		_, _ = os.ReadDir(filepath.Dir(f.Path)) // (a share shows a new file at once to who looks at its folder)
		fi, err := os.Stat(f.Path)
		for i := 0; i < 20 && (err != nil || fi.Size() != f.Size) && !stopped(); i++ {
			time.Sleep(time.Second)
			if h, e := os.Open(f.Path); e == nil { // opening a file asks the server for its real size
				h.Close()
			}
			fi, err = os.Stat(f.Path)
		}
		if err != nil || fi.Size() != f.Size {
			return nil, fmt.Errorf("%w: %s", errUnseen, f.Path)
		}
	}
	args := j.job.Args
	switch j.job.Do {
	case "proof":
		var a media.ProofArgs
		if err := json.Unmarshal(args, &a); err != nil {
			return nil, err
		}
		return media.Digests(a.Path, a.Info, cb)
	case "same":
		var a media.SameArgs
		if err := json.Unmarshal(args, &a); err != nil {
			return nil, err
		}
		same, units, ok, err := media.SameVideoData(a.Codec, a.A, a.B, cb)
		return media.SameBack{Same: same, Units: units, OK: ok}, err
	case "cuts":
		var a media.CutArgs
		if err := json.Unmarshal(args, &a); err != nil {
			return nil, err
		}
		return media.StreamMD5Cuts(a.Path, a.Asks, time.Duration(a.Seconds*float64(time.Second)), a.Dur, cb)
	case "align":
		var a alignArgs
		if err := json.Unmarshal(args, &a); err != nil {
			return nil, err
		}
		return NewSyncer().measure(a.Base, a.BaseOrd, a.Donor, a.DonorOrd, a.BaseDur, a.DonorDur, MeasureOpts{MaxShift: a.MaxShift, Win: a.Win, TolMS: a.TolMS, Every: a.EveryMin,
			Ratio: a.Ratio, Same: a.Same, Progress: func(p float64) { tell(media.Told{P: p / 100}) }}), nil
	case "check":
		var a media.CheckArgs
		if err := json.Unmarshal(args, &a); err != nil {
			return nil, err
		}
		o := media.CheckOptions{Quiet: a.Quiet, Front: a.Front, Refusal: a.Refusal || j.job.Chip, Audio: a.Audio, Stop: stopped}
		if j.job.Chip {
			if o.Device = n.chipFor(a.Info.Video); o.Device == "" {
				return nil, media.ErrNotForChip
			}
			o.Rate = func(r media.Rate) { tell(media.Told{Rate: &r}) }
			o.ChipFree = func() { tell(media.Told{ChipFree: true}) }
			o.Sound = func(p float64) { tell(media.Told{Sound: p}) }
		}
		return media.CheckIntegrity(a.Path, a.Info, o, cb)
	case "glue":
		return n.glue(j.job, args, cb)
	}
	return nil, nodeErr("unknown work: " + j.job.Do)
}

func (n *FarmNode) glue(job *FarmJob, args json.RawMessage, cb func(float64)) (any, error) {
	var cmd []string
	if err := json.Unmarshal(args, &cmd); err != nil {
		return nil, err
	}
	if len(cmd) < 3 || filepath.Base(cmd[0]) != "mkvmerge" {
		return nil, nodeErr("not a command of mkvmerge")
	}
	cmd[0] = media.Exe("mkvmerge")
	if len(job.Small) > 0 {
		dir, err := os.MkdirTemp("", "ag-node-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(dir)
		for name, b := range job.Small {
			p := filepath.Join(dir, filepath.Base(name))
			if err := os.WriteFile(p, b, 0o600); err != nil {
				return nil, err
			}
			for i := range cmd {
				if cmd[i] == name {
					cmd[i] = p
				}
			}
		}
	}
	code, warns, err := mux.Run(cmd, func(p int) { cb(float64(p) / 100) })
	return mux.RunBack{Code: code, Warns: warns}, err
}

func (n *FarmNode) chipFor(v *media.Video) string {
	n.mu.Lock()
	info := n.info
	n.mu.Unlock()
	if info != nil {
		for _, c := range info.Chips {
			if c.OK {
				return media.ChipFor(v, c.Device)
			}
		}
	}
	return ""
}

// pause holds the programs that use the graphics chip where they are, or lets them go on.
func (n *FarmNode) pause(on bool) {
	if !on && !n.paused {
		return
	}
	n.paused = on
	s := syscall.SIGCONT
	if on {
		s = syscall.SIGSTOP
	}
	for _, p := range childrenWith("-hwaccel") {
		_ = syscall.Kill(p, s)
	}
}

// ---- the check-up

func (n *FarmNode) load() FarmLoad {
	p := &n.probe
	s := rawSample{at: time.Now()}
	readCPU(&s)
	if b, err := os.ReadFile("/proc/self/mountstats"); err == nil {
		s.nfsR, s.nfsW, s.hasNFS = nfsBytes(string(b))
	}
	readGPU(&s)
	readOurs(&s)
	o := p.prev
	l := FarmLoad{}
	if !o.at.IsZero() && s.at.Sub(o.at) < time.Second {
		l = n.lastLoad()
		return l
	}
	l.MemUsed, l.MemTotal = memory()
	if dt := s.at.Sub(o.at).Seconds(); !o.at.IsZero() {
		if all := s.busy + s.idle + s.wait - o.busy - o.idle - o.wait; all > 0 {
			l.CPU = *pctOf((s.busy - o.busy) / all * 100)
			l.Ours = oursOf(s, o, l.CPU)
		}
		if s.hasNFS && o.hasNFS && s.nfsR+s.nfsW >= o.nfsR+o.nfsW {
			l.Net = (s.nfsR + s.nfsW - o.nfsR - o.nfsW) * 8 / 1e6 / dt
		}
		if s.hasRC6 && o.hasRC6 && s.rc6 >= o.rc6 {
			l.GPU = *pctOf(100 - (s.rc6-o.rc6)/(dt*10))
		}
		ours := 0.0
		for k, v := range s.video {
			if was, ok := o.video[k]; ok && v > was {
				ours += v - was
			}
		}
		l.GPU = max(l.GPU, *pctOf(ours / (dt * 1e7)))
	}
	p.prev = s
	n.mu.Lock()
	p.last.CPUOurs = l.Ours
	p.last.CPU, p.last.GPU, p.last.Down = &l.CPU, &l.GPU, &l.Net
	p.last.MemUsed, p.last.MemTotal = l.MemUsed, l.MemTotal
	n.mu.Unlock()
	return l
}

func (n *FarmNode) lastLoad() (l FarmLoad) {
	n.mu.Lock()
	defer n.mu.Unlock()
	p := &n.probe.last
	if p.CPU != nil {
		l = FarmLoad{Ours: p.CPUOurs, CPU: *p.CPU, GPU: *p.GPU, Net: *p.Down, MemUsed: p.MemUsed, MemTotal: p.MemTotal}
	}
	return
}

func (n *FarmNode) checkUp(roots []FarmRoot) {
	info := &FarmInfo{Cores: coresHere(), Arch: runtime.GOARCH, Tools: toolVersions(), Chips: media.Chips()}
	info.Model, _ = processorName()
	var out []FarmRoot
	for _, r := range roots {
		out = append(out, lookAt(r))
	}
	if out == nil {
		out = []FarmRoot{}
	}
	n.mu.Lock()
	n.info, n.roots, n.told = info, out, false
	n.mu.Unlock()
}

// lookAt says whether a folder is here, is the same one, and can be written to.
func lookAt(r FarmRoot) FarmRoot {
	r.Seen, r.Write, r.Why = false, false, ""
	l, err := os.ReadDir(r.Path)
	if err != nil {
		r.Why = "missing"
		if !os.IsNotExist(err) { // it is there, but it does not open
			r.Why = "denied"
		}
		return r
	}
	have := map[string]bool{}
	for _, e := range l {
		have[e.Name()] = true
	}
	hit := 0
	for _, s := range r.Samples {
		if have[s] {
			hit++
		}
	}
	if hit*2 < len(r.Samples) { // (some may have gone meanwhile)
		r.Why = "other"
		return r
	}
	r.Seen = true
	if f, err := os.CreateTemp(r.Path, ".audiograft-node-*"); err == nil {
		_, e := f.WriteString("Audiograft\n")
		f.Close()
		r.Write = os.Remove(f.Name()) == nil && e == nil
	}
	return r
}

var tools3 = struct {
	sync.Mutex
	at time.Time
	v  map[string]string
}{}

// toolVersions are those of the programs whose answers must be the same everywhere.
func toolVersions() map[string]string {
	tools3.Lock()
	defer tools3.Unlock()
	if tools3.v != nil && time.Since(tools3.at) < 5*time.Minute {
		return tools3.v
	}
	tools3.v, tools3.at = map[string]string{}, time.Now()
	for _, t := range [][2]string{{"ffmpeg", "-version"}, {"mkvmerge", "--version"}} {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		b, _ := exec.CommandContext(ctx, media.Exe(t[0]), t[1]).Output()
		cancel()
		line, _, _ := strings.Cut(string(b), "\n")
		tools3.v[t[0]] = strings.TrimSpace(line)
	}
	return tools3.v
}

// ---- the same program everywhere

// EnvNode tells a program started again that it has just been replaced, by which version.
const EnvNode = "AUDIOGRAFT_NODE_GOT"

// takeProgram gets the program of the main computer and becomes it.
func (n *FarmNode) takeProgram(version string) {
	if os.Getenv(EnvNode) == version { // it was given, and is not what it says: no endless loop
		log.Printf("the version %s was received but does not start: update the image of this computer", version)
		time.Sleep(time.Minute)
		return
	}
	p := filepath.Join(n.Dir, "audiograft")
	if err := n.fetch("/api/node/program?arch="+runtime.GOARCH, p); err != nil {
		log.Printf("the version %s could not be received: %v", version, err)
		time.Sleep(20 * time.Second)
		return
	}
	if b, err := exec.Command(p, "-version").Output(); err != nil || strings.TrimSpace(string(b)) != version {
		log.Printf("the version received does not start here (%v %s)", err, strings.TrimSpace(string(b)))
		_ = os.Remove(p)
		time.Sleep(time.Minute)
		return
	}
	log.Printf("version %s received: starting again", version)
	env := append(slices.DeleteFunc(os.Environ(), func(e string) bool { return strings.HasPrefix(e, EnvNode+"=") }), EnvNode+"="+version)
	log.Printf("it did not start: %v", syscall.Exec(p, append([]string{p}, os.Args[1:]...), env))
}

// takeFFmpeg gets the ffmpeg of the main computer when it is another one than here.
func (n *FarmNode) takeFFmpeg(version string) {
	if version == "" || toolVersions()["ffmpeg"] == version {
		return
	}
	dir := filepath.Join(n.Dir, "bin")
	_ = os.MkdirAll(dir, 0o755)
	for _, t := range []string{"ffmpeg", "ffprobe"} {
		p := filepath.Join(dir, t)
		if err := n.fetch("/api/node/tool/"+t+"?arch="+runtime.GOARCH, p); err != nil {
			log.Printf("%s could not be received: %v", t, err)
			_ = os.Remove(p)
			break
		}
		if exec.Command(p, "-version").Run() != nil { // (a program that needs libraries that are not here)
			_ = os.Remove(p)
		}
	}
	media.ToolDir = dir
	tools3.Lock()
	tools3.v = nil
	tools3.Unlock()
}

func (n *FarmNode) fetch(path, to string) error {
	r, err := http.NewRequest("GET", strings.TrimRight(n.Hub, "/")+path, nil)
	if err != nil {
		return err
	}
	r.Header.Set("X-Audiograft-Code", n.Code)
	resp, err := (&http.Client{Timeout: 10 * time.Minute}).Do(r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return errors.New(resp.Status)
	}
	_ = os.MkdirAll(filepath.Dir(to), 0o755)
	f, err := os.OpenFile(to+".part", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	k, err := io.Copy(f, resp.Body)
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil && resp.ContentLength > 0 && k != resp.ContentLength {
		err = nodeErr("cut short")
	}
	if err != nil {
		_ = os.Remove(to + ".part")
		return err
	}
	return os.Rename(to+".part", to)
}
