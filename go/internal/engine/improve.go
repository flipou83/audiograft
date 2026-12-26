//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/langs"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/planner"
)

// One file, from the search to a plan ready to be applied:
//   1. openFile      what the file really holds, and the rules it follows
//   2. byNames       are the names of the versions promising? (nothing is downloaded)
//   3. knownVersions the versions left, with what was really found in the downloaded ones
//   4. choose        the best combination of them
//   5. fetch         download what it needs, all at once; then back to 3, now that more is known
//   6. storePlan     everything is here: keep the plan, and apply it or wait for an approval

// improving is one file being worked on.
type improving struct {
	c         *Ctx
	cfg       config.Map
	key       string
	item      Item
	path      string
	P         planner.Prefs
	orig      string
	cur       *media.Info     // what the file holds
	curSrc    *planner.Source // the same, for the planner
	scorer    planner.Scorer
	minScore  *int
	weight    float64
	cands     []*Cand          // the versions still in the running
	failed    map[string]bool  // versions set aside
	real      map[string]*Real // versions downloaded and opened
	realOrder []string         // in the order they came
	looked    map[string]bool  // versions whose start was read (or could not be)
	told      map[string]bool
	lastSig   string // the last plan announced in the journal
	fails     int    // downloads that failed
	inARow    int    // ... without a good one in between
	tries     int
	later     int // versions put off because their indexer asked to wait
	odd       oddFile
}

func (c *Ctx) processItem(key string, prepareOnly bool) (err error) {
	cfg := c.Config()
	it := c.DB.GetItem(key)
	if it == nil {
		return nil
	}
	item := *it
	if prepareOnly && config.At(cfg, "search.precheck_names") == false {
		c.DB.UpdateItem(key, F{"last_names": 0})
		return &Prepared{Msg: "ready"} // no name check wanted: the download step does the whole search
	}
	// a search made a little while ago (by the preparation) is reused: the download starts right away
	hours := reuseHours(cfg)
	if seed := c.takeSeed(key); len(seed) > 0 { // a version just announced: judged with those already known, without any search
		c.RelCache.Set(key, seed)
	} else if prepareOnly || item.LastNames == 0 || Now()-item.LastNames > hours*3600 || !c.loadStoredReleases(key) {
		c.RelCache.Delete(key)
	} else {
		c.Logf(key, "Using the search prepared earlier (%d min ago): no new search", int((Now()-item.LastNames)/60))
	}
	c.ResetStages(key)
	c.Tell(key, "start")
	w, err := c.openFile(item)
	if w == nil || err != nil {
		return err
	}
	defer func() {
		r := recover()
		if (err != nil && !AsAway(err)) || r != nil { // (a service is away: what is here is kept for when it is back)
			var hs []Handle
			for _, rl := range w.real {
				hs = append(hs, rl.Handle)
			}
			c.Cleanup(hs, wasStopped)
			c.PurgeCache(key, nil)
		}
		c.RelCache.Delete(key)
		c.setDlPlan(key, nil) // the download overview is only shown while the search runs
		if r != nil {
			panic(r)
		}
	}()
	if err := w.firstList(prepareOnly); err != nil {
		return err
	}
	for loop := 0; loop < 500; loop++ { // each turn measures or rejects one version; ends when nothing is left
		w.knownVersions()
		plan, err := w.choose(loop == 0)
		if err != nil {
			if w.odd.aside && !AsAway(err) {
				w.keepYours("no other version is better than your file")
				continue
			}
			return err
		}
		need := w.lacking(plan)
		if want := plan.EstSizeGB*1.05*GB + float64(1<<30); len(need) > 0 && plan.EstSizeGB > 0 && freeBytes(filepath.Dir(w.path)) < want {
			return &Skip{Msg: "not enough free disk space next to the file", Space: true} // before downloading for nothing
		}
		if c.lookBefore(key, w.item, w.cands, need, w.looked, w.failed, w.cur.Duration) {
			continue // a version is not what its name says: another plan, and nothing was downloaded for nothing
		}
		if w.otherLength(need) {
			continue
		}
		par := config.Int(cfg, "download.parallel")
		if par <= 0 {
			par = 4
		}
		if len(need) > par {
			need = need[:par]
		}
		c.publishDl(key, plan, w.cands, w.real, strings.Join(need, "\x00"))
		if len(need) > 0 {
			if err := w.fetch(plan, need); err != nil {
				return err
			}
			continue
		}
		if again, err := w.oneOut(plan); err != nil {
			return err
		} else if again {
			continue
		}
		w.keepOnlySound(plan)
		stored, retry, err := c.alignAndPlan(key, w.item, plan, w.cur, w.curSrc, w.cands, w.real, w.orig, w.path, w.odd.whole(plan.VideoSource))
		if err != nil {
			return err
		}
		if !retry {
			return w.storePlan(plan, stored)
		}
		// a donor was refused: forget its download (done inside) and plan again
		w.realOrder = slices.DeleteFunc(w.realOrder, func(g string) bool { return w.real[g] == nil })
	}
	return &Skip{Msg: "no suitable version found after several attempts", None: true}
}

