//go:build cgo

package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/mux"
	"github.com/flipou83/audiograft/internal/planner"
)

// Care of the library, one file at a time, quietly behind the real work:
//
//   - integrity: each film is read and decoded once. The graphics chip does it whenever it can. What needs the processor
//     (AV1 above all) waits until there is nothing left to improve. A damaged film is never deleted: it goes to the front
//     of the line, another version is looked for, and it is only replaced once the new one is built and checked.
//   - cleaning: once a file has nothing more to gain, the subtitles nobody reads, the posters stuck to it and the
//     commentary tracks are taken out. Files that are being improved are cleaned at the same time as they are rebuilt.
//
// What is known of a file is kept under its size and date: it survives a new name, and a changed file is looked at again.

// CareRow is what is known of one file.
type CareRow struct {
	ID      string  `json:"-"`
	Key     string  `json:"key"`
	Title   string  `json:"title"`
	State   string  `json:"state"` // ok | slight | damaged | light (start and end only so far) | "" = not checked yet
	Detail  string  `json:"detail"`
	GPU     bool    `json:"gpu"`
	Checked float64 `json:"checked"`
	Cleaned int     `json:"-"` // 0 = not looked at, 1 = clean, 2 = could not be cleaned
}

func careID(size int64, mtime float64) string { return fmt.Sprintf("%d:%d", size, int64(mtime)) }

func fileCareID(path string) (string, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	return careID(fi.Size(), float64(fi.ModTime().Unix())), nil
}

// CareAll reads everything that is known, by file.
func (d *DB) CareAll() map[string]CareRow {
	out := map[string]CareRow{}
	for _, r := range d.q("SELECT id,item_key,title,state,detail,gpu,checked,cleaned FROM care") {
		out[r.Str(0)] = CareRow{ID: r.Str(0), Key: r.Str(1), Title: r.Str(2), State: r.Str(3), Detail: r.Str(4), GPU: r.Int(5) != 0, Checked: r.Float(6), Cleaned: int(r.Int(7))}
	}
	return out
}

// CareGet reads what is known of one file.
func (d *DB) CareGet(id string) CareRow {
	for _, r := range d.q("SELECT item_key,title,state,detail,gpu,checked,cleaned FROM care WHERE id=?", id) {
		return CareRow{ID: id, Key: r.Str(0), Title: r.Str(1), State: r.Str(2), Detail: r.Str(3), GPU: r.Int(4) != 0, Checked: r.Float(5), Cleaned: int(r.Int(6))}
	}
	return CareRow{ID: id}
}

// CareSet writes it.
func (d *DB) CareSet(r CareRow) {
	g := 0
	if r.GPU {
		g = 1
	}
	_ = d.x("INSERT OR REPLACE INTO care(id,item_key,title,state,detail,gpu,checked,cleaned,ts) VALUES(?,?,?,?,?,?,?,?,?)",
		r.ID, r.Key, r.Title, r.State, r.Detail, g, r.Checked, r.Cleaned, Now())
}

// Damaged says whether the file of this item is known to be damaged.
func (c *Ctx) Damaged(item Item) bool {
	if c.replaceAsked(item) != "" {
		return true
	}
	return item.Size > 0 && config.Bool(c.Config(), "integrity.library") && c.DB.CareGet(careID(item.Size, item.MTime)).State == "damaged"
}

// noChip: no graphics chip is set up for the checks.
func (c *Ctx) noChip() bool {
	return strings.TrimSpace(config.Str(c.Config(), "integrity.gpu_device")) == ""
}

// gpuDevice is the graphics chip to use ("" = none, or it does not work).
func (c *Ctx) gpuDevice() string {
	d := c.gpuWished()
	if d == "" || media.GPUWorks(d) == "" {
		return d
	}
	for _, x := range media.Chips() { // the one chosen does not answer: another may
		if x.OK {
			return x.Device
		}
	}
	return ""
}

func (c *Ctx) gpuWished() string {
	return strings.TrimSpace(config.Str(c.Config(), "integrity.gpu_device"))
}

// gpuFor is the graphics chip that reads this picture ("" = the processor does). With two chips, a film goes to the one
// that knows its codec.
func (c *Ctx) gpuFor(v *media.Video) string { return media.ChipFor(v, c.gpuWished()) }

// ---- cleaning

