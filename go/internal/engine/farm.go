//go:build cgo

package engine

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/mux"
)

// The other computers of the house may take a part of the heavy work. Each one runs this same program in its "node" mode
// (see farmnode.go) and calls this one: no port has to be opened on it. Here is the side of the main program:
//
//	every long piece of work comes through share();
//	when it reads or writes whole films on hard disks, it first waits for its turn: one at a time for a pool of disks,
//	all the computers together (many at once would only make the heads jump);
//	then the computer with the most processor left takes it. When that one fails or goes away, the work is done here.
//
// What replaces a film and what speaks with the other programs always stays here.

// ProgramVersion is the version of this program, which the other computers must have too (set in main).
var ProgramVersion = "next"

var (
	farmTick  = 500 * time.Millisecond
	farmGone  = 60 * time.Second // no news from a computer for so long: what it was doing is done here
	farmHush  = 20 * time.Second // no news for so long: it receives nothing more
	farmHold  = time.Second      // how long a question of a computer waits for work
	farmYield = 10 * time.Minute // somebody has been watching for so long: the film is given back
	farmQuiet = 2 * time.Minute  // ... and nothing is given to the chip so soon after
	farmRoots = 10 * time.Minute
)

type farm struct {
	mu     sync.Mutex
	epoch  string
	code   string
	seq    int
	nodes  map[string]*farmNode
	runs   map[string]*farmRun // what goes on now, here and elsewhere
	queue  []*farmTurn
	held   map[string]int
	chip   string // the film the chip of this computer reads
	prefs  *farmPrefs
	roots  []FarmRoot
	rootAt time.Time
	seen   watchState
	tally  map[string]farmTally // who did what, for the journal
}

type farmTally struct {
	n    int
	secs float64
}

type farmPrefs struct {
	Pool  *int                `json:"pool,omitempty"` // big readings at once on one pool of disks (nil = 1, 0 = no limit)
	Nodes map[string]FarmPref `json:"nodes"`
	Main  string              `json:"main,omitempty"` // the name given to this computer
}

// FarmPref is what one computer may be used for.
type FarmPref struct {
	CPU   bool   `json:"cpu"`
	Chip  bool   `json:"chip"`
	Label string `json:"label,omitempty"` // the name it was given on the page
	Yield bool   `json:"yield"`           // its chip stops while somebody is watching something
}

// FarmRoot is a folder both computers must see under the same name.
type FarmRoot struct {
	Path    string   `json:"path"`
	What    string   `json:"what"` // downloads | library
	Samples []string `json:"samples,omitempty"`
	Seen    bool     `json:"seen"`
	Write   bool     `json:"write"`
	Why     string   `json:"why,omitempty"`
	MBs     float64  `json:"mbs,omitempty"`
}

// FarmLoad is how busy a computer is.
type FarmLoad struct {
	CPU      float64 `json:"cpu"`
	Ours     float64 `json:"ours"` // the part of it that is Audiograft
	GPU      float64 `json:"gpu"`
	Net      float64 `json:"net"` // Mbps, both ways together
	MemUsed  float64 `json:"mem_used"`
	MemTotal float64 `json:"mem_total"`
}

// FarmInfo is the check-up of a computer.
type FarmInfo struct {
	Cores int               `json:"cores"`
	Model string            `json:"model"`
	Chips []media.Chip      `json:"chips"`
	Tools map[string]string `json:"tools"`
	Arch  string            `json:"arch"`
}

type farmNode struct {
	name, boot, version, addr string
	at                        time.Time
	load                      FarmLoad
	info                      FarmInfo
	roots                     []FarmRoot
	wake                      chan struct{}
	again                     bool // the check-up is to be done again
	trouble                   string
}

// farmRun is one piece of work going on.
type farmRun struct {
	ID    string  `json:"id"`
	Name  string  `json:"name"`
	File  string  `json:"file"`
	Where string  `json:"where"` // "" = this computer
	Pct   float64 `json:"pct"`
	Since float64 `json:"since"`
	Wait  bool    `json:"wait,omitempty"` // for its turn on the disks
	Chip  bool    `json:"chip,omitempty"`
	Pause bool    `json:"pause,omitempty"`
	Care  bool    `json:"care,omitempty"` // a film of the library

	files  []string
	cores  float64
	began  time.Time
	job    *FarmJob
	known  bool // the computer has said that it has it
	told   []media.Told
	result *FarmDone
	cancel bool
}

// FarmJob is a piece of work as it is sent.
type FarmJob struct {
	ID    string            `json:"id"`
	Do    string            `json:"do"`
	In    []FarmFile        `json:"in"`
	Out   string            `json:"out,omitempty"`
	Args  json.RawMessage   `json:"args"`
	Small map[string][]byte `json:"small,omitempty"` // files of a few lines that only this computer has (chapters)
	Chip  bool              `json:"chip,omitempty"`
}

// FarmFile is a film to read: it must be the very same one there.
type FarmFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// FarmDone is the end of a piece of work.
type FarmDone struct {
	ID    string          `json:"id"`
	Kind  string          `json:"kind,omitempty"` // of trouble
	Text  string          `json:"text,omitempty"`
	Reply json.RawMessage `json:"reply,omitempty"`
	Size  int64           `json:"size,omitempty"` // of the file written
}

