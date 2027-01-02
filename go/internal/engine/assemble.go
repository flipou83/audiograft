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
	"time"

	"github.com/flipou83/audiograft/internal/arr"
	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/langs"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/mux"
)

// From an approved plan to the new file in its place:
//   1. checkPlan     is the plan still about the file that is there?
//   2. room, sources is there space, and are the versions still what they were?
//   3. spec          which tracks go where, under which names
//   4. build         mkvmerge puts them together
//   5. verify        the new file is checked against its sources (verify.go)
//   6. newName       the name it will have
//   7. replace       it takes the place of the old one (which is kept until Radarr/Sonarr have answered)
//   8. record        what changed goes in the history

// assembly is one plan being applied.
type assembly struct {
	c               *Ctx
	cfg             config.Map
	key             string
	item            Item
	plan            StoredPlan
	target          string      // the file to replace
	st              os.FileInfo // what it was when the work began
	before          arr.FileScore
	requireNotLower bool
	basePath        string // the version giving the picture
	baseInfo        *media.Info
	donorCh         [][]int // channels of the lent tracks, read once per file
	work            string  // the work folder, if there is one
	tmp, localTmp   string
	built           *media.Info // what the new file contains, read while verifying it
	finalPath       string
	nameNote        string
	flow            Flow   // the treatment of this file (see flow.go)
	chapterState    string // what is known of the chapters of the new file
	nChapters       int    // chapters written in it (0 = those of the picture)
}

// Finalize builds the new file from the approved plan, checks it, swaps it in, tells Radarr/Sonarr, and deletes the
// downloads. Nothing touches the original until the new file is assembled AND verified; the original is kept as a
// backup during the swap and put back if Radarr/Sonarr rate the new file lower.
func (c *Ctx) Finalize(key string) (err error) {
	finalizing.Add(1)
	defer finalizing.Add(-1)
	it := c.DB.GetItem(key)
	if it == nil || it.Plan == "" {
		return skipf("there is no plan to apply")
	}
	var plan StoredPlan
	if e := json.Unmarshal([]byte(it.Plan), &plan); e != nil {
		return skipf("the stored plan is unreadable: %v", e)
	}
	defer c.takeFilm(key, LocalPath(c.Config(), it.Path, "arr"))()
	if plan.CleanOnly {
		return c.cleanItem(key, *it, plan)
	}
	defer c.endRail(key)
	a := &assembly{c: c, cfg: c.Config(), key: key, item: *it, plan: plan, basePath: plan.Base.Path}
	if err := a.checkPlan(); err != nil {
		return err
	}
	defer c.DB.KVDel("early:" + key) // (a program that is stopped does not come here: that is what the note is for)
	a.localTmp = beside(a.target, ".audiograft-tmp")
	a.tmp = a.localTmp
	if a.work = strings.TrimSpace(config.Str(a.cfg, "after.work_dir")); a.work != "" {
		_ = os.MkdirAll(a.work, 0o755)
		a.tmp = filepath.Join(a.work, key+".audiograft-tmp.mkv")
	}
	defer func() { removeQuiet(a.tmp); removeQuiet(a.localTmp) }()
	defer a.letGoEarly()()
	func() {
		defer func() {
			if r := recover(); r != nil {
				a.failed(fmt.Sprint(r))
				panic(r)
			}
		}()
		err = a.replaceFile()
	}()
	if err != nil {
		if !AsAway(err) { // (the library is away: what was downloaded is kept for when it is back)
			a.failed(short(err.Error(), 200))
		}
		return err
	}
	return a.settle()
}

// takeFilm waits until nobody else is replacing this file. Sonarr may give an episode a new number while it is being worked
// on: the same file is then in the list twice, and two assemblies would write in the same working file.
func (c *Ctx) takeFilm(key, target string) (free func()) {
	for {
		if _, taken := c.films.LoadOrStore(target, key); !taken {
			return func() { c.films.Delete(target) }
		}
		if c.IsCancelled(key) {
			panic(Cancelled{})
		}
		c.TouchStep(key)
		c.sleep(5 * time.Second)
	}
}