// openFile reads the file and the rules it follows (nil without an error: the file is gone and was taken off the list).
func (c *Ctx) openFile(item Item) (*improving, error) {
	cfg, key := c.Config(), item.Key
	P := c.EffectivePrefs(item)
	c.DB.UpdateItem(key, F{"status": "running", "note": "", "progress": 0})
	path := LocalPath(cfg, item.Path, "arr")
	if _, e := os.Stat(path); e != nil {
		if c.libraryAway(cfg, item) {
			return nil, &Away{"the library folder", short(e.Error(), 160)}
		}
		switch c.HealMissing(item) {
		case "removed":
			return nil, nil
		case "moved":
			item = *c.DB.GetItem(key)
			path = LocalPath(cfg, item.Path, "arr")
		default:
			return nil, skipf("file not found - check path mapping")
		}
	}
	cur, e := c.readCurrent(item, path, media.DefaultOptions)
	if e != nil {
		return nil, e
	}
	if !cur.Approx {
		c.hear(key, strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)), path, cur, append(wantedLanguages(P, item.OrigLang), langs.Norm(item.OrigLang)))
	}
	cur.Audio = media.MarkFrench(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)), cur.Audio)
	orig := item.OrigLang
	if orig == "" {
		orig = "und"
	}
	curSrc := SourceFromMedia("existing", "existing", strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)), cur)
	var scorer planner.Scorer
	var minScore *int
	weight := config.Float(cfg, "preferences.arr_score_weight")
	if weight != 0 && FrankensteinScoring(cfg) {
		scorer = c.MakeScorer(item)
		if config.Bool(cfg, "search.respect_profile_min_score") && item.ProfileID != 0 {
			v := c.Arr(item.App).MinFormatScore(item.ProfileID)
			minScore = &v
		}
	}
	c.anotherChance(item)
	return &improving{c: c, cfg: cfg, key: key, item: item, path: path, P: P, orig: orig, cur: cur, curSrc: curSrc, scorer: scorer, minScore: minScore, weight: weight,
		failed: c.DB.TriedGuids(key), real: map[string]*Real{}, looked: map[string]bool{}, told: map[string]bool{}}, nil
}

// list asks for the versions of the file (by their names only, or with a look inside).
func (w *improving) list(namesOnly bool) (err error) {
	opened := map[string]bool{}
	for g := range w.real {
		opened[g] = true
	}
	w.cands, err = w.c.CandidatesFor(w.key, w.item, w.cur, w.orig, w.failed, opened, w.P, namesOnly)
	return err
}

func (w *improving) plan(caps map[string]CapInfo) (*planner.Combo, string) {
	w.c.Step(w.key, "Working out the best combination", 0)
	var trace []string
	o := w.c.planOpts(w.item, w.cfg, w.scorer, w.weight, caps, w.minScore, &trace)
	o.CurrentAside = w.odd.aside
	p, why := planner.Plan(w.P, w.orig, w.curSrc, sourcesOf(w.cands), o)
	w.c.RecordDecision(w.key, trace)
	return p, why
}

// seen is the number of versions the indexers gave.
func (w *improving) seen() int {
	r, _ := w.c.RelCache.Get(w.key)
	return len(r)
}