// FarmBeat is what a computer says every second or two.
type FarmBeat struct {
	Name, Boot, Version string
	Load                FarmLoad
	Info                *FarmInfo // when it has changed
	Roots               []FarmRoot
	Running             map[string][]media.Told // what moved since the last time
	Done                []FarmDone
}

// FarmOrder is the answer.
type FarmOrder struct {
	Epoch   string
	Version string
	FFmpeg  string // the version used here
	Start   []*FarmJob
	Cancel  []string
	Pause   bool // the chip: somebody is watching
	Roots   []FarmRoot
	Look    bool   // do the check-up again
	Refuse  string // why this computer is not taken
}

// ---- the start

// StartFarm makes every long piece of work go through here.
func (c *Ctx) StartFarm() {
	f := &c.farm
	f.mu.Lock()
	f.ready(c)
	f.mu.Unlock()
	media.Share = c.share
	media.ChipDone = func(path string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.chip == path {
			f.chip = ""
		}
	}
}

// ready: with the lock.
func (f *farm) ready(c *Ctx) {
	if f.nodes != nil {
		return
	}
	f.nodes, f.runs, f.held = map[string]*farmNode{}, map[string]*farmRun{}, map[string]int{}
	f.epoch = randomHex(8)
	f.prefs = &farmPrefs{}
	c.DB.KVGet("farm_prefs", f.prefs)
	if f.prefs.Nodes == nil {
		f.prefs.Nodes = map[string]FarmPref{}
	}
	if !c.DB.KVGet("farm_code", &f.code) || len(f.code) < 32 {
		f.code = randomHex(24)
		c.DB.KVSet("farm_code", f.code)
	}
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// FarmCode is the secret the other computers show.
func (c *Ctx) FarmCode() string {
	c.farm.mu.Lock()
	defer c.farm.mu.Unlock()
	c.farm.ready(c)
	return c.farm.code
}

// ---- one piece of work

func (c *Ctx) share(w media.Work, here func()) error {
	f := &c.farm
	r := &farmRun{Care: w.Care, Name: w.Name, Chip: w.Chip, Since: Now(), cores: w.Cores}
	if len(w.In) > 0 {
		r.File = filepath.Base(w.In[0])
	}
	if w.Out != "" {
		r.File = filepath.Base(w.Out)
	}
	tell := func(t media.Told) {
		if w.Tell != nil {
			w.Tell(t)
		}
	}
	r.files = append(slices.Clone(w.In), w.Out)
	stopped := func() bool { return w.Stop != nil && w.Stop() }

	f.mu.Lock()
	f.ready(c)
	f.seq++
	r.ID = fmt.Sprintf("%s-%d", f.epoch, f.seq)
	r.Wait = true
	if !w.Only {
		f.runs[r.ID] = r
	}
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		delete(f.runs, r.ID)
		if !r.began.IsZero() {
			if f.tally == nil {
				f.tally = map[string]farmTally{}
			}
			k := f.label(r.Where) + ": " + r.Name
			t := f.tally[k]
			f.tally[k] = farmTally{t.n + 1, t.secs + time.Since(r.began).Seconds()}
		}
		f.mu.Unlock()
	}()

	if w.Big {
		defer f.turn(c, poolsOf(c, append(slices.Clone(w.In), w.Out)), func() { tell(media.Told{Wait: true}) })()
	}
	tried := map[string]bool{}
	for {
		where, ok := f.choose(c, w, r, tried)
		if !ok {
			if w.Only {
				return media.ErrNobody
			}
			if stopped() { // (the chips are all busy)
				return media.ErrStopped
			}
			tell(media.Told{Wait: true})
			time.Sleep(farmTick)
			continue
		}
		if c.hasHelpers() {
			c.railBy(r.files, c.farmLabel(where))
		}
		if where == "" {
			break
		}
		done, err := c.sendAway(w, r, where, tell, stopped)
		if done {
			return err
		}
		if w.Only {
			return media.ErrNobody
		}
		tried[where] = true
		f.mu.Lock()
		r.Where, r.Wait, r.job, r.result, r.told, r.known, r.cancel, r.Pause = "", true, nil, nil, nil, false, false, false
		f.mu.Unlock()
	}
	if w.Chip {
		defer func() {
			f.mu.Lock()
			if f.chip == w.In[0] {
				f.chip = ""
			}
			f.mu.Unlock()
		}()
	}
	here()
	return nil
}