func (a *assembly) handles() []Handle {
	var hs []Handle
	for _, d := range a.plan.Downloads {
		hs = append(hs, d.Handle)
	}
	return hs
}

// failed forgets the downloads of a plan that could not be applied.
func (a *assembly) failed(why string) {
	a.c.rememberSources(a.key, &a.plan, "failed", why)
	a.c.Cleanup(a.handles(), wasStopped)
	a.c.PurgeCache(a.key, nil)
}

// letGoEarly lets the downloads go before the video check: the new file holds an exact copy of everything that was taken from the downloads: once that is proved, they only
// fill the drive while the film waits for its video check. (A damaged version would be downloaded elsewhere anyway.)
// Returned: what forgets this permission once the work is over.
func (a *assembly) letGoEarly() func() {
	c := a.c
	c.mu.Lock()
	if c.early == nil {
		c.early = map[string]func(){}
	}
	c.early[a.key] = func() {
		if hs := a.handles(); len(hs) > 0 {
			c.DB.KVSet("early:"+a.key, true)
			c.Log(a.key, "The new file is identical to its sources: the downloads are removed now, before the video check")
			c.Cleanup(hs, wasUsed)
		}
	}
	c.mu.Unlock()
	return func() { c.mu.Lock(); delete(c.early, a.key); c.mu.Unlock() }
}

// checkPlan: the plan is still about the file that is there, and Radarr/Sonarr would not rate the new one lower.
func (a *assembly) checkPlan() error {
	c := a.c
	a.target = LocalPath(a.cfg, a.item.Path, "arr")
	var e error
	if a.st, e = os.Stat(a.target); e != nil {
		return c.vanished(a.item, e)
	}
	// stopped while it waited for its video check, when its downloads were already removed: nothing failed
	var early bool
	if c.DB.KVGet("early:"+a.key, &early) {
		c.DB.KVDel("early:" + a.key)
		if _, e := os.Stat(a.plan.Base.Path); e != nil && a.plan.Base.ID != "existing" {
			return skipf(restarted)
		}
		for _, d := range a.plan.Donors {
			if _, e := os.Stat(d.Path); e != nil && d.ID != "existing" {
				return skipf(restarted)
			}
		}
	}
	if a.st.Size() != a.plan.TargetSize || absf(float64(a.st.ModTime().UnixNano())/1e9-a.plan.TargetMTime) > 1 {
		return skipf("the file changed since the plan was made - search again")
	}
	if c.isMissing(a.item) && c.arrivedMeanwhile(a.item) {
		return skipf("%s found it meanwhile: nothing was put in its place", capital(a.item.App))
	}
	c.DB.UpdateItem(a.key, F{"status": "running", "progress": 0})
	a.before = c.arrView(a.item)
	a.requireNotLower = config.At(a.cfg, "after.require_score_not_lower") != false && !a.plan.Lighter && !c.Damaged(a.item) // a damaged file, or one over the limit, is never put back for its rating
	if a.requireNotLower && FrankensteinScoring(a.cfg) && a.plan.NewTitle != "" && a.before.Score != nil {
		// (a name that Radarr/Sonarr does not tie to this film has a score of 0 for them: it says nothing)
		if p := c.Parse(a.item.App, a.plan.NewTitle); c.Arr(a.item.App).IsSameItem(p, a.item.Arr()) && p.Score != nil && *p.Score < *a.before.Score {
			return skipf("the new file would be rated %d by %s, lower than the current %d: nothing was changed", *p.Score, capital(a.item.App), *a.before.Score)
		}
	}
	return nil
}