// cleanFor is what must leave a file (nil = cleaning is off, or the file cannot be described).
func (c *Ctx) cleanFor(key, path string) *mux.Clean {
	orig := ""
	if it := c.DB.GetItem(key); it != nil {
		orig = it.OrigLang
	}
	w := c.flowOfKey(key).treatment(orig)
	if w == nil {
		return nil
	}
	cl, err := mux.PlanTreat(path, *w)
	if err != nil {
		c.Warn(key, "The subtitles and posters could not be listed, they are left as they are: %v", err)
		return nil
	}
	return cl
}

// planCleaning looks at one file; nil = there is nothing to take out.
func (c *Ctx) planCleaning(item Item, path string) (*StoredPlan, error) {
	mi, err := media.Probe(path, media.Options{})
	if err != nil {
		return nil, err
	}
	f := c.flowFor(item)
	c.applyHeard(path, mi)
	keep := f.arrange(media.MarkFrench(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)), mi.Audio), item.OrigLang)
	gone, talk := len(mi.Audio)-len(keep), 0
	for i := range mi.Audio {
		if !slices.Contains(keep, i) && planner.IsCommentary(&mi.Audio[i]) {
			talk++
		}
	}
	moved := !slices.IsSorted(keep)
	cl := c.cleanFor(item.Key, path)
	if gone == 0 && !moved && !cl.Any() {
		return nil, nil
	}
	sp := &StoredPlan{CleanOnly: true, Was: item.Status, Keep: keep, Donors: []PlanDonor{}, Sources: []PlanSource{}, Downloads: []PlanDownload{},
		TargetSize: mi.Size, TargetMTime: mi.ModTime}
	sp.Base.ID, sp.Base.Path = "existing", path
	what := []string{}
	if cl != nil && cl.DropSubs > 0 {
		what = append(what, fmt.Sprintf("%d subtitle(s)", cl.DropSubs))
	}
	if cl != nil && cl.DropPosters > 0 {
		what = append(what, fmt.Sprintf("%d poster(s)", cl.DropPosters))
	}
	if talk > 0 {
		what = append(what, fmt.Sprintf("%d commentary track(s)", talk))
	}
	if gone > talk {
		what = append(what, fmt.Sprintf("%d audio track(s)", gone-talk))
	}
	if cl != nil && cl.DropFonts > 0 {
		what = append(what, fmt.Sprintf("%d font(s)", cl.DropFonts))
	}
	if len(what) > 0 {
		sp.Explain = []string{"Cleaned: " + strings.Join(what, ", ") + " removed"}
	}
	if moved || cl != nil && cl.SubOrder != nil {
		sp.Explain = append(sp.Explain, "Tracks put in the order wanted")
	}
	return sp, nil
}

