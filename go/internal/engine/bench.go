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
	"strconv"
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
	Threads  int          `json:"threads"` // of the processor itself: Docker may give only some of them
	Model    string       `json:"model"`
	CPU      float64      `json:"cpu"`     // a 1080p film, times its normal speed, if nothing else ran
	CPUOne   float64      `json:"cpu_one"` // ... with one core
	CPUNow   float64      `json:"cpu_now"` // ... with what the other programs left at that moment
	Load     float64      `json:"load"`    // percent of the processor the others were using
	MemGB    float64      `json:"mem_gb"`
	Drives   []DriveSpeed `json:"drives"`
	Internet float64      `json:"internet"`
	Chips    []media.Chip `json:"chips"`
}

// DriveSpeed is what one folder can give.
type DriveSpeed struct {
	What       string  `json:"what"` // downloads | work | library
	Path       string  `json:"path"`
	Network    bool    `json:"network"`
	Write      float64 `json:"write"`       // one file at a time
	WriteAll   float64 `json:"write_all"`   // several files at once, all together
	WriteFiles int     `json:"write_files"` // how many files at once it takes to get the most out of it
	Read       float64 `json:"read"`
	ReadAll    float64 `json:"read_all"`
	Files      int     `json:"files"`
	Both       float64 `json:"both"`  // two files read while two are written, all together
	Alone      bool    `json:"alone"` // several files at once are slower than one: a hard disk
	// the long test
	LongGB  int     `json:"long_gb,omitempty"`  // how much was written
	CacheGB int     `json:"cache_gb,omitempty"` // after how much it slowed down (0 = it did not)
	Steady  float64 `json:"steady,omitempty"`   // the speed at the end
	Error   string  `json:"error,omitempty"`
}

const (
	benchFile  = ".audiograft-speedtest"
	benchChunk = 4 << 20
)

var (
	benchTime = 4 * time.Second // for each measure
	benchSize = int64(4 << 30)  // what one measure writes, at most
	benchURL  = "https://speed.cloudflare.com/__down?bytes=50000000"
)