// replaceFile builds the new file, checks it, and puts it in the place of the old one.
func (a *assembly) replaceFile() error {
	c := a.c
	defer c.building.end(a.key)
	if err := a.room(); err != nil {
		return err
	}
	if err := a.readSources(); err != nil {
		return err
	}
	a.treat()
	c.startParts(a.key, a.plan, a.baseInfo, a.donorCh)
	c.startRail(a.key, a.plan, a.baseInfo, a.basePath, a.tmp)
	c.Step(a.key, "Assembling the new file", c.partsMean(a.key))
	spec, err := a.spec()
	if err != nil {
		return err
	}
	spec.Chapters, a.nChapters = a.chapters()
	defer removeQuiet(spec.Chapters)
	c.builds.enter(c, a.key, a.item.Title, false, c.assembliesAtOnce, func(place, of int) {
		c.part(a.key, waitText("the assembly", place, of), partFinal, 0, "In the queue")
	})
	defer c.builds.free(a.key)
	if err := a.build(&spec); err != nil {
		return err
	}
	if a.built, err = c.verify(a.key, a.plan, a.expected(spec), a.basePath, a.tmp, a.cfg); err != nil {
		return err
	}
	c.part(a.key, "Replacing the file", -1, 95, "Putting in place")
	newTarget := a.newName()
	if a.tmp, err = c.nextToTheFilm(a.key, a.tmp, or(newTarget, a.target)); err != nil {
		return err
	}
	if err := c.waitWatched(a.item, a.target); err != nil {
		return err
	}
	// the last look: hours may have passed since the first line of this function
	if now, e := os.Stat(a.target); e != nil {
		return c.vanished(a.item, e)
	} else if now.Size() != a.st.Size() || !now.ModTime().Equal(a.st.ModTime()) {
		return skipf("the file changed while the new one was being built - search again")
	}
	a.finalPath, err = c.replace(a.key, a.target, a.tmp, a.cfg, newTarget, a.requireNotLower)
	if err != nil {
		return err
	}
	if a.finalPath != a.target {
		c.Logf(a.key, "New file name: %s", filepath.Base(a.finalPath))
	}
	return nil
}

// room waits until there is space for the new file.
func (a *assembly) room() error {
	c := a.c
	bi, e := os.Stat(a.basePath)
	if e != nil {
		return e
	}
	need := float64(bi.Size())*1.05 + float64(1<<30)
	if len(a.plan.Donors) > 0 { // the sound that is added has its own weight
		if mi, e := media.Probe(a.basePath, media.Options{}); e == nil {
			for _, d := range a.plan.Donors {
				for _, t := range d.Tracks {
					need += mi.Duration * float64(media.GuessBps(t.Cls)) / 8 * 1.3
				}
			}
		}
	}
	dirs := []string{filepath.Dir(a.target)}
	if a.work != "" {
		dirs = append(dirs, a.work)
	}
	switch full := c.waitRoom(a.key, need, dirs...); full {
	case "":
	case a.work:
		return skipf("not enough free disk space in the work folder %s", a.work)
	default:
		return skipf("not enough free disk space next to the file")
	}
	return nil
}

// readSources reads the version giving the picture, once for the progress bar, the assembly and the verification, and makes
// sure it still is the same film as the file.
func (a *assembly) readSources() (err error) {
	c := a.c
	a.donorCh = make([][]int, len(a.plan.Donors)) // channels of the lent tracks, read once per file
	for k, d := range a.plan.Donors {
		a.donorCh[k] = channelCounts(d.Path)
	}
	// read once, used three times (progress bar, assembly, verification): each reading costs ffprobe, mediainfo and a
	// look at frames
	a.baseInfo, err = media.Probe(a.basePath, media.DefaultOptions)
	if err != nil {
		return err
	}
	if a.plan.Base.ID != "existing" && a.plan.Whole == nil { // a plan may be old (made before a restart, or by an earlier version of Audiograft)
		cur, e := c.readCurrent(a.item, a.target, media.Options{})
		if e != nil {
			return e
		}
		if cur.Approx {
			if why := aboutTheLength(cur.Duration, a.baseInfo.Duration); why != "" {
				c.failPlanBase(a.key, a.plan, why)
				return skipf("%s", why)
			}
		} else if d, _ := lengthGap(cur.Duration, a.baseInfo.Duration); cur.Duration <= 0 || d < -c.lengthTolerance() || d > 60 {
			c.failPlanBase(a.key, a.plan, "another length than your file")
			return skipf("durations too different (%.0fs vs %.0fs): another cut?", cur.Duration, a.baseInfo.Duration)
		}
	}
	return nil
}