// cleanItem rebuilds a file without what is not wanted, checks it like any other build and puts it in place under the
// SAME name. A problem leaves the file as it is, and it is not tried again.
func (c *Ctx) cleanItem(key string, item Item, plan StoredPlan) (err error) {
	cfg := c.Config()
	target := LocalPath(cfg, item.Path, "arr")
	back := func(note string) {
		f := F{"plan": nil, "step": "", "progress": 0, "status": or(plan.Was, "wanted")}
		if note != "" {
			f["note"] = note
		}
		c.DB.UpdateItem(key, f)
	}
	fail := func(e error) {
		c.Warn(key, "Cleaning not done, your file is untouched: %v", e)
		if id, e := fileCareID(target); e == nil {
			r := c.DB.CareGet(id)
			r.Key, r.Title, r.Cleaned = key, item.Title, 2
			c.DB.CareSet(r)
		}
		back("")
	}
	tmp := beside(target, ".audiograft-tmp")
	defer removeQuiet(tmp)
	defer func() {
		if r := recover(); r != nil {
			back("")
			if IsCancelled(r) {
				c.clearCancel(key)
				return
			}
			fail(fmt.Errorf("%v", r))
		}
	}()
	st, e := os.Stat(target)
	if e != nil || st.Size() != plan.TargetSize || absf(float64(st.ModTime().UnixNano())/1e9-plan.TargetMTime) > 1 {
		back("") // it changed: it will be looked at again
		return nil
	}
	if freeBytes(filepath.Dir(target)) < float64(st.Size())*1.05+float64(1<<30) {
		c.Warn(key, "Cleaning put off: not enough free disk space next to the file")
		back("") // (it is not marked: it is cleaned once there is room)
		return nil
	}
	c.DB.UpdateItem(key, F{"status": "running", "progress": 0})
	c.Step(key, "Cleaning the file", 0)
	base, e := media.Probe(target, media.DefaultOptions)
	if e != nil {
		fail(e)
		return nil
	}
	spec := mux.Spec{Out: tmp, Base: target, BaseKeep: plan.Keep, KeepAll: len(plan.Keep) == len(base.Audio), Clean: c.cleanFor(key, target), AsMarked: true}
	if !slices.IsSorted(plan.Keep) {
		ids, err := mux.AudioIDs(target)
		if err != nil {
			fail(err)
			return nil
		}
		for _, o := range plan.Keep {
			if o < len(ids) {
				spec.Order = append(spec.Order, [2]int{0, ids[o]})
			}
		}
		spec.AsMarked = c.flowFor(item).Audio.Default == "file"
	}
	cmd, e := mux.BuildCommand(spec)
	if e == nil {
		_, _, e = mux.Run(cmd, func(p int) {
			c.Step(key, "Cleaning the file", 0.6*float64(p))
			c.going(key, "Cleaning the file", "mbs", float64(base.Size)*float64(p)/1e8)
		})
	}
	if e != nil {
		fail(e)
		return nil
	}
	expected := *base
	expected.NSub = spec.Clean.Expected(base.NSub)
	expected.NCover, expected.NAttach = spec.Clean.Left(base.NCover, base.NAttach)
	nw, e := c.verifyCleaned(key, plan, &expected, target, tmp)
	if e != nil {
		fail(e)
		return nil
	}
	if e := c.waitWatched(item, target); e != nil {
		c.Warn(key, "%v", e)
		back("")
		return nil
	}
	if now, e := os.Stat(target); e != nil || now.Size() != st.Size() || !now.ModTime().Equal(st.ModTime()) {
		back("")
		return nil
	}
	known := c.DB.CareGet(careID(st.Size(), float64(st.ModTime().Unix()))) // the picture and the sound are the same, bit for bit
	if _, e := c.replace(key, target, tmp, cfg, "", false); e != nil {
		fail(e)
		return nil
	}
	c.mu.Lock()
	delete(c.backups, key)
	c.mu.Unlock()
	fi, e := os.Stat(target)
	if e != nil {
		return e
	}
	known.ID, known.Key, known.Title, known.Cleaned = careID(fi.Size(), float64(fi.ModTime().Unix())), key, item.Title, 1
	c.DB.CareSet(known)
	c.DB.AddHistory(key, "cleaned", strings.Join(plan.Explain, "; "))
	c.Logf(key, "%s (%.2f GB less)", strings.Join(plan.Explain, "; "), float64(st.Size()-fi.Size())/GB)
	c.DB.UpdateItem(key, F{"current": string(nw.Summary()), "size": fi.Size(), "mtime": float64(fi.ModTime().UnixNano()) / 1e9})
	back("")
	c.sideSubs(key, target)
	if id, e := c.Arr(item.App).Rescan(item.Arr()); e != nil {
		c.Warn(key, "Could not notify %s: %v", item.App, e)
	} else {
		c.Arr(item.App).WaitCommand(id)
	}
	return nil
}

// verifyCleaned proves that only what had to go is gone: the picture and every sound track that stays are compared bit for
// bit with the original.
func (c *Ctx) verifyCleaned(key string, plan StoredPlan, want *media.Info, path, tmp string) (*media.Info, error) {
	nw, err := media.Probe(tmp, media.DefaultOptions)
	if err != nil {
		return nil, err
	}
	switch {
	case !media.SameVideo(want.Video, nw.Video):
		return nil, errors.New("video properties changed (Dolby Vision / HDR10+ / format)")
	case nw.NSub != want.NSub || nw.NAttach != want.NAttach || nw.NChapters != want.NChapters || nw.NCover != want.NCover:
		return nil, fmt.Errorf("subtitles, chapters or attachments differ from what was asked (%d/%d subtitles)", nw.NSub, want.NSub)
	case len(nw.Audio) != len(plan.Keep):
		return nil, fmt.Errorf("expected %d audio tracks, found %d", len(plan.Keep), len(nw.Audio))
	case absf(nw.Duration-want.Duration) > c.lengthTolerance():
		return nil, fmt.Errorf("the new file lasts %.0f s, its source %.0f s", nw.Duration, want.Duration)
	}
	c.Step(key, "Verifying the cleaned file", 60)
	touch := func(float64) { c.TouchStep(key) }
	src, err := media.Probe(path, media.Options{})
	if err != nil {
		return nil, err
	}
	old, e1 := media.Digests(path, src, touch)
	made, e2 := media.Digests(tmp, nw, touch)
	if e := errors.Join(e1, e2); e != nil {
		return nil, e
	}
	if old.Video != made.Video {
		if ok, _, known, e := media.SameVideoData(want.Video.Codec, path, tmp, nil); !ok || !known || e != nil {
			return nil, errors.New("video data is not identical")
		}
	}
	for to, from := range plan.Keep {
		if from >= len(old.Audio) || old.Audio[from] != made.Audio[to] {
			return nil, fmt.Errorf("sound track %d is not identical", from+1)
		}
	}
	return nw, nil
}

