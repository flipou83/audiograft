//go:build cgo

package engine

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// What the server is doing right now (processor, disks, network of the library, graphics chip), and what the work is
// waiting for. Read from the kernel, only when a page asks for it.

// ServerState is the answer of /api/server. A nil figure = this machine does not say it.
type ServerState struct {
	CPU      *float64   `json:"cpu"`              // percent of all the cores
	CPUOurs  float64    `json:"cpu_ours"`         // the part of it that is Audiograft
	GPUOurs  bool       `json:"gpu_ours"`         // the chip works for Audiograft
	Works    []WorkNow  `json:"works"`            // what this computer is doing
	Update   bool       `json:"update,omitempty"` // nothing new starts: an update waits for the running files
	IOWait   *float64   `json:"iowait"`           // percent of the time spent waiting for the disks
	Cores    int        `json:"cores"`            //
	MemUsed  float64    `json:"mem_used"`         // GB
	MemTotal float64    `json:"mem_total"`        // GB
	Down     *float64   `json:"down"`             // Mbps received by the download programs
	LibRead  *float64   `json:"lib_read"`         // Mbps read from the library over the network (NFS)
	LibWrite *float64   `json:"lib_write"`        // Mbps written to it
	LibMax   float64    `json:"lib_max"`          // Mbps, the best seen or measured in one direction
	DownMax  float64    `json:"down_max"`         // Mbps, the best the Internet has given
	GPU      *float64   `json:"gpu"`              // percent of the time the graphics chip is awake, or its video part for our checks
	GPUOn    bool       `json:"gpu_on"`           // the chip is used for the checks
	Disk     *DiskState `json:"disk"`             // the drive of the downloads
	Room     *RoomState `json:"room"`             // the drives of the films
	Check    CheckState `json:"check"`            //
	Steps    []StepNow  `json:"steps"`            // what the files being assembled are doing
	Blocks   []Block    `json:"blocks"`           // what the work is waiting for, the most important first
	TS       float64    `json:"ts"`
	Label    string     `json:"label,omitempty"`   // the name of this computer
	Helpers  []Helper   `json:"helpers,omitempty"` // the other computers that take a part of the work
}

// StepNow is how many files are at one step of the assembly.
type StepNow struct {
	Name string `json:"name"`
	N    int    `json:"n"`
	Wait bool   `json:"wait"`
}

// Block is one thing that slows the work down. Level: ok, wait, bad.
type Block struct {
	Level string `json:"level"`
	Text  string `json:"text"`
	Tip   string `json:"tip,omitempty"`
}

type rawSample struct {
	at               time.Time
	busy, idle, wait float64
	ours             float64 // the part of busy that is this program and what it has started
	nfsR, nfsW       float64
	hasNFS           bool
	rc6              float64
	hasRC6           bool
	video            map[string]float64 // process:client -> ns of the video part
}

type serverProbe struct {
	mu   sync.Mutex
	prev rawSample
	last ServerState
	peak speedPeaks
	down *float64
	dAt  time.Time
}

func readCPU(s *rawSample) (cores int) {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0
	}
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) > 5 && f[0] == "cpu" {
			var v [9]float64
			for i := 1; i < len(f) && i < 9; i++ {
				v[i], _ = strconv.ParseFloat(f[i], 64)
			}
			s.idle, s.wait = v[4], v[5]
			s.busy = v[1] + v[2] + v[3] + v[6] + v[7] + v[8]
		} else if len(f) > 0 && strings.HasPrefix(f[0], "cpu") {
			cores++
		}
	}
	return cores
}

// nfsBytes adds up what was read from and written to the NFS servers (the same mount shown twice counts once).
func nfsBytes(text string) (r, w float64, ok bool) {
	seen, dev, nfs := map[string]bool{}, "", false
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) > 7 && f[0] == "device" {
			dev, nfs = f[1], strings.HasPrefix(f[7], "nfs")
		} else if nfs && len(f) > 6 && f[0] == "bytes:" {
			k := dev + strings.Join(f, " ")
			if seen[k] {
				continue
			}
			seen[k], ok = true, true
			a, _ := strconv.ParseFloat(f[5], 64)
			b, _ := strconv.ParseFloat(f[6], 64)
			r, w = r+a, w+b
		}
	}
	return
}