// sendAway has the work done by a computer. done=false: it must be done here (the trouble is not the film's).
func (c *Ctx) sendAway(w media.Work, r *farmRun, where string, tell func(media.Told), stopped func() bool) (done bool, err error) {
	f := &c.farm
	job := &FarmJob{ID: r.ID, Do: w.Do, Out: w.Out, Chip: w.Chip}
	job.Args, err = json.Marshal(w.Args)
	if err != nil {
		f.drop(r)
		return false, nil
	}
	for _, p := range w.In {
		fi, e := os.Stat(p)
		if e != nil {
			f.drop(r)
			return false, nil
		}
		if strings.HasPrefix(p, filepath.Clean(os.TempDir())+"/") && fi.Size() < 1<<20 {
			b, e := os.ReadFile(p)
			if e != nil {
				f.drop(r)
				return false, nil
			}
			if job.Small == nil {
				job.Small = map[string][]byte{}
			}
			job.Small[p] = b
			continue
		}
		job.In = append(job.In, FarmFile{p, fi.Size()})
	}
	f.mu.Lock()
	r.job = job
	n := f.nodes[where]
	f.mu.Unlock()
	n.ring()
	defer f.drop(r) // also when the work is cancelled by a panic of tell

	last := media.Told{}
	paused := time.Time{}
	for {
		time.Sleep(farmTick)
		f.mu.Lock()
		told, res, gone := r.told, r.result, time.Since(n.at) > farmGone || n.boot == ""
		r.told = nil
		if r.Pause = w.Chip && f.mustYield(n.name); r.Pause {
			if paused.IsZero() {
				paused = time.Now()
			}
		} else {
			paused = time.Time{}
		}
		f.mu.Unlock()
		for _, t := range told {
			last = t
			f.mu.Lock()
			r.Pct = max(r.Pct, t.P*100)
			f.mu.Unlock()
			tell(t)
		}
		if len(told) == 0 {
			if last.P > 0 {
				tell(media.Told{P: last.P})
			} else {
				tell(media.Told{Wait: true})
			}
		}
		switch {
		case res != nil:
			return c.received(w, r, n, res)
		case gone:
			c.Warn("", "'%s' does not answer any more: what it was doing is done here (%s)", c.farmLabel(n.name), r.File)
			return false, nil
		case stopped():
			return true, media.ErrStopped
		case !paused.IsZero() && time.Since(paused) > farmYield:
			c.Logf("", "Somebody is watching: the video check of '%s' is taken back from '%s'", r.File, c.farmLabel(n.name))
			return false, nil
		}
	}
}

// received reads the answer of a computer.
func (c *Ctx) received(w media.Work, r *farmRun, n *farmNode, res *FarmDone) (done bool, err error) {
	switch res.Kind {
	case "":
	case "chip":
		return true, media.ErrNotForChip
	case "stopped":
		return false, nil
	default: // an error there may come from that computer or its network: it never counts against a film
		c.Warn("", "'%s' could not do its part (%s): it is done here", c.farmLabel(n.name), short(res.Text, 200))
		if res.Kind == "unseen" {
			c.farm.mu.Lock()
			n.again = true
			c.farm.mu.Unlock()
		}
		return false, nil
	}
	if json.Unmarshal(res.Reply, w.Reply) != nil {
		return false, nil
	}
	if x, ok := w.Reply.(*media.IntegrityResult); ok && x.State == "damaged" && !w.Only { // a film is never condemned on the word of one computer
		c.Logf("", "'%s' finds '%s' damaged (%s): it is read again here to be sure", c.farmLabel(n.name), r.File, short(x.Detail, 120))
		*x = media.IntegrityResult{}
		return false, nil
	}
	if b, ok := w.Reply.(*mux.RunBack); ok && b.Code > 1 {
		return false, nil
	}
	if w.Out != "" && !appears(w.Out, res.Size) {
		c.Warn("", "The file written by '%s' cannot be seen from here: it is made again", c.farmLabel(n.name))
		return false, nil
	}
	return true, nil
}

// appears waits for a file written by another computer: a network share may take some seconds to show it.
func appears(path string, size int64) bool {
	for i := 0; i < 90; i++ {
		_, _ = os.ReadDir(filepath.Dir(path)) // (makes the share look again)
		if fh, err := os.Open(path); err == nil {
			fi, e := fh.Stat()
			fh.Close()
			if e == nil && fi.Size() == size {
				return true
			}
		}
		time.Sleep(time.Second)
	}
	return false
}

// drop tells the computer to stop what it may still be doing.
func (f *farm) drop(r *farmRun) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.job != nil && r.result == nil {
		r.cancel = true
		if n := f.nodes[r.Where]; n != nil {
			n.ring()
		}
	}
	r.job = nil
}

func (n *farmNode) ring() {
	if n != nil {
		select {
		case n.wake <- struct{}{}:
		default:
		}
	}
}

// ---- which computer

// choose takes the computer for a piece of work ("" = this one). false: nobody can now.
func (f *farm) choose(c *Ctx, w media.Work, r *farmRun, tried map[string]bool) (string, bool) {
	s := c.Server()
	f.mu.Lock()
	defer f.mu.Unlock()
	take := func(where string) (string, bool) {
		r.Where, r.Wait, r.began = where, false, time.Now()
		f.runs[r.ID] = r
		return where, true
	}
	if w.Chip {
		if !w.Only && f.chip == "" {
			f.chip = w.In[0]
			return take("")
		}
		for _, n := range f.sorted() {
			if !tried[n.name] && f.chipReady(n, w.Video) && f.sees(n, w) {
				return take(n.name)
			}
		}
		return "", false
	}
	cpu := 0.0
	if s.CPU != nil {
		cpu = *s.CPU
	}
	best, most := "", f.spare(float64(coresHere()), cpu, "")
	for _, p := range w.In { // what is on a drive of this computer is read faster here
		if !networkFS(mountOf(p).fs) {
			most++
			break
		}
	}
	for _, n := range f.sorted() {
		if w.Local || tried[n.name] || !f.online(n) || !f.pref(n.name).CPU || !f.sees(n, w) || w.Same && !f.sameTools(n) {
			continue
		}
		if v := f.spare(float64(n.info.Cores), n.load.CPU, n.name); v > most {
			best, most = n.name, v
		}
	}
	return take(best)
}