// ---- integrity of the new files

// checkNew decodes the file just built, before it takes the film's place. Your own picture and tracks are left to the
// check of the library. Returns the problems, worded so that the right version is set aside.
func (c *Ctx) checkNew(key string, plan StoredPlan, nw *media.Info, tmp string, donorPos [][]int, fault map[string]bool) []string {
	if !config.Bool(c.Config(), "integrity.new") {
		return nil
	}
	var problems []string
	c.builds.free(key) // the assembly is done: the next film can start its own
	const step = "Video check of the whole new film"
	line := &c.checks
	say := func(p float64) {
		line.move(key, p*100)
		c.part(key, step, partCheck, p*100, "Checking")
		c.going(key, step, "x", nw.Duration*p)
	}
	if plan.Base.ID != "existing" {
		dev := c.gpuFor(nw.Video)
		if dev == "" && !c.noChip() { // read by the processor: it must not keep the chip from the other films
			line = &c.slow
		}
		title := key
		if it := c.DB.GetItem(key); it != nil {
			title = it.Title
		}
		// Always the whole film when a graphics chip reads it, however long the line is. What no chip reads (your choice)
		// has its start and its end read by the processor while other films wait, unless damage was already met: the rest is
		// read once the library has been gone through. A chip that is set up but does not answer is replaced by the processor.
		quick := func() []string {
			c.part(key, "Quick video check: start and end", partCheck, 10, "Checking")
			r, err := media.QuickCheck(tmp, nw)
			if err != nil { // not looked at: it does not take the place of a film that works
				return append(problems, fmt.Sprintf("%s: the video check could not run (%v)", notRead, err))
			}
			if r.State == "damaged" {
				return append(problems, "video data: damaged file, "+r.Detail)
			}
			r.State = "light"
			c.newState(key, r)
			c.Log(key, "Integrity: start and end checked for now, the whole film is read later")
			c.part(key, "Quick video check: start and end", partCheck, 100, "Checked")
			return nil
		}
		enough := func() bool {
			return config.At(c.Config(), "integrity.quick") != false && !plan.Doubt && c.Worker != nil && c.Worker.Improving(key)
		}
		if dev == "" && (c.noChip() || c.gpuDevice() != "") && enough() {
			return quick()
		}
		c.part(key, waitText("the video check", 1, 1), partCheck, 0, "In the queue")
		c.mu.Lock()
		give := c.early[key]
		c.mu.Unlock()
		if give != nil && len(problems) == 0 && config.Bool(c.Config(), "checks.verify_video_hash") {
			give()
		}
		line.enter(c, key, title, dev != "", func() int {
			if line == &c.checks {
				return c.checksAtOnce()
			}
			return 1
		}, func(place, of int) {
			c.part(key, waitText("the video check", place, of), partCheck, 0, "In the queue")
		})
		var last media.Rate
		t0 := time.Now()
		r, err := func() (media.IntegrityResult, error) {
			defer line.free(key) // also when the work is cancelled
			return media.CheckIntegrity(tmp, nw, media.CheckOptions{Device: dev, Front: dev != "" || c.noChip(), Quiet: line == &c.slow, Refusal: enough(), ChipFree: func() { line.free(key) }, Sound: func(p float64) {
				c.part(key, "Check of the added sound", partCheck, p*100, "Checking")
				c.going(key, "Check of the added sound", "x", nw.Duration*p)
			}, Rate: func(r media.Rate) {
				line.speed(key, r)
				last = r
			}}, say)
		}()
		if errors.Is(err, media.ErrNotForChip) {
			return quick()
		}
		if secs := time.Since(t0).Seconds(); err == nil && secs > 1 {
			who := "the processor"
			if r.GPU {
				who = "the graphics chip"
			} else if last.Reason != "" {
				who += " (" + last.Reason + ")"
			}
			c.Logf(key, "Video check: %s, %.1f times the normal speed, by %s", minutes(int(secs)), nw.Duration/secs, who)
		}
		switch {
		case err != nil:
			problems = append(problems, fmt.Sprintf("%s: the video check could not run (%v)", notRead, err))
		case r.State == "damaged":
			if reSoundError.MatchString(r.Detail) {
				problems = c.damagedSound(plan, nw, tmp, donorPos, fault, r.Detail)
			}
			if len(problems) == 0 {
				problems = append(problems, "video data: damaged file, "+r.Detail)
			}
		default:
			c.newState(key, r)
		}
		c.part(key, step, partCheck, 100, "Checked")
		return problems
	}
	var added []int
	for _, l := range donorPos {
		added = append(added, l...)
	}
	if len(added) == 0 {
		return nil
	}
	// sound alone: it does not use the graphics chip, so it has a line of its own, for the processor
	c.sounds.enter(c, key, key, false, two, func(place, of int) {
		c.part(key, waitText("the sound check", place, of), partCheck, 0, "In the queue")
	})
	defer c.sounds.free(key)
	r, err := media.CheckIntegrity(tmp, nw, media.CheckOptions{Audio: added}, func(p float64) {
		c.sounds.move(key, p*100)
		c.part(key, "Check of the added sound", partCheck, p*100, "Checking")
		c.going(key, "Check of the added sound", "x", nw.Duration*p)
	})
	if err == nil && r.State == "damaged" {
		if problems = c.damagedSound(plan, nw, tmp, donorPos, fault, r.Detail); len(problems) == 0 {
			problems = append(problems, "added audio is damaged: "+r.Detail)
		}
	}
	return problems
}