func readGPU(s *rawSample) {
	for _, g := range []string{"/sys/class/drm/card*/gt/gt0/rc6_residency_ms", "/sys/class/drm/card*/power/rc6_residency_ms"} {
		l, _ := filepath.Glob(g)
		for _, p := range l {
			if b, err := os.ReadFile(p); err == nil {
				if v, err := strconv.ParseFloat(strings.TrimSpace(string(b)), 64); err == nil {
					s.rc6, s.hasRC6 = v, true
					break
				}
			}
		}
		if s.hasRC6 {
			break
		}
	}
	s.video = map[string]float64{}
	procs, _ := filepath.Glob("/proc/[0-9]*/comm")
	for _, p := range procs {
		if b, _ := os.ReadFile(p); strings.TrimSpace(string(b)) != "ffmpeg" {
			continue
		}
		fds, _ := filepath.Glob(filepath.Join(filepath.Dir(p), "fdinfo", "*"))
		for _, fd := range fds {
			b, err := os.ReadFile(fd)
			if err != nil || !strings.Contains(string(b), "drm-engine-video") {
				continue
			}
			client, ns := "", 0.0
			for _, l := range strings.Split(string(b), "\n") {
				k, v, _ := strings.Cut(l, ":")
				switch v = strings.TrimSpace(v); k {
				case "drm-client-id":
					client = v
				case "drm-engine-video":
					ns, _ = strconv.ParseFloat(strings.Fields(v + " 0")[0], 64)
				}
			}
			s.video[filepath.Base(filepath.Dir(p))+":"+client] = ns
		}
	}
}

func memory() (used, total float64) {
	b, _ := os.ReadFile("/proc/meminfo")
	free := 0.0
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		v, _ := strconv.ParseFloat(f[1], 64)
		switch f[0] {
		case "MemTotal:":
			total = v / (1 << 20)
		case "MemAvailable:":
			free = v / (1 << 20)
		}
	}
	return total - free, total
}

func pctOf(v float64) *float64 { v = max(0, min(100, v)); return &v }

// Server measures the machine. Two pages open at once share the same measure.
func (c *Ctx) Server() ServerState {
	p := &c.server
	p.mu.Lock()
	defer p.mu.Unlock()
	if time.Since(p.prev.at) < 2*time.Second && p.last.TS > 0 {
		return p.last
	}
	s := rawSample{at: time.Now()}
	st := ServerState{TS: Now(), Cores: readCPU(&s), Disk: c.Disk(), Room: c.LibraryRoom(), Check: c.checks.state()}
	st.MemUsed, st.MemTotal = memory()
	if b, err := os.ReadFile("/proc/self/mountstats"); err == nil {
		s.nfsR, s.nfsW, s.hasNFS = nfsBytes(string(b))
	}
	readGPU(&s)
	readOurs(&s)
	o := p.prev
	if dt := s.at.Sub(o.at).Seconds(); !o.at.IsZero() && dt < 120 {
		if all := s.busy + s.idle + s.wait - o.busy - o.idle - o.wait; all > 0 {
			st.CPU, st.IOWait = pctOf((s.busy-o.busy)/all*100), pctOf((s.wait-o.wait)/all*100)
			st.CPUOurs = oursOf(s, o, *st.CPU)
		}
		if s.hasNFS && o.hasNFS && s.nfsR >= o.nfsR && s.nfsW >= o.nfsW {
			r, w := (s.nfsR-o.nfsR)*8/1e6/dt, (s.nfsW-o.nfsW)*8/1e6/dt
			st.LibRead, st.LibWrite = &r, &w
		}
		if s.hasRC6 && o.hasRC6 && s.rc6 >= o.rc6 {
			st.GPU = pctOf(100 - (s.rc6-o.rc6)/(dt*10))
		}
		ours := 0.0
		for k, v := range s.video {
			if was, ok := o.video[k]; ok && v > was {
				ours += v - was
			}
		}
		if v := ours / (dt * 1e7); v > 0 && (st.GPU == nil || v > *st.GPU) {
			st.GPU = pctOf(v)
		}
	}
	p.prev = s
	st.GPUOn = c.gpuDevice() != ""
	if time.Since(p.dAt) > 5*time.Second {
		p.dAt = time.Now()
		p.down = c.downSpeed()
	}
	st.Down = p.down
	c.peaks(p, &st)
	st.Steps = c.assemblySteps()
	st.Blocks = c.blocks(st)
	works := c.worksNow()
	st.Label, st.Helpers = c.helpers(works)
	st.Works = works[""]
	st.GPUOurs = slices.ContainsFunc(st.Works, func(w WorkNow) bool { return w.Chip })
	st.Update = c.Worker != nil && c.Worker.Draining()
	p.last = st
	return st
}

