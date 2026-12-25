//go:build cgo

package engine

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
)

// What this server can really do: its drives, its network, its processor, its graphics chips, its memory. Measured when
// the assistant opens, or when asked; the automatic part of Audiograft (pace.go) starts from it.

// Bench is one measure of the machine. MB/s everywhere, except for the Internet (Mbps).
type Bench struct {
	At       float64      `json:"at"`
	Running  string       `json:"running,omitempty"` // what is being measured now
	Pct      int          `json:"pct"`
	Busy     bool         `json:"busy,omitempty"` // files were being worked on meanwhile: the machine can do better
	Cores    int          `json:"cores"`
	CPU      float64      `json:"cpu"` // a 1080p film, times its normal speed
	MemGB    float64      `json:"mem_gb"`
	Drives   []DriveSpeed `json:"drives"`
	Internet float64      `json:"internet"`
	Chips    []media.Chip `json:"chips"`
}

// DriveSpeed is what one folder can give.
type DriveSpeed struct {
	What    string  `json:"what"` // downloads | work | library
	Path    string  `json:"path"`
	Network bool    `json:"network"`
	Write   float64 `json:"write"`
	Read    float64 `json:"read"`     // one file at a time
	ReadAll float64 `json:"read_all"` // several files at once, all together
	Files   int     `json:"files"`    // how many files at once it takes to get the most out of it
	Error   string  `json:"error,omitempty"`
}

const (
	benchFile  = ".audiograft-speedtest"
	benchChunk = 4 << 20
)

var (
	benchTime = 4 * time.Second // for each measure
	benchSize = int64(1 << 30)  // the test file, at most
	benchURL  = "https://speed.cloudflare.com/__down?bytes=50000000"
)

type benchBoard struct {
	mu  sync.Mutex
	now *Bench
}

// LastBench is the measure under way, or the last one (nil = never measured).
func (c *Ctx) LastBench() *Bench {
	c.bench.mu.Lock()
	defer c.bench.mu.Unlock()
	if c.bench.now != nil {
		b := *c.bench.now
		return &b
	}
	var b Bench
	if !c.DB.KVGet("bench", &b) {
		return nil
	}
	return &b
}

// StartBench measures the machine in the background (false = it already is). more: folders named by Radarr, Sonarr and the
// download programs, for a new installation whose library was not read yet.
func (c *Ctx) StartBench(more ...DriveSpeed) bool {
	c.bench.mu.Lock()
	defer c.bench.mu.Unlock()
	if c.bench.now != nil {
		return false
	}
	c.bench.now = &Bench{Running: "The graphics chips", Cores: runtime.NumCPU()}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				c.Warn("", "The measure of the server stopped: %v", r)
			}
			c.bench.mu.Lock()
			c.bench.now = nil
			c.bench.mu.Unlock()
		}()
		c.measureMachine(more)
	}()
	return true
}

func (c *Ctx) benchStep(pct int, step string, note func(*Bench)) {
	c.bench.mu.Lock()
	defer c.bench.mu.Unlock()
	if note != nil {
		note(c.bench.now)
	}
	c.bench.now.Pct, c.bench.now.Running = pct, step
}

func (c *Ctx) measureMachine(more []DriveSpeed) {
	_, mem := memory()
	busy := c.Worker != nil && !c.Worker.NothingRunning()
	chips := media.Chips()
	c.benchStep(10, "The processor", func(b *Bench) { b.Chips, b.MemGB, b.Busy = chips, mem, busy })
	cpu, err := media.ProcessorSpeed()
	if err != nil {
		c.Warn("", "The speed of the processor could not be measured: %v", err)
	}
	c.benchStep(25, "The Internet", func(b *Bench) { b.CPU = pyRound(cpu, 1) })
	net := internetSpeed()
	places := c.benchPlaces(more)
	for i, p := range places {
		c.benchStep(40+55*i/len(places), "The drives and the network", func(b *Bench) { b.Internet = net })
		c.speedOf(&p)
		c.benchStep(40+55*(i+1)/len(places), "The drives and the network", func(b *Bench) { b.Drives = append(b.Drives, p) })
	}
	c.benchStep(100, "", func(b *Bench) { b.At, b.Internet = Now(), net })
	b := *c.LastBench()
	c.DB.KVSet("bench", b)
	c.Logf("", "Server measured: %d cores, a 1080p film read %.1f times faster than normal, Internet %.0f Mbps, %d drive(s), %d graphics chip(s)", b.Cores, b.CPU, b.Internet, len(b.Drives), len(b.Chips))
}