// spec says which tracks go in the new file, in which order and under which names.
func (a *assembly) spec() (mux.Spec, error) {
	c := a.c
	spec := mux.Spec{Out: a.tmp, Base: a.basePath}
	spec.Clean = c.cleanFor(a.key, a.basePath) // the file is rebuilt anyway: what is not wanted leaves at the same time
	var donorIDs [][]int
	for k, d := range a.plan.Donors {
		ids, e := mux.AudioIDs(d.Path)
		if e != nil {
			return spec, e
		}
		var sel []int
		var delay []float64
		var lang, name []string
		for _, t := range d.Tracks {
			if t.Ordinal < 0 || t.Ordinal >= len(ids) {
				return spec, skipf("a donor file has no audio track number %d", t.Ordinal)
			}
			sel = append(sel, ids[t.Ordinal])
			delay = append(delay, t.DelayMS)
			lang = append(lang, t.Lang)
			name = append(name, media.AudioTrack{Lang: t.Lang, Cls: t.Cls, Channels: at(a.donorCh[k], t.Ordinal), Title: t.Name}.StandardName())
		}
		donorIDs = append(donorIDs, sel)
		dn := mux.Donor{Path: d.Path, IDs: sel, DelayMs: delay, Lang: lang, Name: name}
		if len(d.Tracks) > 0 {
			dn.Scale = d.Tracks[0].Scale
		}
		spec.Donors = append(spec.Donors, dn)
	}
	total := len(a.baseInfo.Audio)
	all := len(a.plan.Keep) == total
	for i, o := range a.plan.Keep {
		if o != i {
			all = false
		}
	}
	spec.KeepAll, spec.BaseKeep = all, a.plan.Keep
	if len(a.plan.Order) > 0 {
		bids, e := mux.AudioIDs(a.basePath)
		if e != nil {
			return spec, e
		}
		dpos := map[string]int{}
		dtr := map[string]map[int]int{}
		for n, d := range a.plan.Donors {
			dpos[d.ID] = n
			dtr[d.ID] = map[int]int{}
			for i, t := range d.Tracks {
				dtr[d.ID][t.Ordinal] = donorIDs[n][i]
			}
		}
		for _, o := range a.plan.Order {
			switch {
			case o.Src == a.plan.Base.ID && o.Ordinal < len(bids):
				spec.Order = append(spec.Order, [2]int{0, bids[o.Ordinal]})
			default:
				if n, ok := dpos[o.Src]; ok {
					spec.Order = append(spec.Order, [2]int{n + 1, dtr[o.Src][o.Ordinal]})
				}
			}
		}
	}
	a.nameTracks(&spec)
	a.tellFrench(&spec)
	if au := a.flow.Audio; au.set { // as chosen on the page of the treatment
		spec.AsMarked = !au.On || au.Default == "file"
		if !au.On || au.Names == "file" {
			spec.BaseNames = nil
			for n := range spec.Donors {
				spec.Donors[n].Name = nil
			}
		}
	}
	if a.plan.Subs != nil && a.plan.Base.ID != "existing" {
		spec.Subs = []mux.SubDonor{{Path: a.target, IDs: a.plan.Subs.IDs, DelayMs: a.plan.Subs.DelayMS, Scale: a.plan.Subs.Scale}}
		if a.plan.Subs.Styled {
			spec.Subs[0].Fonts = mux.Fonts(a.target)
		}
	}
	a.signs(&spec)
	return spec, nil
}

// baseName is the name of the version giving the picture.
func (a *assembly) baseName() string {
	if a.plan.Base.ID == "existing" {
		return strings.TrimSuffix(filepath.Base(a.target), filepath.Ext(a.target))
	}
	name := ""
	for _, s := range a.plan.Sources {
		if s.GUID == a.plan.Base.ID {
			name = s.Release
		}
	}
	return name
}