// firstList gives the versions to start from. The names come first, like Radarr and Sonarr do: nothing is downloaded or
// opened when they promise nothing.
func (w *improving) firstList(prepareOnly bool) error {
	c, key := w.c, w.key
	if config.At(w.cfg, "search.precheck_names") == false {
		return w.list(false)
	}
	if err := w.list(true); err != nil {
		return err
	}
	plan, why := w.plan(c.RemuxCaps(key, w.curSrc, w.P, w.cfg))
	c.DB.UpdateItem(key, F{"last_names": Now()})
	hunt := c.HuntPending(key, w.cur, w.cands, w.orig, w.P) // a name can hide a better sound
	if plan == nil && !hunt {
		c.DB.AddHistory(key, "checked_names", fmt.Sprintf("%d versions seen, nothing better: %s", w.seen(), why))
		return &UpToDate{why}
	}
	text := "looking for better sound"
	if plan != nil {
		av := AvailableSummary(w.curSrc, plan, w.cands, w.seen())
		ab, _ := json.Marshal(av)
		c.DB.UpdateItem(key, F{"available": string(ab)})
		c.DB.AddHistory(key, "upgrade_possible", fmt.Sprintf("%s (from names; %d versions seen)", av.Text, w.seen()))
		c.Log(key, "By the names, an upgrade looks possible ("+av.Text+"): looking at the versions in detail")
		c.Tell(key, "goal", av.Text)
		text = av.Text
	} else {
		c.Log(key, "The names show nothing better, but some versions could hide a better sound: measuring them")
	}
	if prepareOnly {
		return &Prepared{Msg: text}
	}
	if pm := config.Str(w.cfg, "search.probe_mode"); hunt || (pm != "none" && pm != "") {
		return w.list(false)
	}
	return nil
}

// knownVersions brings the list up to date: the versions set aside leave it, the downloaded ones are what they really are.
func (w *improving) knownVersions() {
	c, key := w.c, w.key
	for g := range c.DB.TriedGuids(key) { // added to, never replaced: what was set aside in this run stays aside
		w.failed[g] = true
	}
	var kept []*Cand
	for _, x := range w.cands {
		if !w.failed[x.S.ID] && !w.odd.unlike(x.S.ID) {
			kept = append(kept, x)
		}
	}
	w.cands = kept
	for _, g := range w.realOrder { // downloaded versions are known for real now
		rl := w.real[g]
		if rl == nil {
			continue
		}
		var raw Rel
		var out []*Cand
		for _, x := range w.cands {
			if x.S.ID == g {
				raw = x.Raw
			} else {
				out = append(out, x)
			}
		}
		rl.Src.Here = true
		w.cands = append(out, &Cand{S: rl.Src, Raw: raw})
	}
	// the same release offered by another indexer is the same files: never download it a second time
	// (indexers announce slightly different sizes for the same files: same name and size within 15 % = same release)
	have := map[string][]float64{}
	for _, x := range w.cands {
		if w.real[x.S.ID] != nil {
			n, _ := planner.DupeName(x.S)
			have[n] = append(have[n], x.S.SizeGB)
		}
	}
	sameAsOpened := func(x *Cand) bool {
		n, _ := planner.DupeName(x.S)
		for _, sz := range have[n] {
			if sz == 0 || x.S.SizeGB == 0 || math.Abs(sz-x.S.SizeGB) <= 0.15*math.Max(sz, x.S.SizeGB) {
				return true
			}
		}
		return false
	}
	kept = nil
	for _, x := range w.cands {
		if w.real[x.S.ID] != nil || !sameAsOpened(x) {
			kept = append(kept, x)
		}
	}
	w.cands = kept
}

// choose picks the best combination of the versions known so far, and says it in the journal.
func (w *improving) choose(first bool) (*planner.Combo, error) {
	c, key := w.c, w.key
	caps := c.RemuxCaps(key, w.curSrc, w.P, w.cfg)
	if len(caps) > 0 && first {
		var parts []string
		for res, ci := range caps {
			pct := 50.0
			if w.P.Video.RemuxCap.Percent != nil {
				pct = *w.P.Video.RemuxCap.Percent
			}
			parts = append(parts, fmt.Sprintf("%s %.1f Mb/s (%v%% of %.1f Mb/s, %s of %d remux)", res, ci.Cap/1000, pct, ci.Ref/1000, or(config.Str(w.cfg, "preferences.video.remux_cap.reference"), "largest"), ci.N))
		}
		slices.Sort(parts)
		c.Log(key, "Video limit: "+strings.Join(parts, "; "))
	}
	plan, why := w.plan(caps)
	if plan == nil {
		if w.later > 0 {
			return nil, skipf("the indexer asked to wait: no answer for this one yet (%s)", why)
		}
		if len(w.real) == 0 && w.fails == 0 {
			return nil, &UpToDate{why}
		}
		return nil, &Skip{Msg: why, None: true}
	}
	c.Log(key, fmt.Sprintf("Best combination: video from %s, score %v (now %v), about %v GB", nameOf(plan.VideoSource, w.cands), plan.ScoreNew, plan.ScoreCur, plan.EstSizeGB))
	if plan.ArrScore != nil {
		cs := "None"
		if plan.ArrScoreCur != nil {
			cs = fmt.Sprint(*plan.ArrScoreCur)
		}
		c.Log(key, fmt.Sprintf("  predicted %s score of the combined file: %d (current file: %s)", capital(w.item.App), *plan.ArrScore, cs))
	}
	w.announce(plan)
	return plan, nil
}