// reSoundError: the first complaint came from a program that reads sound.
var reSoundError = regexp.MustCompile(`\[(?:dca|truehd|mlp|e?ac3|aac\w*|flac|opus|mp[123]\w*|vorbis|alac|pcm\w*) @|\[aist#`)

// damagedSound listens to what each version lends, one after the other, to find the one whose sound is damaged: the version
// that gives the picture, and the other lenders, are kept. (A track read alone goes so fast that several places look like
// one: the complaints are counted, not the places.)
func (c *Ctx) damagedSound(plan StoredPlan, nw *media.Info, tmp string, donorPos [][]int, fault map[string]bool, detail string) []string {
	count, most := map[string]int{}, 0
	for n, d := range plan.Donors {
		if n < len(donorPos) && len(donorPos[n]) > 0 {
			if r, err := media.CheckIntegrity(tmp, nw, media.CheckOptions{Audio: donorPos[n]}, nil); err == nil {
				count[d.ID] = r.Complaints
				most = max(most, r.Complaints)
			}
		}
	}
	if most == 0 {
		return nil
	}
	for id, n := range count {
		if n*4 >= most {
			fault[id] = true
		}
	}
	return []string{"added audio is damaged: " + detail}
}

var newStates sync.Map // file key -> media.IntegrityResult of the file being put in place

func (c *Ctx) newState(key string, r media.IntegrityResult) { newStates.Store(key, r) }

// careMoved writes down what is known of a file that was just put in place.
// was: what was known of the old file, when its picture is still the one of the new file.
func (c *Ctx) careMoved(key, path string, was CareRow) {
	id, err := fileCareID(path)
	if err != nil {
		return
	}
	it := c.DB.GetItem(key)
	if it == nil {
		return
	}
	r := CareRow{ID: id, Key: key, Title: it.Title}
	if was.State != "" && was.State != "damaged" { // same picture as before, bit for bit: no need to check it again
		r.State, r.Detail, r.GPU, r.Checked = was.State, was.Detail, was.GPU, was.Checked
	}
	if v, ok := newStates.LoadAndDelete(key); ok {
		x := v.(media.IntegrityResult)
		r.State, r.Detail, r.GPU, r.Checked = x.State, x.Detail, x.GPU, Now()
	}
	c.DB.CareSet(r)
}

// ---- the quiet line

