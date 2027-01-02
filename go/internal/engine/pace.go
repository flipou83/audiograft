//go:build cgo

package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/flipou83/audiograft/internal/config"
)

// How many films are assembled at the same time, when the settings leave it to the server. Every machine has its own
// narrow place: the processor, the memory, the drives or the network. Instead of guessing which, Audiograft adds a film
// while everything still has room, and takes one away when something is full. What one film costs is learned meanwhile.

type pacer struct {
	mu     sync.Mutex
	n      int    // films at once, decided by the server (0 = not yet)
	calm   int    // measures in a row with room to spare
	full   int    // ... with something full
	Why    string // what holds it back
	Cost   FilmCost
	ticks  map[string]float64 // process -> processor time already counted
	at     time.Time
	loaded bool
}

// FilmCost is what the assembly of one film takes, on average.
type FilmCost struct {
	Cores float64 `json:"cores"`
	MemGB float64 `json:"mem_gb"`
	N     int     `json:"n"` // how many measures it comes from
}

const paceEvery = 10 * time.Second

func (w *Worker) paceLoop() {
	w.c.forgetTests()
	for {
		select {
		case <-w.stop:
			return
		case <-time.After(paceEvery):
		}
		if w.c.anyAssembly() {
			w.c.pace.look(w.c)
		}
	}
}

func (c *Ctx) anyAssembly() bool {
	h, q := c.builds.count()
	s, _ := c.sounds.count()
	v, _ := c.checks.count()
	return h+q+s+v > 0
}

// startPace is the number of films to begin with, and the most this machine may reach.
// alone: one of its drives is slower with several files than with one.
func startPace(cores int, memGB float64, alone bool) (start, most int) {
	if alone {
		return 1, 1
	}
	switch {
	case cores <= 2:
		start, most = 1, 2
	case cores <= 4:
		start, most = 2, 3
	case cores <= 8:
		start, most = 2, 4
	default:
		start, most = 3, 6
	}
	if memGB > 0 && memGB < 4 {
		start, most = 1, 1
	} else if memGB > 0 && memGB < 8 {
		start, most = min(start, 2), 2
	}
	return
}

// aloneDrive: the measure found a drive that several files at once slow down (a hard disk, most often).
func (c *Ctx) aloneDrive() bool {
	b := c.LastBench()
	return b != nil && slices.ContainsFunc(b.Drives, func(d DriveSpeed) bool { return d.Alone })
}

func (p *pacer) films(c *Ctx) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.n == 0 {
		_, mem := memory()
		p.n, _ = startPace(coresHere(), mem, c.aloneDrive())
	}
	return p.n
}

// load is what the machine has left, in one look.
type load struct {
	cpu, wait, net float64 // percent (net: of the best the library has ever given)
	freeGB, memGB  float64
	busy, waiting  int  // films being assembled, films in line
	helped         bool // another computer takes a part of the work
	alone          bool // a drive that wants one file at a time
}

func (p *pacer) look(c *Ctx) {
	s := c.Server()
	l := load{helped: c.coresElsewhere() > 0, alone: c.aloneDrive(), freeGB: s.MemTotal - s.MemUsed, memGB: s.MemTotal}
	if s.CPU == nil {
		return // the first look only sets the clock
	}
	l.cpu = *s.CPU
	if s.IOWait != nil {
		l.wait = *s.IOWait
	}
	if s.LibRead != nil && s.LibMax > 0 {
		l.net = max(*s.LibRead, *s.LibWrite) / s.LibMax * 100
	}
	l.busy, l.waiting = c.builds.count()
	p.learn(c, l)
	if msg := p.decide(l, coresHere()); msg != "" {
		c.Log("", msg)
	}
}