// announce tells the page what the plan is, and which opened versions it no longer needs.
func (w *improving) announce(plan *planner.Combo) {
	c, key := w.c, w.key
	used := map[string]bool{plan.VideoSource: true}
	var dsrc []string
	for _, d := range plan.Donors {
		used[d.Source] = true
		dsrc = append(dsrc, d.Source)
	}
	for _, g := range w.realOrder {
		if !used[g] && !w.told[g] { // opened, but the new plan does not need it
			w.told[g] = true
			t := g
			if x := findCand(w.cands, g); x != nil {
				t = x.S.Title
			}
			c.Tell(key, "unused", short(t, 70))
		}
	}
	slices.Sort(dsrc)
	sig := plan.VideoSource + "|" + strings.Join(dsrc, ",")
	if sig != w.lastSig {
		w.lastSig = sig
		var names []string
		for _, d := range plan.Donors {
			names = append(names, nameOf(d.Source, w.cands))
		}
		c.Tell(key, "plan", nameOf(plan.VideoSource, w.cands), or(strings.Join(names, ", "), "-"))
	}
}

// lacking lists what the plan needs and that is not downloaded yet, the picture first.
func (w *improving) lacking(plan *planner.Combo) []string {
	all := []string{plan.VideoSource}
	for _, d := range plan.Donors {
		all = append(all, d.Source)
	}
	var need []string
	for _, s := range all {
		if s != "existing" && w.real[s] == nil && !slices.Contains(need, s) {
			need = append(need, s)
		}
	}
	return need
}

// fetch downloads everything the plan needs AT THE SAME TIME: each version is inspected the moment it is finished, while
// the others keep downloading. A version that fails is set aside, and the next plan does without it.
func (w *improving) fetch(plan *planner.Combo, batch []string) error {
	c, key := w.c, w.key
	type dres struct {
		g   string
		cd  *Cand
		rl  *Real
		err error
		pnc any
	}
	results := make([]*dres, len(batch))
	for i, g := range batch {
		cd := findCand(w.cands, g)
		if cd == nil {
			return skipf("a version the plan needs is no longer in the list")
		}
		w.tries++
		c.Tell(key, "try", w.tries, short(cd.S.Title, 70), roundTo(cd.S.SizeGB, 1), givesText(plan, w.cands, g))
		results[i] = &dres{g: g, cd: cd}
	}
	var wg sync.WaitGroup
	for _, r := range results {
		wg.Add(1)
		go func(r *dres) {
			defer wg.Done()
			defer func() {
				if p := recover(); p != nil {
					r.pnc = p // a cancel is passed on to the file's own goroutine below
				}
			}()
			r.rl, r.err = c.downloadSource(key, w.item, r.cd, w.cur, func(pct float64, txt, phase string, eta *int, speed *float64) {
				c.dlPct(key, r.g, pct, txt, phase, eta, speed)
			})
		}(r)
	}
	wg.Wait()
	for _, r := range results {
		if r.pnc != nil {
			panic(r.pnc)
		}
	}
	var hard error
	for _, r := range results {
		g, cd, rl, derr := r.g, r.cd, r.rl, r.err
		if derr == nil {
			w.real[g] = rl
			w.realOrder = append(w.realOrder, g)
			w.inARow = 0
			var lb []string
			for _, t := range rl.MI.Audio {
				lb = append(lb, t.Label())
			}
			c.Tell(key, "got", or(strings.Join(lb, ", "), "-"))
			continue
		}
		sk, isSkip := derr.(*Skip)
		if !isSkip {
			hard = derr
			continue
		}
		if sk.Space {
			hard = sk // not this version's fault: the disk is full, try again later
			continue
		}
		if sk.Later {
			c.Warn(key, "'%s' is put off: %v", short(cd.S.Title, 60), sk)
			w.failed[g] = true // for this run only
			w.later++
			w.fails++
			continue
		}
		w.giveUpOn(plan, g, cd, sk.Msg)
		w.fails++
		if w.inARow++; w.inARow >= 15 { // a safety stop: something is wrong with the download client or the indexers
			return &Skip{Msg: fmt.Sprintf("%d downloads failed in a row: check SABnzbd / qBittorrent / your indexers", w.inARow), None: true}
		}
	}
	return hard
}

