package engine

import (
	"math"
	"slices"
	"strings"
	"time"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/planner"
)

// The whole work on one film as one bar cut into its steps: the download, the comparison, the assembly, the proofs, the
// checks, the last move. A step is as wide as it usually takes long, so that half of the bar is half of the time. What
// each step takes is learned on this server, film after film.

// RailStep is one piece of the bar.
type RailStep struct {
	ID   string   `json:"id"`   // get | unpack | compare | join | video | audio | sync | whole | sound | place
	Secs float64  `json:"secs"` // how long it should take: its width
	Pct  float64  `json:"pct"`
	By   []string `json:"by,omitempty"` // the computers that did it, when there are several
}

// Rail is the bar as the page shows it.
type Rail struct {
	Steps []RailStep `json:"steps"`
	At    int        `json:"at"`              // the one under way
	Pct   float64    `json:"pct"`             // of the whole work
	ETA   int        `json:"eta"`             // seconds of work left, without the waits for a turn
	Where string     `json:"where,omitempty"` // the computer at work, when there are several
}

type railState struct {
	steps  []RailStep
	kinds  []string // what each duration is learned under
	sizes  []float64
	at     int
	worked time.Duration // on the step under way, without the waits
	mark   time.Time     // since when it works (zero = it waits)
	seen   map[int]bool  // the tracks this step has looked at
	tracks int
	best   float64
	paths  []string
}

// railPace is what a step takes before anything was learned: seconds for a gigabyte (join, video, audio), for an hour of
// film (whole, sound), for a track (sync), or in all (place).
var railPace = map[string]float64{"join": 8, "video": 10, "audio": 4, "sync": 25, "whole": 400, "sound": 90, "sound-after": 20, "place": 8}

var railOf = []struct{ step, id string }{
	{"Assembling the new file", "join"},
	{"Verifying the result", "video"},
	{"Verifying the video is bit-for-bit identical", "video"},
	{"Comparing the pictures at several places", "video"},
	{"Verifying the added audio is bit-for-bit identical", "audio"},
	{"Verifying sound alignment in the new file", "sync"},
	{"Video check of the whole new film", "whole"},
	{"Quick video check: start and end", "whole"},
	{"Check of the added sound", "sound"},
	{"Replacing the file", "place"},
	{stepWatched, "place"},
}

// railFront are the steps before the assembly: how long they took, or how long they usually take.
func (c *Ctx) railFront(key string, gb float64, over bool) []RailStep {
	took := c.DB.StageTimes(key)
	mean := map[string]float64{}
	for _, t := range c.DB.Timings() {
		if t.N > 0 {
			mean[t.Phase] = t.Total / float64(t.N)
		}
	}
	size := math.Max(0.3, math.Min(4, gb/25)) // (25 GB: about what one film brings here)
	usual := func(phase string, def, by float64) float64 {
		if v := took["dl:"+phase]; over && v > 0 {
			return math.Max(1, v)
		}
		if v := mean["dl:"+phase]; v > 0 {
			def = v
		}
		return math.Max(1, def*by)
	}
	l := []RailStep{{ID: "get", Secs: usual("download", 900, size)}, {ID: "unpack", Secs: usual("post", 80, size)}, {ID: "compare", Secs: usual("analyse", 200, 1)}}
	if over {
		for i := range l {
			l[i].Pct = 100
		}
	}
	return l
}

// layRail lays out the steps from the assembly on. own: the picture of your file stays, it is not read again.
func (c *Ctx) layRail(r *railState, own, sound bool, res string, gb, hours float64) {
	pace := map[string]float64{}
	c.DB.KVGet("rail_pace", &pace)
	add := func(id, kind string, size float64) {
		p, ok := pace[kind]
		if !ok {
			n, _, _ := strings.Cut(kind, ":")
			p = railPace[n]
		}
		r.steps = append(r.steps, RailStep{ID: id, Secs: math.Max(1, p*size)})
		r.kinds, r.sizes = append(r.kinds, kind), append(r.sizes, size)
	}
	add("join", "join", gb)
	add("video", "video", gb)
	if r.tracks > 0 {
		add("audio", "audio", gb)
		add("sync", "sync", float64(r.tracks))
	}
	if config.Bool(c.Config(), "integrity.new") {
		switch {
		case !own:
			add("whole", "whole:"+res, hours)
			if sound {
				add("sound", "sound-after", hours)
			}
		case r.tracks > 0:
			add("sound", "sound", hours)
		}
	}
	add("place", "place", 1)
}