// speedPeaks are the best speeds this server has shown, at work or in the test: the full scale of the bars.
type speedPeaks struct{ Lib, Down, saved float64 }

func (c *Ctx) peaks(p *serverProbe, st *ServerState) {
	if p.peak.saved == 0 {
		c.DB.KVGet("speed_peaks", &p.peak)
		p.peak.saved = Now()
	}
	if b := c.LastBench(); b != nil && b.At > 0 {
		p.peak.Down = max(p.peak.Down, b.Internet)
		for _, d := range b.Drives {
			if d.Network {
				p.peak.Lib = max(p.peak.Lib, 8*d.ReadAll, 8*d.WriteAll)
			}
		}
	}
	was := p.peak
	if st.LibRead != nil {
		p.peak.Lib = max(p.peak.Lib, *st.LibRead, *st.LibWrite)
	}
	if st.Down != nil {
		p.peak.Down = max(p.peak.Down, *st.Down)
	}
	if p.peak != was && Now()-p.peak.saved > 600 {
		p.peak.saved = Now()
		c.DB.KVSet("speed_peaks", p.peak)
	}
	st.LibMax, st.DownMax = p.peak.Lib, p.peak.Down
}

// downSpeed is what the download programs receive now, from the lines of the page (nothing more is asked of them).
func (c *Ctx) downSpeed() *float64 {
	sum, known := 0.0, false
	for _, l := range UsenetLoaders(c.Config()) {
		if v, err := c.usenetFor(l.ID).Speed(); err == nil {
			sum, known = sum+v*8, true
		}
	}
	if !known {
		return nil
	}
	return &sum
}

// assemblySteps counts the files at each step of the assembly.
func (c *Ctx) assemblySteps() []StepNow {
	if c.Worker == nil {
		return nil
	}
	count := map[string]*StepNow{}
	var order []string
	add := func(name string, wait bool) {
		if count[name] == nil {
			count[name] = &StepNow{Name: name, Wait: wait}
			order = append(order, name)
		}
		count[name].N++
	}
	w := c.Worker
	w.mu.Lock()
	var keys []string
	queued := 0
	for t := range w.running {
		if t.Kind == "finalize" {
			keys = append(keys, t.Key)
		}
	}
	for t := range w.queued {
		if t.Kind == "finalize" && !w.running[t] {
			queued++
		}
	}
	w.mu.Unlock()
	c.mu.Lock()
	for _, k := range keys {
		text := ""
		if s := c.steps[k]; s != nil {
			text = s.text
		}
		switch {
		case strings.HasPrefix(text, "Waiting for the video check"):
			add("Waiting for the video check", true)
		case strings.HasPrefix(text, "Waiting for the assembly"):
			add("Waiting for the assembly", true)
		case strings.HasPrefix(text, "Waiting for the sound check"):
			add("Waiting for the sound check", true)
		case strings.HasPrefix(text, "Check of the added sound"):
			add("Sound check", false)
		case strings.HasPrefix(text, "Video check"), strings.HasPrefix(text, "Quick video check"), strings.HasPrefix(text, "Checking the integrity"):
			add("Video check", false)
		case strings.HasPrefix(text, "Verifying"), strings.HasPrefix(text, "Comparing"):
			add("Verification of the result", false)
		case strings.HasPrefix(text, "Assembling"):
			add("Assembly of the tracks", false)
		case strings.HasPrefix(text, "Cleaning"):
			add("Cleaning", false)
		case strings.Contains(text, "disk") || strings.Contains(text, "space"):
			add("Waiting for disk space", true)
		default:
			add("Putting the file in place", false)
		}
	}
	c.mu.Unlock()
	if queued > 0 {
		add("Waiting for their turn", true)
		count["Waiting for their turn"].N = queued
	}
	out := []StepNow{}
	for _, k := range order {
		out = append(out, *count[k])
	}
	return out
}