// spare is how many cores a computer has left, counting what it has just received and does not show yet.
func (f *farm) spare(cores, cpu float64, where string) float64 {
	v := cores * (1 - cpu/100)
	for _, r := range f.runs {
		if r.Where == where && !r.Wait && time.Since(r.began) < 12*time.Second {
			v -= r.cores
		}
	}
	return v
}

func (f *farm) sorted() []*farmNode {
	return slices.SortedFunc(maps.Values(f.nodes), func(a, b *farmNode) int { return strings.Compare(a.name, b.name) })
}

func (f *farm) online(n *farmNode) bool {
	return n.boot != "" && time.Since(n.at) < farmHush && n.version == ProgramVersion && n.info.Cores > 0 && n.trouble == ""
}

func (f *farm) pref(name string) FarmPref {
	if p, ok := f.prefs.Nodes[name]; ok {
		return p
	}
	return FarmPref{CPU: true, Chip: true, Yield: true}
}

// label is the name of a computer for the eyes ("" = this one).
func (f *farm) label(name string) string {
	if name == "" {
		if f.prefs.Main != "" {
			return f.prefs.Main
		}
		return "Audiograft"
	}
	if l := f.prefs.Nodes[name].Label; l != "" {
		return l
	}
	return name
}

func (c *Ctx) farmLabel(name string) string {
	c.farm.mu.Lock()
	defer c.farm.mu.Unlock()
	return c.farm.label(name)
}

func (c *Ctx) hasHelpers() bool {
	c.farm.mu.Lock()
	defer c.farm.mu.Unlock()
	return len(c.farm.nodes) > 0
}

// farmWhere says which computer works on these files now ("" = there is only this one).
func (c *Ctx) farmWhere(files []string) string {
	f := &c.farm
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.nodes) == 0 {
		return ""
	}
	var l []string
	waits := false
	for _, r := range f.runs {
		if !slices.ContainsFunc(files, func(p string) bool { return p != "" && slices.Contains(r.files, p) }) {
			continue
		}
		if r.Wait {
			waits = true
			continue
		}
		if n := f.label(r.Where); !slices.Contains(l, n) {
			l = append(l, n)
		}
	}
	if len(l) == 0 {
		if waits { // for its turn on the disks: nobody works on it
			return ""
		}
		return f.label("") // what is never shared is done here
	}
	slices.Sort(l)
	return strings.Join(l, " + ")
}

func (f *farm) sameTools(n *farmNode) bool {
	mine := toolVersions()
	return n.info.Tools["ffmpeg"] == mine["ffmpeg"] && n.info.Tools["mkvmerge"] == mine["mkvmerge"]
}

// sees: that computer has found every folder of this work, and may write where it must.
func (f *farm) sees(n *farmNode, w media.Work) bool {
	in := func(p string, write bool) bool {
		if p == "" || strings.HasPrefix(p, filepath.Clean(os.TempDir())+"/") && !write {
			return true
		}
		return slices.ContainsFunc(n.roots, func(r FarmRoot) bool {
			return r.Seen && (!write || r.Write) && strings.HasPrefix(p, r.Path+"/")
		})
	}
	for _, p := range w.In {
		if !in(p, false) {
			return false
		}
	}
	return in(w.Out, true)
}

// chipReady: the chip of that computer can read this picture, is allowed to, and has nothing to do. (v nil = any.)
func (f *farm) chipReady(n *farmNode, v *media.Video) bool {
	if !f.online(n) || !f.pref(n.name).Chip || f.mustYield(n.name) || f.pref(n.name).Yield && time.Since(f.seen.last) < farmQuiet {
		return false
	}
	for _, r := range f.runs {
		if r.Chip && r.Where == n.name && !r.Wait {
			return false
		}
	}
	kind := media.KindOf(v)
	return slices.ContainsFunc(n.info.Chips, func(c media.Chip) bool { return c.OK && (v == nil || c.Reads[kind]) })
}

// chipsElsewhere is how many chips of other computers could take a film now.
func (c *Ctx) chipsElsewhere() (free, used int) {
	f := &c.farm
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, n := range f.nodes {
		if f.chipReady(n, nil) {
			free++
		}
	}
	for _, r := range f.runs {
		if r.Chip && r.Where != "" && !r.Wait {
			used++
		}
	}
	return
}

// checksAtOnce: one film for each chip at work.
func (c *Ctx) checksAtOnce() int {
	free, used := c.chipsElsewhere()
	return 1 + free + used
}

// coresElsewhere are those of the computers that help.
func (c *Ctx) coresElsewhere() (n int) {
	f := &c.farm
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, x := range f.nodes {
		if f.online(x) && f.pref(x.name).CPU {
			n += x.info.Cores
		}
	}
	return n
}