// startRail lays out the steps this film will really go through. files: those it is made from, and the one being made.
func (c *Ctx) startRail(key string, plan StoredPlan, base *media.Info, files ...string) {
	r := &railState{at: -1, seen: map[int]bool{}, paths: files}
	gb, hours, res, sound := 1.0, 1.0, "", false
	if base != nil {
		gb, hours, sound = max(0.1, float64(base.Size)/1e9), max(0.05, base.Duration/3600), len(base.Audio) > 0
		if base.Video != nil {
			res = base.Video.Res + ":" + base.Video.Codec
		}
	}
	for _, d := range plan.Donors {
		r.tracks += len(d.Tracks)
		r.paths = append(r.paths, d.Path)
	}
	if len(plan.Downloads) > 0 {
		r.steps = c.railFront(key, gb, true)
		r.kinds, r.sizes = make([]string, len(r.steps)), make([]float64, len(r.steps))
		r.at = len(r.steps) - 1
	}
	c.layRail(r, plan.Base.ID == "existing", sound || r.tracks > 0, res, gb, hours)
	c.mu.Lock()
	if c.rails == nil {
		c.rails = map[string]*railState{}
	}
	if g := c.railGets[key]; g != nil { // the bar goes on from where the download had left it
		r.best = g.best
		if len(r.steps) > 2 && r.steps[2].ID == "compare" {
			r.steps[2].By = g.by
		}
		delete(c.railGets, key)
	}
	c.rails[key] = r
	c.mu.Unlock()
}

// railGet is what is remembered of a bar during the download.
type railGet struct {
	of    string // the versions: others begin another bar
	best  float64
	since time.Time // when the comparison began
	by    []string  // the computers that compared
}

// getting is the bar of a film whose versions are being downloaded or compared (nil = nothing is known yet).
func (c *Ctx) getting(it Item) *Rail {
	o := c.DlPlan(it.Key)
	if o == nil || it.Status != "running" {
		return nil
	}
	c.mu.Lock()
	r := &railState{at: 0, seen: map[int]bool{}}
	own, res, of := true, "", ""
	gb, got, here := 0.0, 0.0, 0.0
	left, busy, over := 0, false, true
	for _, x := range o.Items {
		if x.State == "fail" {
			continue
		}
		size := math.Max(x.GB, 0.1)
		gb += size
		of += x.GUID + "|"
		for _, g := range x.Gives {
			if v, ok := g["video"]; ok {
				own = false
				if v, ok := v.(planner.Vid); ok {
					res = v.Res + ":" + v.Codec
				}
			} else {
				r.tracks++
			}
		}
		switch {
		case x.State == "done":
			got, here = got+size, here+size
		case x.State == "run" && x.Phase == "post":
			got, over = got+size, false
		default:
			over, busy = false, true
			if x.State == "run" && x.Phase != "queued" {
				got += size * math.Max(0, math.Min(100, x.Pct)) / 100
				if x.ETA != nil {
					left = max(left, *x.ETA)
				}
			}
		}
	}
	c.mu.Unlock()
	if of == "" {
		return nil
	}
	hours := 2.0
	if it.App == "sonarr" {
		hours = 0.75
	}
	film := gb
	if own {
		film = math.Max(1, float64(it.Size)/1e9)
	}
	r.steps = c.railFront(it.Key, gb, false)
	c.layRail(r, own, true, res, film, hours)

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.railGets == nil {
		c.railGets = map[string]*railGet{}
	}
	g := c.railGets[it.Key]
	if g == nil || g.of != of {
		g = &railGet{of: of}
		c.railGets[it.Key] = g
	}
	r.steps[0].Pct, r.steps[1].Pct = 100*got/gb, 100*here/gb
	now := time.Now()
	switch {
	case over:
		if g.since.IsZero() {
			g.since = now
		}
		r.at, r.mark = 2, g.since
	case !busy:
		r.at = 1
	}
	r.best = g.best
	r.steps[2].By = g.by
	v := r.view(now)
	if r.at == 0 && left == 0 { // nothing comes in: nobody can say when it ends
		v.ETA = 0
	} else if r.at == 0 { // the download program knows better
		v.ETA = left
		for _, s := range r.steps[1:] {
			v.ETA += int(s.Secs)
		}
	}
	g.best = r.best
	return v
}

// move follows the step of a film. With the lock of c. Returned: what was learned, by kind.
func (r *railState) move(step string, now time.Time) (learned map[string]float64) {
	if strings.HasPrefix(step, "Waiting") {
		r.pause(now)
		return nil
	}
	to := -1
	for _, x := range railOf {
		if strings.HasPrefix(step, x.step) {
			for i, s := range r.steps {
				if s.ID == x.id {
					to = i
				}
			}
		}
	}
	if to < r.at || to < 0 { // (a step never comes back: the bar does not go backwards)
		return nil
	}
	if to > r.at {
		r.pause(now)
		if r.at >= 0 && r.kinds[r.at] != "" {
			learned = map[string]float64{r.kinds[r.at]: r.worked.Seconds() / r.sizes[r.at]}
		}
		for i := max(r.at, 0); i < to; i++ {
			if i > r.at && learned != nil { // it had nothing to do
				learned[r.kinds[i]] = 0
			}
			r.steps[i].Pct = 100
		}
		r.at, r.worked, r.seen = to, 0, map[int]bool{}
	}
	if strings.HasPrefix(step, stepWatched) { // it waits for somebody, it does not work
		r.pause(now)
	} else if r.mark.IsZero() {
		r.mark = now
	}
	return learned
}

