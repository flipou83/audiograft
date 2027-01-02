//go:build cgo

package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/mux"
)

// TestNodeProgram is not a test: it is the other computer, a real program of its own started by the tests below.
func TestNodeProgram(t *testing.T) {
	if os.Getenv("FARM_TEST_HUB") == "" {
		t.Skip("only for the tests of the other computers")
	}
	n := &FarmNode{Hub: os.Getenv("FARM_TEST_HUB"), Code: os.Getenv("FARM_TEST_CODE"), Name: "attic", Dir: t.TempDir()}
	n.Run(make(chan struct{}))
}

type farmBench struct {
	c     *Ctx
	srv   *httptest.Server
	node  *exec.Cmd
	dir   string
	beats atomic.Int64
	off   atomic.Bool
}

func (b *farmBench) start(t *testing.T) {
	t.Helper()
	b.node = exec.Command(os.Args[0], "-test.run=TestNodeProgram$", "-test.timeout=10m")
	b.node.Env = append(os.Environ(), "FARM_TEST_HUB="+b.srv.URL, "FARM_TEST_CODE="+b.c.FarmCode())
	b.node.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := b.node.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.kill)
}

func (b *farmBench) kill() {
	if b.node != nil {
		_ = syscall.Kill(-b.node.Process.Pid, syscall.SIGKILL)
		_ = b.node.Wait()
		b.node = nil
	}
}

// elsewhere makes this computer look full, so that the work goes to the other one.
func (b *farmBench) elsewhere() {
	f := &b.c.farm
	f.mu.Lock()
	f.runs["full"] = &farmRun{ID: "full", cores: 500, began: time.Now().Add(time.Hour)}
	f.mu.Unlock()
}

func newFarm(t *testing.T) *farmBench {
	t.Helper()
	dir := t.TempDir()
	film := filepath.Join(dir, "films", "A film (2020)")
	_ = os.MkdirAll(film, 0o755)
	c := farmCtx(t)
	b := &farmBench{c: c, dir: film}
	c.StartFarm()
	t.Cleanup(func() { media.Share, media.ChipDone = nil, nil })
	c.farm.roots, c.farm.rootAt = []FarmRoot{{Path: dir, What: "library", Samples: []string{"films"}}}, time.Now().Add(time.Hour)
	b.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if b.off.Load() || r.Header.Get("X-Audiograft-Code") != c.FarmCode() {
			http.Error(w, "no", 500)
			return
		}
		var x FarmBeat
		if err := json.NewDecoder(r.Body).Decode(&x); err != nil {
			t.Error(err)
		}
		o := c.FarmHear(x, "127.0.0.1")
		b.beats.Add(1)
		_ = json.NewEncoder(w).Encode(o)
	}))
	t.Cleanup(b.srv.Close)
	b.start(t)
	for i := 0; ; i++ {
		c.farm.mu.Lock()
		n := c.farm.nodes["attic"]
		ok := n != nil && c.farm.online(n) && len(n.roots) == 1 && n.roots[0].Write
		c.farm.mu.Unlock()
		if ok {
			break
		}
		if i > 600 {
			t.Fatal("the other computer never came")
		}
		time.Sleep(100 * time.Millisecond)
	}
	return b
}

func farmSh(t *testing.T, name string, args ...string) {
	t.Helper()
	if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
		t.Fatalf("%s: %v %s", name, err, out)
	}
}