type benchBoard struct {
	mu   sync.Mutex
	now  *Bench
	stop atomic.Bool // the long test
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
	c.bench.now = &Bench{Running: "The graphics chips", Cores: coresHere()}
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
	c.benchStep(8, "Waiting for the processor to be calm", func(b *Bench) { b.Chips, b.MemGB, b.Busy = chips, mem, busy })
	taken := waitCalm()
	c.benchStep(12, "The processor", nil)
	one, err := media.ProcessorSpeed(1)
	all, err2 := media.ProcessorSpeed(0)
	if err = errors.Join(err, err2); err != nil {
		c.Warn("", "The speed of the processor could not be measured: %v", err)
	}
	c.benchStep(25, "The Internet", func(b *Bench) {
		b.Model, b.Threads = processorName()
		b.Load, b.CPUNow, b.CPUOne = pyRound(taken, 0), pyRound(all, 1), pyRound(one, 1)
		b.CPU = pyRound(all/max(0.2, 1-taken/100), 1) // what the others were using is given back
	})
	net := internetSpeed()
	places := c.benchPlaces(more)
	var before Bench
	c.DB.KVGet("bench", &before)
	for i, p := range places {
		c.benchStep(40+55*i/len(places), "The drives and the network", func(b *Bench) { b.Internet = net })
		c.speedOf(&p)
		for _, o := range before.Drives { // the long test is not done again each time
			if o.Path == p.Path {
				p.LongGB, p.CacheGB, p.Steady = o.LongGB, o.CacheGB, o.Steady
			}
		}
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

// speedOf tries a folder the way the work uses it: one file, then two, then four at the same time, first written, then
// read, then both together. A drive can be fast with one file and slow with four (a hard disk), or the other way round.
// What is read are real films when there are some (a file just written is still in the memory of the other server).
func (c *Ctx) speedOf(d *DriveSpeed) {
	defer c.testFiles(d.Path)()
	size := min(benchSize, int64(freeBytes(d.Path)/20))
	if size < benchChunk*4 {
		d.Error = "not enough free space"
		return
	}
	for n := 1; n <= 4; n *= 2 {
		v, err := writeSpeed(d.Path, n, size)
		if err != nil {
			d.Error = short(err.Error(), 160)
			return
		}
		if n == 1 {
			d.Write, d.WriteAll, d.WriteFiles = v, v, 1
		} else if v > d.WriteAll*1.1 { // really faster with more files at once
			d.WriteAll, d.WriteFiles = v, n
		}
		d.Alone = d.Alone || v < d.Write*0.7
	}
	films := c.bigFiles(d.Path, 4)
	if len(films) == 0 {
		for i := 0; i < 4; i++ {
			p := testFile(d.Path, i)
			media.DropCache(p)
			films = append(films, p)
		}
	}
	for n := 1; n <= 4; n *= 2 {
		v := readSpeed(films, n, 0)
		if n == 1 {
			d.Read, d.ReadAll, d.Files = v, v, 1
		} else if v > d.ReadAll*1.1 {
			d.ReadAll, d.Files = v, n
		}
		d.Alone = d.Alone || v < d.Read*0.7
	}
	read := make(chan float64, 1)
	go func() { read <- readSpeed(films, 2, 2) }()
	w, _ := writeSpeed(d.Path, 2, size*2) // (over the test files: the films read are not touched)
	d.Both = w + <-read
}

func testFile(dir string, i int) string {
	return filepath.Join(dir, fmt.Sprintf("%s.%d", benchFile, i))
}

// testFiles notes where test files are about to be written, and returns what removes them. A program that is stopped
// meanwhile removes them when it starts again (forgetTests).
func (c *Ctx) testFiles(dir string) func() {
	clear := func() {
		for i := 0; i < 4; i++ {
			removeQuiet(testFile(dir, i))
		}
		c.DB.KVDel("bench_dir")
	}
	clear()
	c.DB.KVSet("bench_dir", dir)
	return clear
}

func (c *Ctx) forgetTests() {
	var dir string
	if c.DB.KVGet("bench_dir", &dir) && dir != "" {
		c.testFiles(dir)()
	}
}

// writeSpeed writes n files at the same time, and counts the time it takes until all is really on the drive.
func writeSpeed(dir string, n int, size int64) (float64, error) {
	var total atomic.Int64
	errs := make(chan error, n)
	t0 := time.Now()
	for i := 0; i < n; i++ {
		go func(i int) {
			f, err := os.OpenFile(testFile(dir, i), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
			if err != nil {
				errs <- err
				return
			}
			buf := randomChunk()
			for done := int64(0); done < size/int64(n) && time.Since(t0) < benchTime && err == nil; done += benchChunk {
				buf[done/benchChunk%benchChunk]++
				_, err = f.Write(buf)
				total.Add(benchChunk)
			}
			errs <- errors.Join(err, f.Sync(), f.Close())
		}(i)
	}
	var err error
	for i := 0; i < n; i++ {
		err = errors.Join(err, <-errs)
	}
	if err != nil {
		return 0, err
	}
	return mbs(total.Load(), time.Since(t0)), nil
}

func randomChunk() []byte { // random: a drive that compresses would cheat
	b := make([]byte, benchChunk)
	_, _ = rand.Read(b)
	return b
}

// ---- the long test

// An SSD takes in the first gigabytes very fast (its cache), then slows down, sometimes a lot. Only a long writing shows
// it, so this one is asked for: it stops as soon as the drop is seen, or after longMax.
var (
	longMax  = 150 // GB
	longStep = int64(1e9)
	longTime = 15 * time.Minute
)

// StartLongTest writes to the download drive for a long time, in the background (false = a measure is under way).
func (c *Ctx) StartLongTest() bool {
	b := c.LastBench()
	if b == nil || b.Running != "" {
		return false
	}
	at := slices.IndexFunc(b.Drives, func(d DriveSpeed) bool { return !d.Network && d.Error == "" && d.What != "library" })
	if at < 0 {
		return false
	}
	c.bench.mu.Lock()
	defer c.bench.mu.Unlock()
	if c.bench.now != nil {
		return false
	}
	b.Drives = slices.Clone(b.Drives)
	b.Pct, b.Running = 0, "The drive, for a long time"
	c.bench.now = b
	c.bench.stop.Store(false)
	go func() {
		d := b.Drives[at]
		gb, err := c.writeLong(d.Path)
		if err != nil {
			c.Warn("", "The long test of the drive stopped: %v", err)
		}
		if len(gb) >= 5 {
			d.LongGB = len(gb)
			d.CacheGB, d.Steady = cacheEnd(gb)
			c.Logf("", "Long test of the drive: %d GB written, %.0f MB/s at the end", d.LongGB, d.Steady)
		}
		c.bench.mu.Lock()
		defer c.bench.mu.Unlock()
		b.Drives = slices.Clone(b.Drives)
		b.Drives[at], b.Running = d, ""
		c.DB.KVSet("bench", *b)
		c.bench.now = nil
	}()
	return true
}

// StopLongTest ends it early; what was seen is kept.
func (c *Ctx) StopLongTest() { c.bench.stop.Store(true) }

// writeLong returns the speed of each gigabyte. It leaves the room the downloads need.
func (c *Ctx) writeLong(dir string) (speeds []float64, err error) {
	defer c.testFiles(dir)()
	keep := 30.0
	if d := c.Disk(); d != nil {
		keep += d.KeepGB
	}
	most := min(longMax, int((freeBytes(dir)/1e9-keep)/2))
	if most < 5 {
		return nil, errors.New("not enough free space")
	}
	f, err := os.OpenFile(testFile(dir, 0), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf, t0 := randomChunk(), time.Now()
	for g := 0; g < most && time.Since(t0) < longTime && !c.bench.stop.Load(); g++ {
		t := time.Now()
		n := int64(0)
		for ; n < longStep; n += benchChunk {
			buf[(int64(g)*longStep+n)/benchChunk%benchChunk]++
			if _, err := f.Write(buf); err != nil {
				return speeds, err
			}
		}
		if err := f.Sync(); err != nil {
			return speeds, err
		}
		speeds = append(speeds, mbs(n, time.Since(t)))
		if at, _ := cacheEnd(speeds); at > 0 && len(speeds) >= at+10 {
			break // the drop is seen, and it lasts
		}
		c.benchStep(100*(g+1)/most, "The drive, for a long time", nil)
	}
	return speeds, nil
}

// cacheEnd finds after how many GB the speed falls for good (0 = it did not), and the speed at the end.
func cacheEnd(gb []float64) (at int, steady float64) {
	mid := func(l []float64) float64 {
		s := slices.Sorted(slices.Values(l))
		return s[len(s)/2]
	}
	if len(gb) == 0 {
		return 0, 0
	}
	first := mid(gb[:min(5, len(gb))])
	for i := 3; i+5 <= len(gb); i++ {
		if gb[i] < 0.6*first && mid(gb[i:i+5]) < 0.6*first && mid(gb[i:]) < 0.6*first {
			return i, mid(gb[i:])
		}
	}
	return 0, mid(gb[max(0, len(gb)-10):])
}

// readSpeed reads n places at the same time, spread over the files (skip: the first ones are left out).
func readSpeed(files []string, n, skip int) float64 {
	var total atomic.Int64
	var wg sync.WaitGroup
	t0 := time.Now()
	end := t0.Add(benchTime)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			f, err := os.Open(files[(i+skip)%len(files)])
			if err != nil {
				return
			}
			defer f.Close()
			defer media.DropCache(files[(i+skip)%len(files)])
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

// ---- the processor

// calmTime is how long the measure waits for the other programs to leave the processor alone.
var calmTime = time.Minute

// waitCalm waits until the processor is nearly free, and says what the other programs still use (percent).
func waitCalm() float64 {
	load := 100.0
	for end := time.Now().Add(calmTime); ; {
		var a, b rawSample
		readCPU(&a)
		time.Sleep(min(2*time.Second, max(calmTime/10, 50*time.Millisecond)))
		readCPU(&b)
		if all := b.busy + b.idle + b.wait - a.busy - a.idle - a.wait; all > 0 {
			load = (b.busy - a.busy) / all * 100
		}
		if load < 20 || time.Now().After(end) {
			return load
		}
	}
}

// coresHere is how much of the processor this program may use: Docker can give some of the cores only, or a share of them.
func coresHere() int {
	n := runtime.NumCPU()
	b, _ := os.ReadFile(cpuShare)
	if f := strings.Fields(string(b)); len(f) == 2 {
		quota, e1 := strconv.ParseFloat(f[0], 64)
		period, e2 := strconv.ParseFloat(f[1], 64)
		if e1 == nil && e2 == nil && period > 0 {
			n = min(n, max(1, int(quota/period+0.5)))
		}
	}
	return n
}

var cpuShare, cpuInfo = "/sys/fs/cgroup/cpu.max", "/proc/cpuinfo"

// processorName is its model, and how many threads it really has.
func processorName() (model string, threads int) {
	b, _ := os.ReadFile(cpuInfo)
	for _, l := range strings.Split(string(b), "\n") {
		k, v, _ := strings.Cut(l, ":")
		switch strings.TrimSpace(k) {
		case "processor":
			threads++
		case "model name":
			model = strings.Join(strings.Fields(strings.NewReplacer("(R)", "", "(TM)", "", " CPU", "").Replace(v)), " ")
		}
	}
	return model, threads
}