// nameTracks gives the tracks of the base the names (and the languages, when they were heard) the new file will show.
func (a *assembly) nameTracks(spec *mux.Spec) {
	c := a.c
	spec.BaseNames = map[int]string{}
	heard := *a.baseInfo
	heard.Audio = slices.Clone(a.baseInfo.Audio)
	baseName := a.baseName()
	c.applyHeard(a.basePath, &heard)
	spec.BaseLangs = map[int]string{}
	for i, t := range media.MarkFrench(baseName, heard.Audio) {
		spec.BaseNames[t.Ordinal] = t.StandardName()
		if t.Lang != a.baseInfo.Audio[i].Lang { // the new file says what the old one did not
			spec.BaseLangs[t.Ordinal] = t.Lang
		}
	}
}

// tellFrench: with the Québec voices in the new file, every other French track says that it is the one of France.
func (a *assembly) tellFrench(spec *mux.Spec) {
	type place struct {
		donor, i int // donor -1: the base
	}
	var all []media.AudioTrack
	var where []place
	for _, o := range a.plan.Keep {
		if o < len(a.baseInfo.Audio) {
			t := a.baseInfo.Audio[o]
			if l := spec.BaseLangs[t.Ordinal]; l != "" {
				t.Lang = l
			}
			t.Title = spec.BaseNames[t.Ordinal]
			all, where = append(all, t), append(where, place{-1, t.Ordinal})
		}
	}
	for k, d := range a.plan.Donors {
		for i, t := range d.Tracks {
			all = append(all, media.AudioTrack{Lang: t.Lang, Cls: t.Cls, Channels: at(a.donorCh[k], t.Ordinal), Title: spec.Donors[k].Name[i]})
			where = append(where, place{k, i})
		}
	}
	media.TellFrench(all)
	for n, t := range all {
		if langs.Norm(t.Lang) != "fra" {
			continue
		}
		if p := where[n]; p.donor < 0 {
			spec.BaseNames[p.i] = t.StandardName()
		} else {
			spec.Donors[p.donor].Name[p.i] = t.StandardName()
		}
	}
}

// holes is what mkvmerge says of a file with missing or damaged pieces.
var holes = regexp.MustCompile(`(?i)invalid data|error in the matroska file structure|resync|no headers were found`)

// build runs mkvmerge. When the subtitles of the present file cannot be added, they are taken out of the spec.
func (a *assembly) build(spec *mux.Spec) error {
	c := a.c
	size := fileMB(spec.Base)
	run := func() (warns []string, e error) {
		cmd, e := mux.BuildCommand(*spec)
		if e != nil {
			return nil, e
		}
		_, warns, e = mux.Run(cmd, func(p int) {
			c.part(a.key, "Assembling the new file", -1, 0.95*float64(p), "Assembling")
			c.going(a.key, "Assembling the new file", "mbs", size*float64(p)/100)
		})
		return warns, e
	}
	warns, e := run()
	if e != nil && len(spec.Subs) > 0 && !errors.Is(e, mux.ErrStalled) { // a bad moment (no memory left, a share that hiccups) is no reason to lose them
		warns, e = run()
	}
	if e != nil && len(spec.Subs) > 0 && !errors.Is(e, mux.ErrStalled) { // the film matters more than its subtitles
		c.Warn(a.key, "The subtitles of the present file could not be added, the file is assembled without them: %v", e)
		spec.Subs = nil
		warns, e = run()
	}
	if e != nil {
		return e
	}
	for _, w := range warns {
		c.Warn(a.key, "mkvmerge: %s", w)
		a.plan.Doubt = a.plan.Doubt || holes.MatchString(w)
	}
	return nil
}

// expected is what must be found in the new file, once cleaned.
func (a *assembly) expected(spec mux.Spec) *media.Info {
	expected := *a.baseInfo
	expected.Audio = slices.Clone(a.baseInfo.Audio)
	for o, l := range spec.BaseLangs {
		expected.Audio[o].Lang = l
	}
	expected.NSub = spec.Clean.Expected(a.baseInfo.NSub)
	expected.NCover, expected.NAttach = spec.Clean.Left(a.baseInfo.NCover, a.baseInfo.NAttach)
	if spec.Chapters != "" {
		expected.NChapters = a.nChapters
	}
	for _, d := range spec.Subs {
		expected.NSub += len(d.IDs)
		expected.NAttach += len(d.Fonts)
	}
	return &expected
}