func filmAt(t *testing.T, path string, secs int) *media.Info {
	t.Helper()
	farmSh(t, "ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", fmt.Sprintf("testsrc2=s=320x180:r=24:d=%d", secs), "-f", "lavfi", "-i", fmt.Sprintf("anoisesrc=d=%d:c=pink:seed=3", secs),
		"-c:v", "libx264", "-preset", "ultrafast", "-c:a", "ac3", path)
	mi, err := media.Probe(path, media.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return mi
}

func (b *farmBench) wheres() (out []string) {
	b.c.farm.mu.Lock()
	defer b.c.farm.mu.Unlock()
	for _, r := range b.c.farm.runs {
		if r.ID != "full" {
			out = append(out, r.Name+"@"+r.Where)
		}
	}
	return
}

// The other computer gives the very same answers as this one, for each kind of work.
func TestFarmSameAnswers(t *testing.T) {
	b := newFarm(t)
	p := filepath.Join(b.dir, "A film é.mkv")
	mi := filmAt(t, p, 120)
	share := media.Share
	media.Share = nil
	want, err := media.Digests(p, mi, nil)
	if err != nil {
		t.Fatal(err)
	}
	media.Forget(p)
	cuts, err := media.StreamMD5Cuts(p, []media.CutAsk{{Ordinal: 0, Skip: 5}}, 0, mi.Duration, nil)
	if err != nil {
		t.Fatal(err)
	}
	one := Ratio{1, 1}
	o := MeasureOpts{MaxShift: 5, TolMS: 40, Ratio: &one, Every: 30, Same: true}
	al := NewSyncer().Measure(p, 0, p, 0, mi.Duration, mi.Duration, o)
	media.Share = share

	b.elsewhere()
	went := map[string]bool{}
	look := func() {
		for _, w := range b.wheres() {
			went[w] = true
		}
	}
	got, err := media.Digests(p, mi, func(float64) { look() })
	if err != nil || fmt.Sprint(*got) != fmt.Sprint(*want) {
		t.Fatalf("digests: %v\n%v\n%v", err, got, want)
	}
	if g, err := media.StreamMD5Cuts(p, []media.CutAsk{{Ordinal: 0, Skip: 5}}, 0, mi.Duration, nil); err != nil || g[0] != cuts[0] {
		t.Fatalf("cuts: %v %v %v", err, g, cuts)
	}
	o.Progress = func(float64) { look() }
	if g := NewSyncer().Measure(p, 0, p, 0, mi.Duration, mi.Duration, o); fmt.Sprint(g.OK, g.DelayMS, g.Confidence, len(g.Points)) != fmt.Sprint(al.OK, al.DelayMS, al.Confidence, len(al.Points)) || !g.OK {
		t.Fatalf("alignment: %+v\n%+v", g, al)
	}
	out := filepath.Join(b.dir, "new.mkv")
	chap := filepath.Join(os.TempDir(), fmt.Sprintf("ag-chapters-%d.xml", os.Getpid()))
	_ = os.WriteFile(chap, []byte(`<?xml version="1.0"?><Chapters><EditionEntry><ChapterAtom><ChapterTimeStart>00:00:01.000000000</ChapterTimeStart><ChapterDisplay><ChapterString>One</ChapterString><ChapterLanguage>eng</ChapterLanguage></ChapterDisplay></ChapterAtom></EditionEntry></Chapters>`), 0o600)
	defer os.Remove(chap)
	if _, _, err := mux.Run([]string{media.Exe("mkvmerge"), "--gui-mode", "-o", out, p, "--chapters", chap}, func(int) { look() }); err != nil {
		t.Fatal(err)
	}
	nw, err := media.Probe(out, media.Options{})
	if err != nil || nw.NChapters != 1 || len(nw.Audio) != 1 {
		t.Fatalf("the new file: %v %+v", err, nw)
	}
	if same, _, ok, err := media.SameVideoData("h264", p, out, nil); !same || !ok || err != nil {
		t.Fatalf("same video: %v %v %v", same, ok, err)
	}
	if r, err := media.CheckIntegrity(out, nw, media.CheckOptions{Audio: []int{0}}, func(float64) { look() }); err != nil || r.State != "ok" {
		t.Fatalf("sound: %v %+v", err, r)
	}
	for _, w := range []string{"proof@attic", "glue@attic", "sound@attic"} {
		if !went[w] {
			t.Errorf("%s did not go to the other computer: %v", w, went)
		}
	}
	for w := range went {
		if strings.HasSuffix(w, "@") && !strings.Contains(w, "align") {
			t.Errorf("done here: %s", w)
		}
	}
}

// slow makes ffmpeg of the other computer read at the pace of a real film.
func longFilm(t *testing.T, b *farmBench) (string, *media.Info) {
	p := filepath.Join(b.dir, "long.mkv")
	return p, filmAt(t, p, 1800)
}

// The other computer dies in the middle of the work: the film is done here, and nothing is said against it.
func TestFarmNodeDies(t *testing.T) {
	defer func(d time.Duration) { farmGone = d }(farmGone)
	farmGone = 3 * time.Second
	b := newFarm(t)
	p, mi := longFilm(t, b)
	b.elsewhere()
	killed := false
	r, err := media.CheckIntegrity(p, mi, media.CheckOptions{}, func(f float64) {
		if !killed && f > 0 {
			for _, w := range b.wheres() {
				if w == "slow@attic" {
					killed = true
					b.kill()
				}
			}
		}
	})
	if !killed {
		t.Fatal("the film was over before the other computer could be killed")
	}
	if err != nil || r.State != "ok" {
		t.Fatalf("%v %+v", err, r)
	}
}

// "Cancel" on the page also stops the program running on the other computer.
func TestFarmCancel(t *testing.T) {
	b := newFarm(t)
	p, mi := longFilm(t, b)
	b.elsewhere()
	func() {
		defer func() { _ = recover() }()
		_, _ = media.CheckIntegrity(p, mi, media.CheckOptions{}, func(f float64) {
			if f > 0 {
				panic(Cancelled{})
			}
		})
		t.Error("the work went to its end")
	}()
	for i := 0; i < 100; i++ {
		out, _ := exec.Command("pgrep", "-f", p).Output()
		if len(strings.Fields(string(out))) == 0 {
			if l := b.wheres(); len(l) > 0 {
				t.Errorf("still written down: %v", l)
			}
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("the program goes on over there")
}

// One film at a time on a pool of disks, in the order of arrival, and a film cancelled while it waits leaves the line.
func TestFarmTurns(t *testing.T) {
	c := farmCtx(t)
	c.StartFarm()
	defer func() { media.Share, media.ChipDone = nil, nil }()
	defer func(d time.Duration) { farmTick = d }(farmTick)
	farmTick = 5 * time.Millisecond
	f := &c.farm
	var at, most atomic.Int64
	var wg sync.WaitGroup
	run := func(pools ...string) {
		defer wg.Done()
		free := f.turn(c, pools, func() {})
		if n := at.Add(1); n > most.Load() {
			most.Store(n)
		}
		time.Sleep(20 * time.Millisecond)
		at.Add(-1)
		free()
	}
	for i := 0; i < 12; i++ {
		wg.Add(1)
		if i%2 == 0 {
			go run("nas")
		} else {
			go run("other", "nas")
		}
	}
	wg.Wait()
	if most.Load() != 1 {
		t.Fatalf("%d at once", most.Load())
	}
	free := f.turn(c, []string{"nas"}, nil)
	func() {
		defer func() { _ = recover() }()
		f.turn(c, []string{"nas"}, func() { panic(Cancelled{}) })
	}()
	if len(f.queue) != 0 {
		t.Fatal("it is still in the line")
	}
	free()
	two := 2
	c.FarmSet("", nil, &two)
	f.turn(c, []string{"nas"}, nil)()
	a, b := f.turn(c, []string{"nas"}, nil), f.turn(c, []string{"nas"}, nil)
	a()
	b()
	if f.held["nas"] != 0 {
		t.Fatal(f.held)
	}
}

// The chip of another computer: taken when the one here is busy, never while somebody is watching, and a film found
// damaged there is read again here.
func TestFarmChip(t *testing.T) {
	c := farmCtx(t)
	c.StartFarm()
	defer func() { media.Share, media.ChipDone = nil, nil }()
	f := &c.farm
	v := &media.Video{Codec: "hevc", PixFmt: "yuv420p10le", Width: 3840, Height: 2160}
	film := filepath.Join(t.TempDir(), "x.mkv")
	n := &farmNode{name: "attic", boot: "1", version: ProgramVersion, at: time.Now().Add(time.Hour), wake: make(chan struct{}, 1),
		info: FarmInfo{Cores: 8, Chips: []media.Chip{{OK: true, Reads: map[string]bool{media.KindOf(v): true}}}}, roots: []FarmRoot{{Path: filepath.Dir(film), Seen: true}}}
	f.nodes["attic"] = n
	w := media.Work{Name: "video", Chip: true, Video: v, In: []string{film}}
	r := func() *farmRun { f.seq++; return &farmRun{ID: fmt.Sprint(f.seq), Chip: true} }
	if at, ok := f.choose(c, w, r(), nil); !ok || at != "" {
		t.Fatal("the chip here comes first", at, ok)
	}
	if _, ok := f.choose(c, w, r(), nil); ok {
		t.Fatal("no player has said that nobody is watching")
	}
	f.seen = watchState{any: true, known: true}
	if free, _ := c.chipsElsewhere(); free != 1 || c.checksAtOnce() != 2 {
		t.Fatal(free, c.checksAtOnce())
	}
	if at, ok := f.choose(c, w, r(), nil); !ok || at != "attic" {
		t.Fatal(at, ok)
	}
	if _, ok := f.choose(c, w, r(), nil); ok {
		t.Fatal("both chips are busy")
	}
	f.runs = map[string]*farmRun{}
	f.seen = watchState{any: true, known: true, on: true, last: time.Now()}
	if _, ok := f.choose(c, w, r(), nil); ok || !f.mustYield("attic") {
		t.Fatal("somebody is watching")
	}
	f.seen.on = false
	if _, ok := f.choose(c, w, r(), nil); ok {
		t.Fatal("it has only just stopped")
	}
	c.FarmSet("attic", &FarmPref{CPU: true, Chip: true}, nil)
	f.seen.on = true
	if at, ok := f.choose(c, w, r(), nil); !ok || at != "attic" {
		t.Fatal("the person said that it does not have to yield", at, ok)
	}
	var back media.IntegrityResult
	w.Reply = &back
	if done, _ := c.received(w, r(), n, &FarmDone{Reply: json.RawMessage(`{"State":"damaged","Detail":"x"}`)}); done || back.State != "" {
		t.Fatal("a film is condemned on the word of one computer")
	}
	if done, err := c.received(w, r(), n, &FarmDone{Kind: "chip"}); !done || !errors.Is(err, media.ErrNotForChip) {
		t.Fatal(done, err)
	}
	if done, err := c.received(w, r(), n, &FarmDone{Kind: "error", Text: "boom"}); done || err != nil {
		t.Fatal("its trouble is not the film's", done, err)
	}
}

// The names given on the page stay, and a folder that is another one is not taken.
func TestFarmNamesAndFolders(t *testing.T) {
	c := farmCtx(t)
	c.FarmHear(FarmBeat{Name: "node-1", Boot: "a", Version: ProgramVersion, Running: map[string][]media.Told{"x": nil}}, "1.2.3.4")
	c.FarmSet("node-1", &FarmPref{CPU: true, Label: " TN Streaming "}, nil)
	c.FarmSet("", &FarmPref{Label: "TN Backup"}, nil)
	l := c.FarmView()["machines"].([]FarmMachine)
	if len(l) != 2 || l[0].Label != "TN Backup" || l[1].Label != "TN Streaming" || l[1].Name != "node-1" {
		t.Fatalf("%+v", l)
	}
	if o := c.FarmHear(FarmBeat{Name: "node-1", Boot: "b", Version: ProgramVersion}, "1.2.3.5"); o.Refuse == "" {
		t.Fatal("two computers with the same name")
	}
	d := t.TempDir()
	_ = os.MkdirAll(filepath.Join(d, "Heat (1995)"), 0o755)
	if r := lookAt(FarmRoot{Path: d, Samples: []string{"Heat (1995)"}}); !r.Seen || !r.Write {
		t.Fatalf("%+v", r)
	}
	if r := lookAt(FarmRoot{Path: d, Samples: []string{"Other (2001)"}}); r.Seen || r.Why != "other" {
		t.Fatalf("%+v", r)
	}
	if r := lookAt(FarmRoot{Path: d + "/no"}); r.Seen || r.Why != "missing" {
		t.Fatalf("%+v", r)
	}
}

func farmCtx(t *testing.T) *Ctx { c, _ := newTestCtx(t); return c }

// The program that uses the chip is held where it is while somebody is watching, and goes on afterwards.
func TestFarmPause(t *testing.T) {
	p := exec.Command("nice", "-n", "5", "sh", "-c", "while :; do :; done", "-hwaccel")
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Process.Kill(); _ = p.Wait() }()
	is := func(stopped bool) bool {
		for i := 0; i < 50; i++ {
			b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/stat", p.Process.Pid))
			if f := strings.Fields(string(b)); len(f) > 2 && (f[2] == "T") == stopped {
				return true
			}
			time.Sleep(20 * time.Millisecond)
		}
		return false
	}
	time.Sleep(200 * time.Millisecond)
	n := &FarmNode{}
	n.pause(true)
	if !is(true) {
		t.Fatal("it goes on")
	}
	n.pause(false)
	if !is(false) {
		t.Fatal("it stays held")
	}
}