// benchPlaces are the folders that matter: the downloads, the work folder, and one library folder per drive.
func (c *Ctx) benchPlaces(more []DriveSpeed) []DriveSpeed {
	cfg := c.Config()
	var out []DriveSpeed
	seen := map[string]bool{}
	add := func(what, dir string) {
		if dir == "" || filepath.Clean(dir) == "/" || !filepath.IsAbs(dir) {
			return
		}
		m := mountOf(dir)
		if m.point == "" || seen[m.source] || len(out) >= 5 {
			return
		}
		if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
			return
		}
		seen[m.source] = true
		out = append(out, DriveSpeed{What: what, Path: dir, Network: networkFS(m.fs)})
	}
	if d := c.Disk(); d != nil {
		add("downloads", d.Path)
	}
	add("work", strings.TrimSpace(config.Str(cfg, "after.work_dir")))
	dirs := map[string]int{}
	for _, it := range c.DB.ListItems() {
		dirs[filepath.Dir(filepath.Dir(c.Local(it.Path)))]++
	}
	var l []string
	for d := range dirs {
		l = append(l, d)
	}
	slices.SortFunc(l, func(a, b string) int { return dirs[b] - dirs[a] })
	for _, d := range l[:min(len(l), 50)] {
		add("library", d)
	}
	for _, d := range more {
		add(d.What, d.Path)
	}
	return out
}

type mount struct{ source, point, fs string }

// mountOf finds the drive or the network share a folder is on.
func mountOf(dir string) (best mount) {
	b, _ := os.ReadFile("/proc/self/mountinfo")
	dir = filepath.Clean(dir)
	for _, l := range strings.Split(string(b), "\n") {
		left, right, ok := strings.Cut(l, " - ")
		f, g := strings.Fields(left), strings.Fields(right)
		if !ok || len(f) < 5 || len(g) < 2 {
			continue
		}
		p := strings.ReplaceAll(f[4], `\040`, " ")
		if (dir == p || p == "/" || strings.HasPrefix(dir, p+"/")) && len(p) >= len(best.point) {
			best = mount{g[1], p, g[0]}
		}
	}
	return best
}

func networkFS(fs string) bool {
	return strings.HasPrefix(fs, "nfs") || slices.Contains([]string{"cifs", "smb3", "fuse.sshfs", "fuse.rclone", "9p", "ceph", "fuse.glusterfs"}, fs)
}

// speedOf writes a test file, removes it, and reads what is there: real films when there are some (a file just written is
// still in the memory of the other server), else the test file.
func (c *Ctx) speedOf(d *DriveSpeed) {
	p := filepath.Join(d.Path, benchFile)
	removeQuiet(p)
	defer removeQuiet(p)
	size := min(benchSize, int64(freeBytes(d.Path)/10))
	if size < benchChunk*4 {
		d.Error = "not enough free space"
		return
	}
	w, err := writeSpeed(p, size)
	if err != nil {
		d.Error = short(err.Error(), 160)
		return
	}
	d.Write = w
	files := c.bigFiles(d.Path, 4)
	if len(files) == 0 {
		media.DropCache(p)
		files = []string{p}
	}
	for n := 1; n <= 4; n *= 2 {
		v := readSpeed(files, n)
		if n == 1 {
			d.Read, d.ReadAll, d.Files = v, v, 1
		} else if v > d.ReadAll*1.1 { // really faster with more files at once
			d.ReadAll, d.Files = v, n
		}
	}
}