// noDiskName takes out of a name what a disk refuses, or a share made for Windows ("Fahrenheit 9/11").
var noDiskName = strings.NewReplacer("/", "-", `\`, "-", ":", "-", "*", "", "?", "", `"`, "", "<", "", ">", "", "|", "-")

// newName is the path the new file will have when its name changes ("" = it keeps the name of the old one).
func (a *assembly) newName() string {
	c := a.c
	newTarget := ""
	if config.At(a.cfg, "after.rename_to_match") != false {
		title := a.plan.NewTitle
		if title == "" || !keepsEpisode(a.item, title, a.target) {
			title = strings.TrimSuffix(filepath.Base(a.target), filepath.Ext(a.target))
		}
		if nm, _, note := c.bestName(a.item, title, strings.TrimSuffix(filepath.Base(a.target), filepath.Ext(a.target)), a.built.Audio, a.plan); note != "" {
			title, a.nameNote = nm, note
			c.Logf(a.key, "%s", note)
			if nm, _, why := c.pointedName(a.item, title, a.built.Audio, 0); nm != "" {
				title, a.nameNote = nm, note+"\n"+why
				c.Logf(a.key, "%s", why)
			}
		}
		if !keepsEpisode(a.item, title, a.target) {
			title = strings.TrimSuffix(filepath.Base(a.target), filepath.Ext(a.target))
		}
		cand := filepath.Join(filepath.Dir(a.target), noDiskName.Replace(title)+".mkv")
		if filepath.Base(cand) != filepath.Base(a.target) && !exists(cand) && len(filepath.Base(cand)) <= 240 {
			newTarget = cand
		}
	}
	if newTarget == "" && !strings.HasSuffix(strings.ToLower(a.target), ".mkv") { // .mp4/.avi/... become .mkv
		// never write Matroska under an .mp4 name: when "Film.mkv" is already another file, a free name is taken
		newTarget = freeName(strings.TrimSuffix(a.target, filepath.Ext(a.target)), ".mkv")
		c.Logf(a.key, "The file is %s: the improved version is saved as .mkv", filepath.Ext(a.target))
	}
	return newTarget
}

// settle: the new file is in place. Radarr/Sonarr are told, and the old one comes back if they rate the new one lower.
func (a *assembly) settle() error {
	c := a.c
	c.Cleanup(a.handles(), wasUsed) // the work is done: nothing downloaded is kept
	c.PurgeCache(a.key, nil)
	arrPath := a.item.Path
	renamed := ""
	if a.finalPath != a.target {
		arrPath = renamedPath(a.item.Path, a.finalPath)
		renamed = arrPath
	}
	after := c.notify(a.key, a.item, a.cfg, a.finalPath, &a.before, renamed, false)
	c.mu.Lock()
	backup := c.backups[a.key]
	delete(c.backups, a.key)
	c.mu.Unlock()
	var b, n *int
	b = a.before.Score
	if after != nil {
		n = after.Score
	}
	if a.requireNotLower && backup != "" && b != nil && n != nil && *n < *b {
		if !c.revertSwap(a.key, a.item, a.finalPath, a.target, backup) {
			return skipf("%s rates the new file %d, lower than the original %d, and the original could not be put back (it is kept here: %s)", capital(a.item.App), *n, *b, backup)
		}
		return skipf("%s rates the new file %d, lower than the original %d: the original file was put back", capital(a.item.App), *n, *b)
	}
	if backup != "" && !config.Bool(a.cfg, "after.keep_backup") {
		if os.Remove(backup) == nil {
			c.DB.DelBackup(backup)
		}
	}
	if w := a.plan.Whole; w != nil {
		c.moveSubtitles(a.key, a.finalPath, w.Stretches)
		a.nameNote = strings.TrimSpace(a.nameNote + "\n" + w.Why)
	}
	if after != nil {
		c.protectAfterSwap(a.key, a.item, a.cfg, &a.before, renamed, after)
	}
	if a.plan.Lighter {
		c.failTooHeavy(a.item)
	}
	c.sideSubs(a.key, a.finalPath)
	c.archiveCopy(a.key, a.finalPath)
	nw := *a.built // the very file that was verified, now under its final name
	nw.Path = a.finalPath
	c.rememberSources(a.key, &a.plan, "applied", "")
	a.record(&nw, arrPath, b, n)
	return nil
}

// changes compares the old file and the new one, for the history.
func (a *assembly) changes(nw *media.Info, b, n *int) Change {
	c := a.c
	var bc struct {
		Audio []media.AudioTrack `json:"audio"`
		Video *media.Video       `json:"video"`
	}
	if a.item.Current != "" {
		_ = json.Unmarshal([]byte(a.item.Current), &bc)
	}
	kept := map[int]bool{}
	for _, o := range a.plan.Keep {
		kept[o] = true
	}
	ch := Change{SizeBefore: intPtr(a.st.Size()), ScoreBefore: b, ScoreAfter: n, VideoBefore: labVideo(bc.Video), VideoAfter: labVideo(nw.Video),
		Note: c.whyLines(a.item, a.plan, bc.Video, nw, a.target, a.finalPath, b, n) + or2(a.nameNote), Sources: a.plan.Sources, Remux: c.remuxRef(a.item, nw.Video, nw.Duration)}
	if fi, e := os.Stat(a.finalPath); e == nil {
		ch.SizeAfter = intPtr(fi.Size())
	}
	for _, t := range bc.Audio {
		ch.AudioBefore = append(ch.AudioBefore, labTrack(t))
	}
	for _, t := range nw.Audio {
		ch.AudioAfter = append(ch.AudioAfter, labTrack(t))
	}
	_, donorPos := outputPositions(a.plan)
	for n, d := range a.plan.Donors {
		for i, t := range d.Tracks {
			name := t.Name
			if j := donorPos[n][i]; j < len(nw.Audio) && nw.Audio[j].Title != "" {
				name = nw.Audio[j].Title // the name as it is really written in the file
			}
			ch.Added = append(ch.Added, name)
		}
	}
	if a.plan.Base.ID == "existing" {
		for o, t := range bc.Audio {
			if !kept[o] {
				ch.Removed = append(ch.Removed, labTrack(t))
			}
		}
	}
	return ch
}

// record writes down that the file is done.
func (a *assembly) record(nw *media.Info, arrPath string, b, n *int) {
	c := a.c
	c.DB.AddChange(a.key, "applied", a.changes(nw, b, n))
	c.remedyResult(a.key, true)
	expl := strings.Join(a.plan.Explain[:min(3, len(a.plan.Explain))], "; ")
	hist := expl
	if b != nil && n != nil {
		hist += fmt.Sprintf(" | score %d -> %d", *b, *n)
	}
	c.DB.AddHistory(a.key, "modified", hist)
	now := Now()
	c.DB.UpdateItem(a.key, F{"last_modified": now, "checked": now, "last_detail": now, "available": nil, "fail_count": 0})
	done := F{"status": "done", "step": "Done", "progress": 100, "current": string(nw.Summary()), "plan": nil, "path": arrPath,
		"note": "Updated: " + expl}
	if fi, e := os.Stat(a.finalPath); e == nil { // Radarr/Sonarr may already have renamed it: the next scan finds it
		done["size"], done["mtime"] = fi.Size(), float64(fi.ModTime().UnixNano())/1e9
	}
	c.DB.UpdateItem(a.key, done)
	was := CareRow{}
	if a.plan.Base.ID == "existing" {
		was = c.DB.CareGet(careID(a.plan.TargetSize, a.plan.TargetMTime))
	}
	c.careMoved(a.key, a.finalPath, was)
	c.noteChapterState(a.key, a.finalPath, a.chapterState)
	c.DB.ClearAttempts(a.key)
	c.Log(a.key, "Done. New file in place and verified.")
}