func (c *Ctx) blocks(s ServerState) []Block {
	out := []Block{}
	add := func(level, tip, f string, a ...any) {
		out = append(out, Block{Level: level, Text: fmt.Sprintf(f, a...), Tip: tip})
	}
	if x := c.WaitingFor(); x != "" {
		add("bad", "The work goes on by itself as soon as it is back.", "%s does not answer", x)
	}
	c.out.mu.Lock()
	for _, app := range []string{"Radarr", "Sonarr"} {
		if c.out.apps[app] != nil {
			add("bad", "Its files wait, those of the other program go on.", "%s does not answer", app)
		}
	}
	c.out.mu.Unlock()
	if s.Disk != nil && s.Disk.Low {
		add("bad", "Nothing to do: the files being assembled give their room back.", "%s", s.Disk.text())
	}
	for _, x := range c.Waves() {
		add("bad", "It is not the fault of the films: their new tries wait until something succeeds, or an hour has passed.", "%d films failed for the same reason within the hour: %s", x.Files, x.Title)
	}
	if n := s.Check.Waiting; n > 0 && s.Check.Idle > 600 {
		add("bad", "It is stopped by itself after 15 minutes without a movement, and the line goes on.", "The video check of '%s' has not moved for %d min: %d films wait behind it", short(s.Check.Title, 50), s.Check.Idle/60, n)
	} else if n > 0 && s.Check.FPS > 0 {
		who := "the graphics chip"
		if !s.Check.GPU {
			who = "the processor"
		}
		add("wait", "One film at a time is as fast as several together, and the first ones are ready sooner.", "%d film(s) wait for the video check: '%s' is at %.0f %%, %.0f frames/s by %s, %s left", n,
			short(s.Check.Title, 50), s.Check.Pct, s.Check.FPS, who, minutes(s.Check.ETA))
	} else if n > 0 {
		add("wait", "One film at a time is as fast as several together, and the first ones are ready sooner.", "%d film(s) wait for the video check: '%s' is at %.0f %%", n, short(s.Check.Title, 50), s.Check.Pct)
	}
	if s.Check.Busy && s.Check.Reason != "" {
		add("wait", "The film is read by the processor instead: it is as reliable, only slower.", "The graphics chip cannot read '%s'", short(s.Check.Title, 50))
	}
	if s.IOWait != nil && *s.IOWait >= 25 {
		add("wait", "The files are bigger than what the disks can give at once.", "The disks are the limit: the processor waits for them %.0f %% of the time", *s.IOWait)
	}
	if s.CPU != nil && *s.CPU >= 90 {
		add("wait", "All of it goes to your films: there is nothing to do, the line goes as fast as this processor can.", "The processor is at its limit (%.0f %%)", *s.CPU)
	}
	if s.LibRead != nil && *s.LibRead+*s.LibWrite >= 8000 {
		add("wait", "", "The network to the library is at its limit (%.0f Mbps)", *s.LibRead+*s.LibWrite)
	}
	return out
}