// ---- the turns on the disks

type farmTurn struct{ pools []string }

// poolsOf finds the pools of disks that must not be asked for several films at once: the network shares (a server with
// hard disks, nearly always) and the drives the measure found slower with several files. A share counts as its server.
func poolsOf(c *Ctx, paths []string) (out []string) {
	bench := c.LastBench()
	for _, p := range paths {
		if p == "" {
			continue
		}
		m, key := mountOf(filepath.Dir(p)), ""
		if networkFS(m.fs) {
			key = m.source
			if h, _, ok := strings.Cut(strings.TrimPrefix(m.source, "//"), ":"); ok { // server:/folder
				key = h
			} else if h, _, ok := strings.Cut(strings.TrimPrefix(m.source, "//"), "/"); ok { // //server/folder
				key = h
			}
		} else if bench != nil {
			for _, d := range bench.Drives {
				if d.Alone && mountOf(d.Path).source == m.source {
					key = m.source
				}
			}
		}
		if key != "" && !slices.Contains(out, key) {
			out = append(out, key)
		}
	}
	return out
}

// turn waits until these pools are free, and gives what frees them. Who came first goes first.
func (f *farm) turn(c *Ctx, pools []string, waiting func()) func() {
	if len(pools) == 0 {
		return func() {}
	}
	me := &farmTurn{pools}
	f.mu.Lock()
	f.queue = append(f.queue, me)
	f.mu.Unlock()
	leave := func() { // with the lock
		f.queue = slices.DeleteFunc(f.queue, func(t *farmTurn) bool { return t == me })
	}
	in := false
	defer func() {
		if !in { // cancelled while it was waiting
			f.mu.Lock()
			leave()
			f.mu.Unlock()
		}
	}()
	for {
		f.mu.Lock()
		if f.mayGo(me) {
			for _, p := range pools {
				f.held[p]++
			}
			leave()
			in = true
			f.mu.Unlock()
			return func() {
				f.mu.Lock()
				for _, p := range pools {
					f.held[p]--
				}
				f.mu.Unlock()
			}
		}
		f.mu.Unlock()
		waiting()
		time.Sleep(farmTick)
	}
}

func (f *farm) mayGo(me *farmTurn) bool {
	limit := f.poolLimit()
	if limit == 0 {
		return true
	}
	for _, p := range me.pools {
		if f.held[p] >= limit {
			return false
		}
	}
	for _, t := range f.queue {
		if t == me {
			return true
		}
		if slices.ContainsFunc(t.pools, func(p string) bool { return slices.Contains(me.pools, p) }) {
			return false
		}
	}
	return true
}

func (f *farm) poolLimit() int {
	if f.prefs == nil || f.prefs.Pool == nil {
		return 1
	}
	return max(0, *f.prefs.Pool)
}

// ---- who is watching

type watchState struct {
	on    bool      // somebody is watching
	known bool      // a player has answered
	any   bool      // there is a player in the settings
	last  time.Time // somebody was seen
}

// mustYield: the chip of this computer must leave its place now.
func (f *farm) mustYield(name string) bool {
	return f.pref(name).Yield && (f.seen.on || !f.seen.known)
}

// farmWatch asks the players whether somebody is watching, as long as a chip elsewhere may be used.
func (w *Worker) farmWatch() {
	f := &w.c.farm
	for {
		select {
		case <-w.stop:
			return
		case <-time.After(4 * time.Second):
		}
		f.mu.Lock()
		want := false
		for _, n := range f.nodes {
			p := f.pref(n.name)
			want = want || f.online(n) && p.Chip && p.Yield && slices.ContainsFunc(n.info.Chips, func(c media.Chip) bool { return c.OK })
		}
		f.mu.Unlock()
		if !want {
			continue
		}
		players := w.c.players()
		st := watchState{any: len(players) > 0, known: len(players) > 0}
		for _, p := range players {
			files, titles, err := p.Playing()
			st.known = st.known && err == nil // one that does not answer may have somebody in front of it
			st.on = st.on || len(files)+len(titles) > 0
		}
		f.mu.Lock()
		if st.last = f.seen.last; st.on {
			st.last = time.Now()
		}
		f.seen = st
		f.mu.Unlock()
	}
}

// ---- the library, by the chips elsewhere

// farmCare gives the films of the library to the chips of the other computers while no new film needs them.
func (w *Worker) farmCare() {
	w.farmSkip = map[string]bool{}
	for {
		select {
		case <-w.stop:
			return
		case <-time.After(20 * time.Second):
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					w.c.Warn("", "care of the library: %v", r)
				}
			}()
			for w.farmCareOnce() {
			}
		}()
	}
}

func (w *Worker) careAllowed() bool {
	return config.Bool(w.c.Config(), "integrity.library") && !w.Paused() && !w.scanPending() && w.c.PreflightView().State == "ok"
}