// Improving says whether films are waiting to be improved or being improved (not counting this one).
func (w *Worker) Improving(except string) bool {
	w.mu.Lock()
	for _, m := range []map[tag]bool{w.running, w.queued} {
		for t := range m {
			if t.Key != "" && t.Key != except && t.Kind != "finalize" {
				w.mu.Unlock()
				return true
			}
		}
	}
	w.mu.Unlock()
	cfg := w.c.Config()
	if !config.Bool(cfg, "auto_search") || !config.Bool(cfg, "search_confirmed") {
		return false // nothing starts by itself
	}
	return len(w.c.DB.ReadyItems()) > 0 || len(w.DueItems()) > 0
}

// CareNow is what the quiet line is doing (for the page).
type CareNow struct {
	Key   string  `json:"key"`
	Title string  `json:"title"`
	What  string  `json:"what"`
	Pct   float64 `json:"pct"`
	GPU   bool    `json:"gpu"`
}

func (w *Worker) setCare(n *CareNow) { w.mu.Lock(); w.care = n; w.mu.Unlock() }

// Care says what the quiet line is doing (nil = nothing).
func (w *Worker) Care() *CareNow {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.care == nil {
		return nil
	}
	n := *w.care
	return &n
}

func (w *Worker) careLoop() {
	wait := time.Minute
	for {
		select {
		case <-w.stop:
			return
		case <-time.After(wait):
		}
		wait = 5 * time.Minute
		func() {
			defer func() {
				w.setCare(nil)
				if r := recover(); r != nil {
					w.c.Warn("", "care of the library: %v", r)
				}
			}()
			if w.careOnce() {
				wait = 5 * time.Second // something was done: look for the next one at once
			}
		}()
	}
}

func busyStatus(s string) bool {
	return s == "running" || s == "queued" || s == "ready" || s == "awaiting_approval"
}

// careOnce does one thing for one file; false = nothing to do for now.
func (w *Worker) careOnce() bool {
	c := w.c
	cfg := c.Config()
	check := config.Bool(cfg, "integrity.library")
	clean := config.Bool(cfg, "clean.library") && anyFlow(cfg)
	marks := config.At(cfg, "chapters.on") != false && config.Bool(cfg, "chapters.library")
	dubs, signs := c.dubsOn(), c.signsOn() && config.Bool(cfg, "signs.library")
	if !(check || clean || marks || dubs || signs) || w.Paused() || w.scanPending() || c.PreflightView().State != "ok" {
		return false
	}
	c.careBaseline()
	if w.dubTurn = dubs && !w.dubTurn; w.dubTurn && w.nextDub() { // every other time: the files to check are many
		return true
	}
	if clean {
		c.cleanWishes()
	}
	if c.checks.busy() || c.slow.busy() {
		check = false // a new film is being checked: looking for another one would only read the drives for nothing
	}
	known := c.DB.CareAll()
	improving := w.Improving("")
	var notes, shown map[string]string
	if signs {
		shown = c.DB.KVPrefix("signs:")
	}
	if marks {
		notes = c.DB.KVPrefix("chapters:")
	}
	for _, it := range c.DB.ListItems() {
		if w.Paused() {
			return false
		}
		if busyStatus(it.Status) || it.Status == "skipped" || it.Size == 0 {
			continue
		}
		k := known[careID(it.Size, it.MTime)]
		if check && (k.State == "" || (k.State == "light" && !improving)) {
			use := c.gpuFor(currentVideo(it))
			if use == "" && improving && k.State == "" && config.At(cfg, "integrity.quick") != false { // short enough for the processor: the start and the end
				if w.quickOne(it) {
					return true
				}
				continue
			}
			if use != "" || !improving { // what needs the processor waits until no film is left to improve
				if w.checkOne(it, use) {
					return true
				}
				continue
			}
		}
		finished := it.Status == "done" || it.Status == "up_to_date" || (!improving && it.Status != "failed")
		if clean && k.Cleaned == 0 && k.State != "damaged" && finished && strings.EqualFold(filepath.Ext(it.Path), ".mkv") {
			if w.cleanOne(it) {
				return true
			}
		}
		if signs && k.State != "damaged" && finished && strings.EqualFold(filepath.Ext(it.Path), ".mkv") && w.signsOne(it, shown["signs:"+it.Key]) {
			return true
		}
		if marks && k.State != "damaged" && finished && strings.EqualFold(filepath.Ext(it.Path), ".mkv") {
			var n chapterNote
			_ = json.Unmarshal([]byte(notes["chapters:"+it.Key]), &n)
			if c.chapterDue(it, n) && w.chaptersOne(it) {
				return true
			}
		}
	}
	return dubs && w.nextDub()
}