// decide moves by one film at a time: up after a minute with room everywhere and films waiting, down after a minute with
// something full, at once when the memory runs out.
func (p *pacer) decide(l load, cores int) string {
	start, most := startPace(cores, l.memGB, l.alone)
	if l.helped && most > 1 {
		most++
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.n == 0 {
		p.n = start
	}
	if p.n > most {
		p.n = most
	}
	need := max(p.Cost.MemGB, 0.3)
	short := l.memGB > 0 && l.freeGB < max(0.5, l.memGB*0.06)
	why := ""
	switch {
	case short:
		why = "the memory"
	case l.wait >= 25:
		why = "the drives"
	case l.net >= 90:
		why = "the network of the library"
	case l.cpu >= 92:
		why = "the processor"
	}
	p.Why = why
	if short && p.n > 1 {
		p.n--
		p.calm, p.full = 0, 0
		return fmt.Sprintf("Films assembled at once: %d, because %s is full", p.n, why)
	}
	if why != "" {
		p.calm = 0
		if p.full++; p.full >= 6 && p.n > start {
			p.n--
			p.full = 0
			return fmt.Sprintf("Films assembled at once: %d, because %s is full", p.n, why)
		}
		return ""
	}
	p.full = 0
	room := l.cpu+100*max(p.Cost.Cores, 0.5)/float64(max(cores, 1)) < 95 && l.wait < 15 && l.net < 75 && l.freeGB-need > max(1, l.memGB*0.1)
	if !room || l.waiting == 0 || l.busy < p.n || p.n >= most {
		p.calm = 0
		return ""
	}
	if p.calm++; p.calm >= 6 {
		p.n++
		p.calm = 0
		return fmt.Sprintf("Films assembled at once: %d, the server has room for one more", p.n)
	}
	return ""
}

// learn measures the programs at work for the films (ffmpeg, mkvmerge...): their memory, and the processor they use.
func (p *pacer) learn(c *Ctx, l load) {
	mem, cpu := ourPrograms()
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.loaded {
		p.loaded = true
		c.DB.KVGet("film_cost", &p.Cost)
	}
	used := 0.0
	for k, v := range cpu {
		if was, ok := p.ticks[k]; ok && v > was {
			used += v - was
		}
	}
	dt := time.Since(p.at).Seconds()
	first := p.at.IsZero()
	p.ticks, p.at = cpu, time.Now()
	if first || dt > 60 || l.busy == 0 || len(cpu) == 0 {
		return
	}
	k := 0.05 // the last hundred looks or so
	if p.Cost.N < 20 {
		k = 1 / float64(p.Cost.N+1)
	}
	p.Cost.Cores += (used/dt/float64(l.busy) - p.Cost.Cores) * k
	p.Cost.MemGB += (mem/float64(l.busy) - p.Cost.MemGB) * k
	if p.Cost.N++; p.Cost.N%30 == 0 {
		c.DB.KVSet("film_cost", p.Cost)
	}
}

// ourPrograms adds up the memory (GB) of the programs this one started, and gives the seconds of processor each has used.
func ourPrograms() (memGB float64, cpu map[string]float64) {
	cpu = map[string]float64{}
	me := strconv.Itoa(os.Getpid())
	l, _ := filepath.Glob("/proc/[0-9]*/stat")
	for _, p := range l {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		// pid (name) state ppid ... utime(14) stime(15) ... starttime(22) ... rss(24, in pages)
		s := string(b)
		i := strings.LastIndexByte(s, ')')
		if i < 0 {
			continue
		}
		f := strings.Fields(s[i+1:])
		if len(f) < 22 || f[1] != me {
			continue
		}
		num := func(k int) float64 { v, _ := strconv.ParseFloat(f[k], 64); return v }
		memGB += num(21) * float64(os.Getpagesize()) / (1 << 30)
		cpu[filepath.Base(filepath.Dir(p))+":"+f[19]] = (num(11) + num(12)) / 100
	}
	return memGB, cpu
}

// PaceNow is what the page shows of the choice.
func (c *Ctx) PaceNow() map[string]any {
	n := c.assembliesAtOnce()
	c.pace.mu.Lock()
	defer c.pace.mu.Unlock()
	return map[string]any{"films": n, "auto": config.Int(c.Config(), "finalize_workers") <= 0, "why": c.pace.Why, "cost": c.pace.Cost}
}
