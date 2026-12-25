//go:build cgo

package engine

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
)

func TestTheNumberOfFilmsFollowsTheMachine(t *testing.T) {
	free := load{cpu: 40, wait: 2, net: 20, freeGB: 40, memGB: 64, waiting: 5}
	run := func(p *pacer, l load, cores, looks int) int {
		for i := 0; i < looks; i++ {
			l.busy = p.n
			p.decide(l, cores)
		}
		return p.n
	}
	p := &pacer{n: 2, Cost: FilmCost{Cores: 0.8, MemGB: 0.5}}
	if n := run(p, free, 4, 5); n != 2 {
		t.Error("one calm minute first:", n)
	}
	if n := run(p, free, 4, 60); n != 3 {
		t.Error("four cores: three films at most:", n)
	}
	full := free
	full.cpu = 99
	if n := run(p, full, 4, 100); n != 2 || p.Why != "the processor" {
		t.Error("a full processor brings it back to where it began, not lower:", n, p.Why)
	}
	for name, l := range map[string]load{"the drives": {cpu: 30, wait: 40, freeGB: 40, memGB: 64, waiting: 5}, "the network of the library": {cpu: 30, net: 95, freeGB: 40, memGB: 64, waiting: 5}} {
		p := &pacer{n: 2}
		if n := run(p, l, 16, 30); n != 2 || p.Why != name {
			t.Error(name, n, p.Why)
		}
	}
	tight := free
	tight.freeGB = 0.3
	if n := run(p, tight, 4, 5); n != 1 {
		t.Error("no memory left: one film", n)
	}
	idle := free
	idle.waiting = 0
	if n := run(&pacer{n: 2}, idle, 4, 60); n != 2 {
		t.Error("nothing waits: no reason to change", n)
	}
	heavy := &pacer{n: 2, Cost: FilmCost{Cores: 3, MemGB: 0.5}}
	if n := run(heavy, free, 4, 60); n != 2 {
		t.Error("one more film would fill the processor", n)
	}
	disk := free
	disk.alone = true
	if n := run(&pacer{n: 2}, disk, 16, 60); n != 1 {
		t.Error("a hard disk: one film after the other", n)
	}
	for _, x := range [][3]int{{2, 4, 1}, {4, 64, 2}, {16, 32, 3}, {8, 3, 1}} {
		if s, _ := startPace(x[0], float64(x[1]), false); s != x[2] {
			t.Error(x, s)
		}
	}
}

func TestTheServerIsMeasured(t *testing.T) {
	c, dir := newTestCtx(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.Copy(w, io.LimitReader(zeros{}, 20<<20)) }))
	defer srv.Close()
	u, d, s := benchURL, benchTime, benchSize
	defer func() { benchURL, benchTime, benchSize = u, d, s }()
	benchURL, benchTime, benchSize = srv.URL, 200*time.Millisecond, 64<<20
	work := filepath.Join(dir, "work")
	_ = os.MkdirAll(work, 0o755)
	_ = c.Cfg.Update(config.Map{"after": config.Map{"work_dir": work}})
	calmTime = 100 * time.Millisecond
	defer func() { calmTime = time.Minute }()
	if c.LastBench() != nil {
		t.Fatal("never measured")
	}
	if !c.StartBench() || c.StartBench() {
		t.Fatal("one measure at a time")
	}
	for i := 0; i < 600 && (c.LastBench() == nil || c.LastBench().Running != "" || c.LastBench().At == 0); i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if l := c.benchPlaces([]DriveSpeed{{What: "library", Path: dir}, {What: "library", Path: "/"}}); len(l) == 0 || l[0].Path == "/" {
		t.Error(l)
	}
	b := c.LastBench()
	if b.At == 0 || b.CPU <= 0 || b.Internet <= 0 || len(b.Drives) == 0 || b.Drives[0].Write <= 0 || b.Drives[0].Read <= 0 || b.Drives[0].WriteAll < b.Drives[0].Write || b.Drives[0].Both <= 0 || b.MemGB <= 0 {
		t.Fatalf("%+v", b)
	}
	_ = filepath.Walk(dir, func(p string, _ os.FileInfo, _ error) error {
		if strings.Contains(p, benchFile) {
			t.Error("the test file stayed:", p)
		}
		return nil
	})
	for i := 0; i < 50 && !c.StartBench(); i++ { // (it lets go a moment after the result)
		time.Sleep(20 * time.Millisecond)
	}
	for i := 0; i < 600 && c.LastBench().Running != ""; i++ {
		time.Sleep(100 * time.Millisecond)
	}
}