func writeSpeed(path string, size int64) (float64, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return 0, err
	}
	buf := make([]byte, benchChunk) // random: a drive that compresses would cheat
	_, _ = rand.Read(buf)
	done, t0 := int64(0), time.Now()
	for done < size && time.Since(t0) < benchTime && err == nil {
		buf[done/benchChunk%benchChunk]++
		_, err = f.Write(buf)
		done += benchChunk
	}
	err = errors.Join(err, f.Sync(), f.Close())
	if err != nil {
		return 0, err
	}
	return mbs(done, time.Since(t0)), nil
}

// readSpeed reads n places at the same time, spread over the files.
func readSpeed(files []string, n int) float64 {
	var total atomic.Int64
	var wg sync.WaitGroup
	t0 := time.Now()
	end := t0.Add(benchTime)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			f, err := os.Open(files[i%len(files)])
			if err != nil {
				return
			}
			defer f.Close()
			defer media.DropCache(files[i%len(files)])
			fi, err := f.Stat()
			if err != nil || fi.Size() < benchChunk {
				return
			}
			at := fi.Size() / int64(n*2+3) * int64(2*i+1) // each at its own place, never read a moment ago
			buf := make([]byte, benchChunk)
			for time.Now().Before(end) {
				k, err := f.ReadAt(buf, at)
				total.Add(int64(k))
				if at += int64(k); err != nil {
					if err != io.EOF || k == 0 && at == 0 {
						return
					}
					return
				}
			}
		}(i)
	}
	wg.Wait()
	return mbs(total.Load(), time.Since(t0))
}

func mbs(n int64, d time.Duration) float64 { return pyRound(float64(n)/1e6/max(d.Seconds(), 0.001), 0) }

// bigFiles are films already on that drive, one per folder.
func (c *Ctx) bigFiles(dir string, n int) []string {
	var out []string
	home := mountOf(dir).source
	for _, it := range c.DB.ListItems() {
		if len(out) >= n {
			break
		}
		if p := c.Local(it.Path); it.Size > 2<<30 && strings.HasPrefix(p, dir+"/") && mountOf(p).source == home {
			if fi, err := os.Stat(p); err == nil && fi.Size() > 2<<30 {
				out = append(out, p)
			}
		}
	}
	if len(out) > 0 {
		return out
	}
	seen := 0 // the library was not read yet: a look at its first folders
	_ = filepath.WalkDir(dir, func(p string, e os.DirEntry, err error) error {
		if seen++; seen > 3000 || len(out) >= n {
			return filepath.SkipAll
		}
		if err != nil { // a folder this program may not open
			return nil
		}
		if !e.IsDir() && isVideo(p) {
			if fi, err := e.Info(); err == nil && fi.Size() > 2<<30 {
				out = append(out, p)
				return filepath.SkipDir
			}
		}
		return nil
	})
	return out
}

// internetSpeed downloads for a few seconds from a public speed test, eight lines at a time (Mbps, 0 = not reached).
func internetSpeed() float64 {
	ctx, cancel := context.WithTimeout(context.Background(), benchTime+2*time.Second)
	defer cancel()
	var total atomic.Int64
	var wg sync.WaitGroup
	t0 := time.Now()
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, 256<<10)
			for ctx.Err() == nil {
				r, err := http.NewRequestWithContext(ctx, "GET", benchURL, nil)
				if err != nil {
					return
				}
				res, err := http.DefaultClient.Do(r)
				if err != nil {
					return
				}
				for err == nil {
					var k int
					k, err = res.Body.Read(buf)
					total.Add(int64(k))
				}
				res.Body.Close()
				if res.StatusCode != 200 {
					return
				}
			}
		}()
	}
	wg.Wait()
	if total.Load() < 1<<20 {
		return 0
	}
	return pyRound(float64(total.Load())*8/1e6/time.Since(t0).Seconds(), 0)
}

func (b *Bench) String() string { return fmt.Sprintf("%+v", *b) }