func (w *Worker) farmCareOnce() bool {
	c := w.c
	if free, _ := c.chipsElsewhere(); free == 0 || !w.careAllowed() || c.checks.wanted() {
		return false
	}
	known := c.DB.CareAll()
	l := c.DB.ListItems()
	for i := len(l) - 1; i >= 0; i-- { // from the end: this computer goes through them from the start
		it := l[i]
		if w.Paused() || c.checks.wanted() {
			return false
		}
		k := known[careID(it.Size, it.MTime)]
		if busyStatus(it.Status) || it.Status == "skipped" || it.Size == 0 || k.State != "" && k.State != "light" || w.farmSkip[careID(it.Size, it.MTime)] {
			continue
		}
		v := currentVideo(it)
		c.farm.mu.Lock()
		ok := slices.ContainsFunc(c.farm.sorted(), func(n *farmNode) bool { return c.farm.chipReady(n, v) })
		c.farm.mu.Unlock()
		if now := w.Care(); !ok || now != nil && now.Key == it.Key {
			continue
		}
		path := c.Local(it.Path)
		id, err := fileCareID(path)
		if err != nil || id != careID(it.Size, it.MTime) {
			continue
		}
		mi, err := media.Probe(path, media.Options{})
		if err != nil {
			w.farmSkip[id] = true
			continue
		}
		r, err := media.CheckIntegrity(path, mi, media.CheckOptions{Care: true, Device: "away", Away: true, Refusal: true, Stop: func() bool { return w.Paused() || c.checks.wanted() }}, nil)
		if errors.Is(err, media.ErrNotForChip) {
			w.farmSkip[id] = true
			continue
		}
		if err == nil && r.State == "damaged" { // never on the word of one computer: it is read again here
			c.Logf(it.Key, "Another computer finds this film damaged (%s): it is read again here to be sure", short(r.Detail, 120))
			r, err = media.CheckIntegrity(path, mi, media.CheckOptions{Care: true, Device: c.gpuFor(mi.Video), Stop: func() bool { return w.Paused() || c.checks.wanted() }}, nil)
		}
		if err != nil {
			return false
		}
		if again, e := fileCareID(path); e == nil && again == id {
			w.record(it, id, r)
		}
		return true
	}
	return false
}

// ---- what the computers say

// FarmHear takes the news of a computer and gives its orders.
func (c *Ctx) FarmHear(b FarmBeat, addr string) FarmOrder {
	f := &c.farm
	roots := c.farmFolders()
	f.mu.Lock()
	f.ready(c)
	o := FarmOrder{Epoch: f.epoch, Version: ProgramVersion, FFmpeg: toolVersions()["ffmpeg"], Roots: roots}
	n := f.nodes[b.Name]
	switch {
	case b.Name == "" || len(b.Name) > 60:
		o.Refuse = "no-name"
	case n == nil && len(f.nodes) >= 20:
		o.Refuse = "too-many-computers"
	case n != nil && n.boot != b.Boot && time.Since(n.at) < 8*time.Second && n.boot != "":
		o.Refuse = "name-already-taken"
	}
	if o.Refuse != "" {
		f.mu.Unlock()
		return o
	}
	first := n == nil
	if first {
		n = &farmNode{name: b.Name, wake: make(chan struct{}, 1)}
		f.nodes[b.Name] = n
	}
	if n.boot != b.Boot { // it has just started: what it had is lost
		for _, r := range f.runs {
			if r.Where == b.Name && r.job != nil && r.result == nil {
				r.result = &FarmDone{ID: r.ID, Kind: "stopped"}
			}
		}
		n.info, n.roots = FarmInfo{}, nil
	}
	n.boot, n.version, n.addr, n.at, n.load = b.Boot, b.Version, addr, time.Now(), b.Load
	if b.Info != nil {
		n.info = *b.Info
	}
	if b.Roots != nil {
		n.roots = b.Roots
	}
	for id, told := range b.Running {
		r := f.runs[id]
		if r == nil || r.Where != n.name || r.job == nil || r.cancel {
			o.Cancel = append(o.Cancel, id)
			continue
		}
		r.known = true
		r.told = append(r.told, told...)
	}
	for _, d := range b.Done {
		if r := f.runs[d.ID]; r != nil && r.Where == n.name && r.job != nil && r.result == nil {
			r.result = &d
		}
	}
	o.Look, n.again = n.again || len(n.info.Chips) == 0 && n.info.Cores == 0, false
	o.Pause = f.mustYield(n.name)
	given := func() (l []*FarmJob) {
		for _, r := range f.runs {
			if r.Where == n.name && r.job != nil && !r.known && !r.cancel && r.result == nil {
				l = append(l, r.job)
			}
		}
		return
	}
	o.Start = given()
	quiet := len(o.Start) == 0 && len(o.Cancel) == 0 && len(b.Done) == 0
	pause := o.Pause
	f.mu.Unlock()
	if first {
		c.Logf("", "A computer has joined: '%s'", b.Name)
	}
	if quiet { // it waits here for its next piece of work
		select {
		case <-n.wake:
		case <-time.After(farmHold):
		}
		f.mu.Lock()
		o.Start, o.Pause = given(), f.mustYield(n.name) || pause && f.mustYield(n.name)
		for id := range b.Running {
			if r := f.runs[id]; r == nil || r.cancel || r.job == nil {
				o.Cancel = append(o.Cancel, id)
			}
		}
		f.mu.Unlock()
	}
	return o
}