func TestTheEndOfTheCacheIsFound(t *testing.T) {
	flat := func(n int, v float64) (l []float64) {
		for i := 0; i < n; i++ {
			l = append(l, v+float64(i%3)*20)
		}
		return
	}
	for name, x := range map[string]struct {
		gb   []float64
		at   int
		slow bool
	}{"drops": {append(flat(40, 2000), flat(12, 300)...), 40, true}, "never": {flat(100, 500), 0, false}, "one hiccup": {append(append(flat(20, 2000), 100, 100), flat(30, 2000)...), 0, false}, "too short": {flat(2, 500), 0, false}, "nothing": {nil, 0, false}} {
		at, v := cacheEnd(x.gb)
		if at != x.at || x.slow != (v < 400 && v > 0) && name != "nothing" {
			t.Error(name, at, v)
		}
	}
}

func TestTheLongTestLeavesNothingBehind(t *testing.T) {
	c, dir := newTestCtx(t)
	if freeBytes(dir) < 50e9 {
		t.Skip("this machine has too little free space for the long test")
	}
	m, s := longMax, longStep
	defer func() { longMax, longStep = m, s }()
	longMax, longStep = 8, 8<<20
	if c.StartLongTest() {
		t.Fatal("the ordinary measure comes first")
	}
	c.DB.KVSet("bench", Bench{At: 1, Drives: []DriveSpeed{{What: "library", Path: "/nowhere", Network: true}, {What: "downloads", Path: dir}}})
	if !c.StartLongTest() {
		t.Fatal("not started")
	}
	for i := 0; i < 300 && c.LastBench().Running != ""; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if d := c.LastBench().Drives[1]; d.LongGB != 8 || d.Steady <= 0 {
		t.Fatalf("%+v", d)
	}
	// stopped in the middle: the files go at the next start
	p := testFile(dir, 0)
	_ = os.WriteFile(p, []byte("x"), 0o600)
	c.DB.KVSet("bench_dir", dir)
	c.forgetTests()
	if exists(p) {
		t.Error("the test file stayed")
	}
}

func TestTheProcessorGivenByDocker(t *testing.T) {
	dir := t.TempDir()
	a, b := cpuShare, cpuInfo
	defer func() { cpuShare, cpuInfo = a, b }()
	cpuShare, cpuInfo = dir+"/max", dir+"/info"
	_ = os.WriteFile(cpuInfo, []byte("processor\t: 0\nmodel name\t: Intel(R) Core(TM) i5-7500 CPU @ 3.40GHz\n\nprocessor\t: 1\nmodel name\t: Intel(R) Core(TM) i5-7500 CPU @ 3.40GHz\n"), 0o600)
	if m, n := processorName(); m != "Intel Core i5-7500 @ 3.40GHz" || n != 2 {
		t.Error(m, n)
	}
	all := coresHere()
	_ = os.WriteFile(cpuShare, []byte("max 100000\n"), 0o600)
	if coresHere() != all {
		t.Error("no limit")
	}
	_ = os.WriteFile(cpuShare, []byte("100000 100000\n"), 0o600)
	if coresHere() != 1 {
		t.Error("one core only", coresHere())
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { return len(p), nil }

func TestTheProgramsAtWorkAreCounted(t *testing.T) {
	done := make(chan struct{})
	go func() { defer close(done); sh(t, "sleep", "1") }()
	time.Sleep(300 * time.Millisecond)
	mem, cpu := ourPrograms()
	if mem <= 0 || len(cpu) == 0 {
		t.Error(mem, cpu)
	}
	<-done
}