// careBaseline: the files that were on the disk when the integrity check arrived (1.83) are taken as good, because Tdarr
// had read them all. Not the AV1 ones, which its graphics chip could not read. Done once.
func (c *Ctx) careBaseline() {
	var done bool
	if c.DB.KVGet("care_baseline", &done) && done || !config.Bool(c.Config(), "integrity.known_good") {
		return
	}
	n := 0
	known := c.DB.CareAll()
	for _, it := range c.DB.ListItems() {
		v := currentVideo(it)
		id := careID(it.Size, it.MTime)
		if it.Size == 0 || v == nil || v.Codec == "" || v.Codec == "av1" || known[id].State != "" {
			continue
		}
		c.DB.CareSet(CareRow{ID: id, Key: it.Key, Title: it.Title, State: "ok", Detail: "checked before by Tdarr", Checked: Now(), Cleaned: known[id].Cleaned})
		n++
	}
	if n > 0 {
		c.DB.KVSet("care_baseline", true)
		c.Log("", fmt.Sprintf("Integrity: %d files already checked by Tdarr are taken as good; only the AV1 ones and the new ones are checked", n))
	}
}

// cleanWishes: when more is to be taken out than before (the commentaries, another choice of subtitles), the files
// already gone through are gone through again. Reading what one holds takes a moment; only those with something to take
// out are rebuilt.
func (c *Ctx) cleanWishes() {
	cfg := c.Config()
	now := flowWishes(cfg)
	var was string
	if c.DB.KVGet("clean_wishes", &was) && was == now {
		return
	}
	_ = c.DB.x("UPDATE care SET cleaned=0 WHERE cleaned<>0")
	c.DB.KVSet("clean_wishes", now)
}

// quickOne checks the start and the end of a film that only the processor can read.
func (w *Worker) quickOne(it Item) bool {
	c := w.c
	path := c.Local(it.Path)
	id, err := fileCareID(path)
	if err != nil || id != careID(it.Size, it.MTime) {
		return false
	}
	mi, err := media.Probe(path, media.Options{})
	if err != nil {
		return false
	}
	w.setCare(&CareNow{Key: it.Key, Title: it.Title, What: "quick"})
	r, err := media.QuickCheck(path, mi)
	if err != nil {
		return false
	}
	if r.State != "damaged" {
		r.State = "light"
	}
	w.record(it, id, r)
	return true
}

func currentVideo(it Item) *media.Video {
	var cur struct {
		Video *media.Video `json:"video"`
	}
	_ = json.Unmarshal([]byte(it.Current), &cur)
	return cur.Video
}

// checkOne decodes one film of the library. false = the file could not be read (another one is tried).
func (w *Worker) checkOne(it Item, dev string) bool {
	c := w.c
	path := c.Local(it.Path)
	id, err := fileCareID(path)
	if err != nil || id != careID(it.Size, it.MTime) {
		return false // not there, or changed since the inventory: the next scan sorts it out
	}
	mi, err := media.Probe(path, media.Options{})
	if err != nil {
		return false // "Unreadable files" already lists these
	}
	if dev != "" { // (its description in the list may be old)
		if dev = c.gpuFor(mi.Video); dev == "" && w.Improving("") {
			return false
		}
	}
	now := &CareNow{Key: it.Key, Title: it.Title, What: "integrity", GPU: dev != ""}
	w.setCare(now)
	if c.checks.wanted() || !c.checks.try(libraryKey, it.Title, dev != "") {
		return false // the new files first
	}
	r, err := media.CheckIntegrity(path, mi, media.CheckOptions{Care: true, Device: dev, Rate: func(r media.Rate) { c.checks.speed(libraryKey, r) },
		Stop: func() bool { return w.Paused() || c.checks.wanted() }}, func(p float64) {
		n := *now
		n.Pct = p * 100
		c.checks.move(libraryKey, n.Pct)
		w.setCare(&n)
	})
	c.checks.free(libraryKey)
	if err != nil {
		if !errors.Is(err, media.ErrStopped) {
			c.Warn(it.Key, "The integrity check could not run: %v", err)
		}
		return false
	}
	w.record(it, id, r)
	return true
}