// farmFolders are the folders the work happens in, each with some names to recognise it.
func (c *Ctx) farmFolders() []FarmRoot {
	f := &c.farm
	f.mu.Lock()
	if f.roots != nil && time.Since(f.rootAt) < farmRoots {
		defer f.mu.Unlock()
		return f.roots
	}
	f.mu.Unlock()
	out := []FarmRoot{}
	add := func(what, dir string) {
		dir = filepath.Clean(dir)
		if dir == "." || dir == "/" || !filepath.IsAbs(dir) || slices.ContainsFunc(out, func(r FarmRoot) bool { return r.Path == dir || strings.HasPrefix(dir, r.Path+"/") }) {
			return
		}
		l, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		r := FarmRoot{Path: dir, What: what}
		for _, e := range l {
			if len(r.Samples) < 5 && e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
				r.Samples = append(r.Samples, e.Name())
			}
		}
		out = slices.DeleteFunc(out, func(o FarmRoot) bool { return strings.HasPrefix(o.Path, dir+"/") })
		out = append(out, r)
	}
	// what is mounted is what the other computer must mount as well
	point := func(dir string) string {
		if m := mountOf(dir); m.point != "" && m.point != "/" {
			return m.point
		}
		return dir
	}
	if d := c.Disk(); d != nil && d.Path != "" {
		add("downloads", point(d.Path))
	}
	dirs := map[string]bool{}
	for _, it := range c.DB.ListItems() {
		dirs[filepath.Dir(filepath.Dir(c.Local(it.Path)))] = true
	}
	points := map[string]bool{}
	for d := range dirs {
		if _, err := os.Stat(d); err == nil {
			points[point(d)] = true
		}
	}
	for _, d := range slices.Sorted(maps.Keys(points)) {
		add("library", d)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.roots, f.rootAt = out, time.Now()
	return out
}

// ---- what the page shows

// FarmMachine is one computer on the page.
type FarmMachine struct {
	Name    string     `json:"name"`
	Label   string     `json:"label"` // what the page calls it
	Main    bool       `json:"main"`
	Addr    string     `json:"addr,omitempty"`
	Online  bool       `json:"online"`
	Ago     int        `json:"ago"` // seconds since its last news
	Version string     `json:"version"`
	Old     bool       `json:"old"` // it is getting the same version as this one
	Load    FarmLoad   `json:"load"`
	Info    FarmInfo   `json:"info"`
	Roots   []FarmRoot `json:"roots"`
	Pref    FarmPref   `json:"pref"`
	Proofs  bool       `json:"proofs"` // its tools are the same: it may assemble and prove
	Yields  bool       `json:"yields"`
}

// FarmView is the whole picture.
func (c *Ctx) FarmView() map[string]any {
	s := c.Server()
	roots := c.farmFolders()
	f := &c.farm
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ready(c)
	me := FarmMachine{Main: true, Label: f.label(""), Online: true, Version: ProgramVersion, Proofs: true, Load: FarmLoad{MemUsed: s.MemUsed, MemTotal: s.MemTotal}, Info: FarmInfo{Cores: coresHere()}}
	if s.CPU != nil {
		me.Load.CPU = *s.CPU
	}
	if s.GPU != nil {
		me.Load.GPU = *s.GPU
	}
	if s.LibRead != nil {
		me.Load.Net = *s.LibRead + *s.LibWrite
	}
	if b := c.LastBench(); b != nil {
		me.Info.Chips = b.Chips
	}
	me.Info.Model, _ = processorName()
	for _, r := range roots {
		r.Seen, r.Write = true, true
		me.Roots = append(me.Roots, r)
	}
	list := []FarmMachine{me}
	for _, n := range f.sorted() {
		list = append(list, FarmMachine{Name: n.name, Label: f.label(n.name), Addr: n.addr, Online: n.boot != "" && time.Since(n.at) < farmHush, Ago: int(time.Since(n.at).Seconds()), Version: n.version,
			Old: n.version != ProgramVersion, Load: n.load, Info: n.info, Roots: n.roots, Pref: f.pref(n.name), Proofs: f.sameTools(n), Yields: f.mustYield(n.name)})
	}
	runs := slices.SortedFunc(maps.Values(f.runs), func(a, b *farmRun) int { return strings.Compare(a.ID, b.ID) })
	shown := []farmRun{}
	for _, r := range runs {
		shown = append(shown, *r)
	}
	return map[string]any{"machines": list, "runs": shown, "pool": f.poolLimit(), "turns": len(f.queue), "player": f.seen.any || len(c.players()) > 0, "watching": f.seen.on, "version": ProgramVersion}
}

// Helper is another computer, at the top of the page.
type Helper struct {
	Name    string    `json:"name"`
	Label   string    `json:"label"`
	Online  bool      `json:"online"`
	CPU     float64   `json:"cpu"`
	GPU     float64   `json:"gpu"`
	GPUOn   bool      `json:"gpu_on"`
	CPUOurs float64   `json:"cpu_ours"`
	GPUOurs bool      `json:"gpu_ours"`
	Yields  bool      `json:"yields,omitempty"` // somebody is watching: its chip is left alone
	Works   []WorkNow `json:"works"`
}