// giveUpOn sets a version aside for good: it could not be downloaded, or it is not what it said.
func (w *improving) giveUpOn(plan *planner.Combo, g string, cd *Cand, why string) {
	c, key := w.c, w.key
	c.Warn(key, "Skipping '%s' (it was to give: %s): %v", short(cd.S.Title, 60), givesText(plan, w.cands, g), why)
	c.Tell(key, "fail", short(why, 100))
	c.DB.AddAttempt(key, g, cd.S.Title, "failed", why)
	c.DB.AddHistory(key, "download_failed", fmt.Sprintf("%s: %s (this version is ignored from now on)", short(cd.S.Title, 80), why))
	c.DB.MarkRelease(key, g, "failed")
	w.failed[g] = true
	refused := strings.Contains(why, "unwanted extension") // the same files hold the same forbidden one: 46 GB twice, on 26 December 2026
	if refused || strings.Contains(why, "not found in SABnzbd") {
		// SABnzbd threw the job away (usually its duplicate detection): the same release offered by another
		// indexer would be thrown away too, so none of its copies is tried again for this file
		for _, o := range w.cands {
			if o.S.ID != g && !w.failed[o.S.ID] && (refused && sameFiles(o.S.Title, o.S.SizeGB, cd.S.Title, cd.S.SizeGB) || !refused && sameRelease(o.S.Title, cd.S.Title)) {
				c.DB.MarkRelease(key, o.S.ID, "failed")
				c.DB.AddAttempt(key, o.S.ID, o.S.Title, "failed", why)
				w.failed[o.S.ID] = true
			}
		}
	}
	c.rememberDlFail(key, plan, w.cands, g, why)
}

// keepOnlySound reduces the versions taken for their sound to that sound. Only now that the plan is final: until then, each
// of them could still have given the picture.
func (w *improving) keepOnlySound(plan *planner.Combo) {
	c, key := w.c, w.key
	for _, g := range w.realOrder {
		if g == plan.VideoSource || w.real[g] == nil {
			continue
		}
		if cd := findCand(w.cands, g); cd != nil {
			var need []int
			for _, d := range plan.Donors {
				if d.Source == g {
					need = append(need, d.Tracks...)
				}
			}
			w.real[g] = c.extractAudio(key, cd, w.real[g], w.P, w.orig, need)
		}
	}
}

// storePlan: everything is here. The plan is kept, then applied, or shown for an approval.
func (w *improving) storePlan(plan *planner.Combo, stored *StoredPlan) error {
	c, key := w.c, w.key
	sb, _ := json.Marshal(stored)
	ab, _ := json.Marshal(AvailableSummary(w.curSrc, plan, w.cands, w.seen()))
	c.DB.UpdateItem(key, F{"plan": string(sb), "progress": 100, "last_detail": Now(), "available": string(ab)})
	c.DB.AddHistory(key, "checked_detail", "a plan was prepared")
	c.Tell(key, "ready")
	if !config.Bool(w.cfg, "after.keep_unused_versions") {
		keep := map[string]bool{}
		for _, d := range stored.Downloads {
			keep[d.GUID] = true
		}
		c.PurgeCache(key, keep)
	}
	if config.Str(w.cfg, "mode") == "auto" {
		if c.Worker != nil { // the assembly has its own line of workers: this download slot is free for the next file
			c.Log(key, "Automatic mode: everything is downloaded, the assembly starts in its own line")
			c.Worker.Submit("finalize", key)
			return nil
		}
		c.Log(key, "Automatic mode: applying now")
		return c.Finalize(key)
	}
	c.DB.UpdateItem(key, F{"status": "awaiting_approval", "step": "Waiting for your approval"})
	c.Log(key, "Ready - waiting for your approval in the web page")
	return nil
}