func (r *railState) pause(now time.Time) {
	if !r.mark.IsZero() {
		r.worked += now.Sub(r.mark)
		r.mark = time.Time{}
	}
}

// progress notes how far the step under way is. i and pct are those of part.
func (r *railState) progress(i int, pct float64) {
	if r.at < 0 {
		return
	}
	s := &r.steps[r.at]
	p := pct
	switch s.ID {
	case "join":
		p = pct / 0.95
	case "video": // from 50 to 80, and up to 100 when the pictures have to be looked at more closely
		p = (pct - 50) / 30 * 90
	case "audio", "sync":
		if i >= 1 {
			r.seen[i] = true
		}
		from := 60.0
		if s.ID == "sync" {
			from = 90
		}
		one := math.Max(0, math.Min(1, (pct-from)/(map[bool]float64{true: 30, false: 10}[s.ID == "audio"])))
		p = 100 * (float64(len(r.seen)) - 1 + one) / float64(max(r.tracks, 1))
	case "place":
		return
	}
	s.Pct = math.Max(s.Pct, math.Max(0, math.Min(99, p)))
}

// view is the bar now.
func (r *railState) view(now time.Time) *Rail {
	v := &Rail{Steps: append([]RailStep(nil), r.steps...), At: max(r.at, 0)}
	worked := r.worked.Seconds()
	if !r.mark.IsZero() {
		worked += now.Sub(r.mark).Seconds()
	}
	s := &v.Steps[v.At]
	if s.Pct < 1 && worked > 0 && (s.ID == "compare" || s.ID == "sync" || s.ID == "place") { // nothing tells how far it is: the time does
		s.Pct = 90 * worked / (worked + s.Secs)
	}
	all, done, left := 0.0, 0.0, 0.0
	for i, x := range v.Steps {
		all += x.Secs
		done += x.Secs * x.Pct / 100
		switch {
		case i > v.At:
			left += x.Secs
		case i == v.At && x.Pct > 5 && worked > 5:
			left += worked * (100 - x.Pct) / x.Pct
		case i == v.At:
			left += math.Max(x.Secs-worked, x.Secs/5)
		}
	}
	r.best = math.Max(r.best, math.Min(99, 100*done/all))
	v.Pct, v.ETA = roundTo(r.best, 1), int(left)
	return v
}

// railStep is called at each step of a film. With the lock of c; the lessons are written down by the caller.
func (c *Ctx) railStep(key, step string) map[string]float64 {
	if r := c.rails[key]; r != nil {
		return r.move(step, time.Now())
	}
	return nil
}

var railLearn = 0.25 // the weight of the last film

func (c *Ctx) railLearned(l map[string]float64) {
	if len(l) == 0 {
		return
	}
	c.railMu.Lock()
	defer c.railMu.Unlock()
	pace := map[string]float64{}
	c.DB.KVGet("rail_pace", &pace)
	for k, v := range l {
		if was, ok := pace[k]; ok {
			v = was + (v-was)*railLearn
		}
		pace[k] = roundTo(v, 3)
	}
	c.DB.KVSet("rail_pace", pace)
}

// RailOf is the bar of a film (nil = there is no work on it, or nothing is known yet).
func (c *Ctx) RailOf(it Item) *Rail {
	c.mu.Lock()
	r := c.rails[it.Key]
	if r == nil {
		c.mu.Unlock()
		v := c.getting(it)
		if v != nil && v.Steps[v.At].ID == "compare" {
			c.mu.Lock()
			files := append([]string{c.Local(it.Path)}, c.filmFiles[it.Key]...)
			c.mu.Unlock()
			v.Where = c.farmWhere(files)
		}
		return v
	}
	v := r.view(time.Now())
	files := r.paths
	c.mu.Unlock()
	v.Where = c.farmWhere(files)
	return v
}

// filmFile notes a file that is being compared for a film.
func (c *Ctx) filmFile(key, path string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.filmFiles == nil {
		c.filmFiles = map[string][]string{}
	}
	if path != "" && !slices.Contains(c.filmFiles[key], path) {
		c.filmFiles[key] = append(c.filmFiles[key], path)
	}
}

// railBy notes which computer takes a piece of work of a film.
func (c *Ctx) railBy(files []string, who string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range c.rails {
		if r.at >= 0 && slices.ContainsFunc(r.paths, func(p string) bool { return p != "" && slices.Contains(files, p) }) {
			if s := &r.steps[r.at]; !slices.Contains(s.By, who) {
				s.By = append(slices.Clone(s.By), who)
			}
		}
	}
	for key, l := range c.filmFiles { // not laid out yet: the versions are being compared
		if c.rails[key] == nil && slices.ContainsFunc(l, func(p string) bool { return slices.Contains(files, p) }) {
			if g := c.railGets[key]; g != nil && !slices.Contains(g.by, who) {
				g.by = append(slices.Clone(g.by), who)
			}
		}
	}
}

func (c *Ctx) endRail(key string) {
	c.mu.Lock()
	delete(c.rails, key)
	delete(c.railGets, key)
	c.mu.Unlock()
}