func (c *Ctx) helpers(works map[string][]WorkNow) (label string, out []Helper) {
	f := &c.farm
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ready(c)
	for _, n := range f.sorted() {
		chip := slices.ContainsFunc(n.info.Chips, func(c media.Chip) bool { return c.OK })
		on := chip && f.pref(n.name).Chip
		l := works[n.name]
		out = append(out, Helper{Name: n.name, Label: f.label(n.name), Online: n.boot != "" && time.Since(n.at) < farmHush, CPU: n.load.CPU, GPU: n.load.GPU, GPUOn: on, CPUOurs: n.load.Ours,
			GPUOurs: slices.ContainsFunc(l, func(w WorkNow) bool { return w.Chip && !w.Pause }), Yields: on && f.pref(n.name).Yield && f.seen.on, Works: l})
	}
	return f.label(""), out
}

// farmText is what the journal says of the computers.
func (c *Ctx) farmText() string {
	v := c.FarmView()
	var b strings.Builder
	b.WriteString("COMPUTERS (at most " + fmt.Sprint(v["pool"]) + " big reading(s) at once on the disks of the library):\n")
	for _, m := range v["machines"].([]FarmMachine) {
		fmt.Fprintf(&b, "  %s: answers %v, %d cores at %.0f %%, chip at %.0f %%, network %.0f Mbps, same version %v, same tools %v\n", m.Label, m.Online, m.Info.Cores, m.Load.CPU, m.Load.GPU, m.Load.Net, !m.Old, m.Proofs)
		for _, r := range m.Roots {
			if !m.Main {
				fmt.Fprintf(&b, "    %s: seen %v, written %v %s\n", r.Path, r.Seen, r.Write, r.Why)
			}
		}
	}
	c.farm.mu.Lock()
	defer c.farm.mu.Unlock()
	b.WriteString("  work since the start:\n")
	for _, k := range slices.Sorted(maps.Keys(c.farm.tally)) {
		t := c.farm.tally[k]
		fmt.Fprintf(&b, "    %s: %d times, %.0f s each\n", k, t.n, t.secs/float64(t.n))
	}
	return b.String()
}

// LibraryWork is a film of the library being read by a computer, which no card of the activity shows.
type LibraryWork struct {
	Who   string  `json:"who"`
	File  string  `json:"file"`
	Pct   float64 `json:"pct"`
	Pause bool    `json:"pause,omitempty"`
}

// LibraryWorks lists them (nil = there is only this computer: its own check has its place on the page).
func (c *Ctx) LibraryWorks() (out []LibraryWork) {
	f := &c.farm
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.nodes) == 0 {
		return nil
	}
	for _, r := range f.runs {
		if r.Care && !r.Wait {
			out = append(out, LibraryWork{f.label(r.Where), r.File, r.Pct, r.Pause})
		}
	}
	slices.SortFunc(out, func(a, b LibraryWork) int { return strings.Compare(a.Who, b.Who) })
	return out
}

// FarmSet changes what a computer may do, or the number of big readings at once.
func (c *Ctx) FarmSet(name string, p *FarmPref, pool *int) {
	f := &c.farm
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ready(c)
	if p != nil {
		p.Label = strings.TrimSpace(p.Label)
		if r := []rune(p.Label); len(r) > 40 {
			p.Label = string(r[:40])
		}
	}
	if p != nil && name == "" {
		f.prefs.Main = p.Label
	} else if p != nil && f.nodes[name] != nil {
		f.prefs.Nodes[name] = *p
	}
	if pool != nil && *pool >= 0 && *pool <= 8 {
		f.prefs.Pool = pool
	}
	c.DB.KVSet("farm_prefs", f.prefs)
}

// FarmForget takes a computer that is gone off the page.
func (c *Ctx) FarmForget(name string) bool {
	f := &c.farm
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ready(c)
	n := f.nodes[name]
	if n == nil || time.Since(n.at) < farmGone {
		return false
	}
	delete(f.nodes, name)
	delete(f.prefs.Nodes, name)
	c.DB.KVSet("farm_prefs", f.prefs)
	return true
}

// FarmMount says where a folder comes from, for the text that installs another computer.
type FarmMount struct {
	Path   string `json:"path"`
	What   string `json:"what"`
	Server string `json:"server"` // "" = a drive of this computer
	Folder string `json:"folder"`
	Kind   string `json:"kind"`            // nfs | smb
	Share  string `json:"share,omitempty"` // the name of the SMB share
}

// FarmMounts guesses the address of each folder.
func (c *Ctx) FarmMounts() []FarmMount {
	out := []FarmMount{}
	for _, r := range c.farmFolders() {
		m := FarmMount{Path: r.Path, What: r.What, Kind: "nfs"}
		x := mountOf(r.Path)
		if h, d, ok := strings.Cut(x.source, ":"); ok && strings.HasPrefix(x.fs, "nfs") {
			m.Server, m.Folder = h, d
		} else if x.fs == "cifs" || x.fs == "smb3" {
			m.Kind = "smb"
			m.Server, m.Share, _ = strings.Cut(strings.TrimPrefix(x.source, "//"), "/")
		} else if x.fs == "zfs" {
			m.Folder = "/mnt/" + x.source
		}
		out = append(out, m)
	}
	return out
}