// record writes a result down; a damaged film goes to the front of the line.
func (w *Worker) record(it Item, id string, r media.IntegrityResult) {
	c := w.c
	row := c.DB.CareGet(id)
	row.Key, row.Title, row.State, row.Detail, row.GPU, row.Checked = it.Key, it.Title, r.State, r.Detail, r.GPU, Now()
	c.DB.CareSet(row)
	if r.State != "damaged" {
		return
	}
	c.Warn(it.Key, "Damaged file: %s. Another version is looked for; this one stays until the new one is ready", r.Detail)
	c.DB.AddHistory(it.Key, "damaged", short(r.Detail, 200))
	if x := c.DB.GetItem(it.Key); x != nil && !busyStatus(x.Status) {
		c.DB.UpdateItem(it.Key, F{"status": "wanted", "checked": 0, "note": "Damaged file: " + short(r.Detail, 200)})
		w.SetPinned(append([]string{it.Key}, w.Pinned()...))
	}
}

// cleanOne cleans one finished file. false = there was nothing to take out.
func (w *Worker) cleanOne(it Item) bool {
	c := w.c
	path := c.Local(it.Path)
	id, err := fileCareID(path)
	if err != nil || id != careID(it.Size, it.MTime) {
		return false
	}
	w.setCare(&CareNow{Key: it.Key, Title: it.Title, What: "cleaning"})
	plan, err := c.planCleaning(it, path)
	row := c.DB.CareGet(id)
	row.Key, row.Title = it.Key, it.Title
	if err != nil || plan == nil {
		row.Cleaned = 1
		if err != nil {
			row.Cleaned = 2
		}
		c.DB.CareSet(row)
		if err == nil {
			c.sideSubs(it.Key, path)
			if cl := c.cleanFor(it.Key, path); cl != nil && cl.NoTitle && cl.Titled { // one line in its header: the film is not written again
				return w.editHeader(it, path, "cleaning", func() error { return media.Untitle(path) }, func(_ string, err error) {
					if err == nil {
						c.DB.AddHistory(it.Key, "cleaned", "Hidden title removed")
					} else if !errors.Is(err, errShared) {
						c.Warn(it.Key, "The hidden title could not be removed: %v", err)
					}
				})
			}
		}
		return false
	}
	if x := c.DB.GetItem(it.Key); x == nil || busyStatus(x.Status) {
		return false // it was taken meanwhile
	}
	b, _ := json.Marshal(plan)
	c.DB.UpdateItem(it.Key, F{"plan": string(b)})
	if !w.Submit("finalize", it.Key) {
		return false
	}
	for { // one at a time
		time.Sleep(careTick)
		w.mu.Lock()
		t := tag{"finalize", it.Key}
		busy := w.queued[t] || w.running[t]
		w.mu.Unlock()
		if !busy {
			return true
		}
	}
}

var careTick = 2 * time.Second

// CareReport is the summary shown on the page.
func (c *Ctx) CareReport() map[string]any {
	known := c.DB.CareAll()
	total, ok, slight, light, gpuN, waiting, cleaned, notCleaned := 0, 0, 0, 0, 0, 0, 0, 0
	damaged, glitchy := []CareRow{}, []CareRow{}
	for _, it := range c.DB.ListItems() {
		if it.Size == 0 || it.Status == "skipped" {
			continue
		}
		total++
		k := known[careID(it.Size, it.MTime)]
		k.Key, k.Title = it.Key, it.Title
		switch k.State {
		case "ok":
			ok++
		case "slight":
			slight++
			glitchy = append(glitchy, k)
		case "damaged":
			damaged = append(damaged, k)
		case "light":
			light++
			waiting++
		default:
			if c.gpuFor(currentVideo(it)) == "" {
				waiting++
			}
		}
		if k.GPU {
			gpuN++
		}
		switch k.Cleaned {
		case 1:
			cleaned++
		case 2:
			notCleaned++
		}
	}
	dev := strings.TrimSpace(config.Str(c.Config(), "integrity.gpu_device"))
	why := "no graphics chip chosen"
	if dev != "" {
		why = media.GPUWorks(dev)
	}
	var now *CareNow
	improving := false
	if c.Worker != nil {
		now, improving = c.Worker.Care(), c.Worker.Improving("")
	}
	return map[string]any{"total": total, "ok": ok, "slight": slight, "light": light, "damaged": len(damaged), "by_gpu": gpuN, "cpu_waiting": waiting, "cleaned": cleaned,
		"not_cleaned": notCleaned, "bad": damaged[:min(200, len(damaged))], "glitchy": glitchy[:min(200, len(glitchy))], "gpu_problem": why, "now": now, "improving": improving}
}
