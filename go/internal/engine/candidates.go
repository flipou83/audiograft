//go:build cgo

package engine

import (
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/langs"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/penalties"
	"github.com/flipou83/audiograft/internal/planner"
	"github.com/flipou83/audiograft/internal/releases"
)

// From the search to the list the planner chooses from:
//   1. fetchReleases       ask the indexers (or reuse what they said a moment ago)
//   2. filter              leave out what cannot serve, whatever is inside
//   3. lookInside          read the start of the best ones, or download them, when the settings ask for it
//   4. findLanguage        a wanted language is missing: measure the versions that might have it
//   5. findSound           measure the versions that could sound better
//   6. sources             say what each version is worth, and why its picture is refused

// shortlist is the list of versions of one file, while it is being worked out.
type shortlist struct {
	c      *Ctx
	cfg    config.Map
	key    string
	item   Item
	cur    *media.Info // what the file holds (nil = not known)
	orig   string
	P      planner.Prefs
	need   []string // the wanted languages the file does not have
	pref   string   // the protocol that comes first
	scores map[string]int
	keep   []kept
}

type kept struct {
	r    Rel
	row  Release
	view releases.View
}

// CandidatesFor asks Radarr/Sonarr (or Prowlarr), stores everything in the release database and returns planner sources.
func (c *Ctx) CandidatesFor(key string, item Item, cur *media.Info, orig string, failed, real map[string]bool, P planner.Prefs, namesOnly bool) ([]*Cand, error) {
	l := &shortlist{c: c, cfg: c.Config(), key: key, item: item, cur: cur, orig: orig, P: P, need: NeededLanguages(P, cur, orig)}
	rels, err := l.fetchReleases()
	if err != nil {
		return nil, err
	}
	if err := l.filter(rels, func(guid string) bool { return failed[guid] || real[guid] }); err != nil {
		return nil, err
	}
	if !namesOnly {
		l.share()
	}
	l.sortByPromise()
	if !namesOnly {
		for _, step := range []func() error{l.lookInside, l.findLanguage, l.findSound} {
			if err := step(); err != nil {
				return nil, err
			}
		}
	}
	return l.sources(), nil
}

// fetchReleases asks the indexers, unless they answered a moment ago (the check of the names).
func (l *shortlist) fetchReleases() ([]Rel, error) {
	c, cfg, key, item := l.c, l.cfg, l.key, l.item
	var rels []Rel
	if r, ok := c.RelCache.Get(key); ok {
		rels = r // already searched a moment ago (name check)
	} else if UsesProwlarr(cfg) {
		c.Step(key, "Searching through Prowlarr", 0)
		c.takeStopped(key)
		rels = c.ProwlarrReleases(key, item)
		if e := c.takeStopped(key); e != nil {
			return nil, e
		}
		rels = c.WithLanguageTiers(key, item, rels, l.need, l.orig)
		if e := c.takeStopped(key); e != nil {
			if !slices.ContainsFunc(rels, func(r Rel) bool { return HasNeededLanguage(r, l.orig, l.need) }) {
				return nil, e // the language was not really looked for: this says nothing about the film
			}
		}
	} else {
		label := "Asking indexers through " + capital(item.App)
		c.Step(key, label, 0)
		rels = c.WithHeartbeat(key, label, func() []Rel {
			raw, err := c.Arr(item.App).Releases(item.Arr())
			if err != nil {
				c.Err(key, "%s did not answer the search: %v", capital(item.App), err)
				if c.ping(capital(item.App)) { // it is there, this one search failed: this file waits, the others go on
					c.searchStopped(key, skipf("%s: no answer for the search of this file (%s)", capital(item.App), short(err.Error(), 160)))
				} else {
					c.searchStopped(key, &Away{capital(item.App), short(err.Error(), 160)})
				}
				return nil
			}
			out := make([]Rel, len(raw))
			for i, m := range raw {
				out[i] = relFromArr(m)
			}
			return out
		}, 120)
		if e := c.takeStopped(key); e != nil {
			return nil, e
		}
	}
	c.RelCache.Set(key, rels)
	return rels, nil
}

// filter leaves out the versions that cannot serve, whatever is inside, and remembers all of them.
func (l *shortlist) filter(rels []Rel, skip func(guid string) bool) error {
	c, cfg, key, item := l.c, l.cfg, l.key, l.item
	a := c.Arr(item.App)
	order := c.protocols(item)
	if len(order) == 0 {
		return skipf("enable SABnzbd and/or qBittorrent in the settings first")
	}
	allowed := map[string]bool{}
	for _, p := range order {
		allowed[p] = true
	}
	l.pref = order[0]
	c.Log(key, "Download order: "+strings.Join(order, " > "))
	var minScore *int
	if config.Bool(cfg, "search.respect_profile_min_score") && item.ProfileID != 0 {
		v := a.MinFormatScore(item.ProfileID)
		minScore = &v
	}
	if FrankensteinScoring(cfg) {
		minScore = nil // a low-scoring version may still become a good file once its audio is replaced
	}
	c.Logf(key, "%d releases found by the indexers", len(rels))
	if v := config.At(cfg, "search.avoid_penalized_video"); v == nil || v == true {
		l.scores = c.formatScores(a, item.App, item.ProfileID)
	}
	for _, r := range rels {
		c.DB.SaveRelease(key, r)
	}
	rows := map[string]Release{}
	for _, r := range c.DB.ListReleases(key) {
		rows[r.Guid] = r
	}
	minSeeders := config.Int(cfg, "search.min_seeders")
	for _, r := range rels {
		g := r.GUID
		if r.Protocol == "torrent" && !allowed["torrent"] && c.TorrentsAway() && slices.Contains(UsableProtocols(cfg, a, item), "torrent") {
			c.lookAgainIn(key, 86400) // only because qBittorrent is away
		}
		if skip(g) || !allowed[r.Protocol] || (r.DownloadURL == "" && r.MagnetURL == "") {
			continue
		}
		if planner.IsFullDisc(r.Title) {
			continue // the folders of a disc, 60 GB and more: SABnzbd refuses them, or no single file holds the film
		}
		if c.IndexerBlocked(r) {
			c.lookAgainIn(key, 2*3600)
			continue // this indexer made SABnzbd wait a moment ago, or Prowlarr has put it aside: its versions would only sit in the queue
		}
		if r.Protocol == "usenet" && r.FullSeason {
			continue // an NZB cannot be limited to one episode
		}
		rej := strings.ToLower(strings.Join(r.Rejections, " "))
		if strings.Contains(rej, "blocklist") || strings.Contains(rej, "blacklist") {
			continue
		}
		if r.Protocol == "torrent" && r.Seeders < minSeeders {
			continue
		}
		donor := HasNeededLanguage(r, l.orig, l.need) // only its sound is wanted: its picture and score matter less
		if minScore != nil && r.CFScore < *minScore && !donor {
			continue
		}
		if !r.FullSeason {
			if ok, _ := planner.VideoOKForRelease(l.P, float64(r.Size)/GB); !ok {
				continue
			}
		}
		if config.At(cfg, "search.exclude_upscale") != false && penalties.LooksUpscaled(r.Title) {
			continue // no upscale at all, not even for its sound (switch off with search.exclude_upscale = false)
		}
		row := rows[g]
		view := viewOf(row)
		if view.Probed == 0 { // nothing was read in the file: the name is read again, its reading gets better with time
			view = releases.ParseTitle(r.Title, r.Languages, l.orig, r.CustomFormats)
			c.DB.SetReleaseInfo(key, g, view, -1)
		}
		if len(planner.BannedReasons(l.P.Video, vidOfGuess(view.Video))) > 0 && !donor {
			continue // uses something on your banned list (unless it is kept only for its language)
		}
		l.keep = append(l.keep, kept{r, row, view})
	}
	return nil
}

func (l *shortlist) twins() []twinRow {
	rows := make([]twinRow, len(l.keep))
	for i, k := range l.keep {
		rows[i] = twinRow{k.r.Title, float64(k.r.Size) / GB, k.row.Probed, k.view}
	}
	return rows
}

// share: what was measured in one copy of a release is known for all its copies; none of them is downloaded to be measured.
func (l *shortlist) share() {
	rows := l.twins()
	for _, i := range shareMeasurements(rows) {
		l.keep[i].view, l.keep[i].row.Probed = rows[i].view, 2
		l.c.DB.SetReleaseInfo(l.key, l.keep[i].r.GUID, rows[i].view, 2)
	}
}

// sortByPromise puts first the versions whose name promises the most.
func (l *shortlist) sortByPromise() {
	quick := func(k kept) float64 {
		_, sc, _ := planner.Score(l.P, l.orig, vidOfGuess(k.view.Video), k.view.Audio, false)
		return sc + float64(k.r.CFScore)/1000
	}
	sort.SliceStable(l.keep, func(i, j int) bool { return quick(l.keep[i]) > quick(l.keep[j]) })
}

// cacheFull: the space allowed for the versions kept on the drive is used up.
func (l *shortlist) cacheFull() bool {
	mx := config.Float(l.cfg, "download.cache_max_gb")
	if mx == 0 || l.c.CacheGB(l.key) < mx {
		return false
	}
	l.c.Warn(l.key, "Kept-versions limit reached (%v GB): not measuring more versions", mx)
	return true
}

// learn replaces what the name of version i said by what was found in its file.
func (l *shortlist) learn(i int, found releases.View, level int) {
	k := &l.keep[i]
	if level == 2 {
		if mm := releases.Mismatch(k.view, found); len(mm) > 0 {
			found.Mismatch = mm
			say := l.c.Warn
			if len(mm) == 1 && strings.HasPrefix(mm[0], "audio in the file but not") { // a name only tells the main track
				say = l.c.Logf
			}
			say(l.key, "  the name of '%s' does not match its content (%s): the real content is used", short(k.r.Title, 50), strings.Join(mm, "; "))
		}
	}
	l.c.DB.SetReleaseInfo(l.key, k.r.GUID, found, level)
	k.view = found
	if level == 2 {
		k.row.Probed = 2
		l.share()
	}
}

// unmeasured notes that version i could not be measured; true = the drive is full, no other one can be.
func (l *shortlist) unmeasured(i int, err error) bool {
	if AsNoSpace(err) {
		l.c.Warn(l.key, "The download drive is full: the other versions are judged by their names")
		return true
	}
	k := &l.keep[i]
	l.c.Warn(l.key, "  could not measure '%s': %v", short(k.r.Title, 50), err)
	k.row.Probed = 2       // not tried again in this search
	if !AsFetchWait(err) { // (its indexer only asked to wait: another search may measure it)
		l.c.DB.SetReleaseInfo(l.key, k.r.GUID, k.view, 2)
	}
	return false
}

func soundsOf(v releases.View) string {
	var out []string
	for _, t := range v.Audio {
		out = append(out, t.Lang+" "+t.Cls)
	}
	return strings.Join(out, ", ")
}

// lookInside reads the most promising versions (their first megabytes, or the whole file) instead of trusting their names.
func (l *shortlist) lookInside() error {
	c, cfg, key := l.c, l.cfg, l.key
	mode := config.Str(cfg, "search.probe_mode")
	if mode == "" || mode == "none" {
		return nil
	}
	full := mode == "full"
	limit, level, verb := config.Int(cfg, "search.probe_top_n"), 1, "Looking inside"
	if full {
		limit, level, verb = config.Int(cfg, "search.full_scan_max"), 2, "Measuring"
	}
	done := 0
	for i := range l.keep {
		if done >= limit {
			break
		}
		k := l.keep[i]
		// the start of a file is read from torrents; whole files from Usenet only (a torrent can take days)
		if k.row.Probed >= level || full != (k.r.Protocol == "usenet") {
			continue
		}
		if full && l.cacheFull() {
			break
		}
		c.Step(key, fmt.Sprintf("%s version %d/%d", verb, done+1, limit), 0)
		var nv releases.View
		var err error
		if full {
			nv, err = c.measure(key, l.item, k.row)
		} else {
			nv, err = c.ProbeRelease(key, l.item, k.row, l.cur.Duration)
		}
		if AsAway(err) {
			return err
		}
		if err != nil {
			c.Warn(key, "  could not analyse '%s': %v", short(k.r.Title, 50), err)
			c.DB.SetReleaseInfo(key, k.r.GUID, k.view, level)
			if AsNoSpace(err) {
				c.Warn(key, "The download drive is full: the remaining versions are judged by their names")
				break
			}
			done++
			continue
		}
		l.learn(i, nv, level)
		kb := "?"
		if nv.Video.Kbps != nil {
			kb = fmt.Sprint(*nv.Video.Kbps)
		}
		c.Logf(key, "  %s: %s %s %s %s kb/s, %s", short(k.r.Title, 70), nv.Video.Codec, nv.Video.Res, nv.Video.HDR, kb, soundsOf(nv))
		done++
	}
	return nil
}

// findLanguage: a wanted language is missing and no version is known to have it. The versions that might carry it (the name
// says so, "MULTI", or nothing is known of their sound) are measured for real, one after the other, until the language is
// found; there is no small limit, because finding the missing language matters more than a few downloads.
func (l *shortlist) findLanguage() error {
	c, cfg, key := l.c, l.cfg, l.key
	vp := config.Str(cfg, "search.verify_protocol")
	usenet := (vp == "usenet" || vp == "") && config.Bool(cfg, "sabnzbd.enabled") && config.Str(cfg, "sabnzbd.url") != "" && config.Str(cfg, "sabnzbd.api_key") != ""
	if len(l.need) == 0 || !usenet || config.At(cfg, "search.curious_language") == false {
		return nil
	}
	have := map[string]bool{}
	for _, k := range l.keep {
		if k.row.Probed >= 2 && k.view.Probed >= 2 {
			for _, t := range k.view.Audio {
				have[langs.Norm(t.Lang)] = true
			}
		}
	}
	missing := func() []string {
		var m []string
		for _, n := range l.need {
			if !have[n] {
				m = append(m, n)
			}
		}
		return m
	}
	var order []int
	for i := range l.keep {
		if l.keep[i].r.Protocol == "usenet" && l.keep[i].row.Probed < 2 && curiosityClass(l.keep[i].r, l.keep[i].view, l.orig, l.need) >= 0 {
			order = append(order, i)
		}
	}
	sort.SliceStable(order, func(a, b int) bool {
		x, y := l.keep[order[a]], l.keep[order[b]]
		if cx, cy := curiosityClass(x.r, x.view, l.orig, l.need), curiosityClass(y.r, y.view, l.orig, l.need); cx != cy {
			return cx < cy
		}
		return x.r.Size < y.r.Size
	})
	if len(missing()) > 0 && len(order) > 0 {
		c.Logf(key, "The language %s is missing: %d versions might have it, they will be measured one by one until it is found", strings.Join(missing(), ", "), len(order))
	}
	tried := map[int]int{}
	for n, i := range order {
		if len(missing()) == 0 || n >= curiosityMax {
			break
		}
		class := curiosityClass(l.keep[i].r, l.keep[i].view, l.orig, l.need)
		if tried[class]++; tried[class] > curiosityPer[class] {
			continue
		}
		if l.cacheFull() {
			break
		}
		r, row := l.keep[i].r, l.keep[i].row
		if row.Probed >= 2 {
			continue
		}
		c.Step(key, fmt.Sprintf("Looking for the missing language: measuring version %d/%d", n+1, len(order)), 0)
		nv, err := c.measure(key, l.item, row)
		if AsAway(err) {
			return err
		}
		if err != nil {
			if l.unmeasured(i, err) {
				break
			}
			continue
		}
		l.learn(i, nv, 2)
		for _, t := range nv.Audio {
			have[langs.Norm(t.Lang)] = true
		}
		c.Logf(key, "  %s really has: %s", short(r.Title, 70), soundsOf(nv))
	}
	return nil
}

// findSound measures one by one the versions that could bring something better, until the top of the list is there.
func (l *shortlist) findSound() error {
	c, key := l.c, l.key
	if l.cur == nil || !huntEnabled(l.cfg) {
		return nil
	}
	versions := func() []huntVersion {
		vs := make([]huntVersion, len(l.keep))
		for i, k := range l.keep {
			vs[i] = huntVersion{k.r, k.view.Audio, measuredLevel(k.row.Probed, k.view)}
		}
		return vs
	}
	useless := 0
	for n := 1; n <= huntMax && useless < huntUseless; n++ {
		vs := versions()
		order := huntOrder(l.cur.Audio, vs, l.P, l.orig) // again after each one: what was found changes what is missing
		if len(order) == 0 {
			break
		}
		if l.cacheFull() {
			break
		}
		i := order[0]
		r, row := l.keep[i].r, l.keep[i].row
		c.Step(key, huntNote(n), 0)
		known, t0 := knownSound(l.cur.Audio, vs), time.Now()
		nv, err := c.measure(key, l.item, row)
		if AsAway(err) {
			return err
		}
		c.DB.AddTiming("dl:measure", time.Since(t0).Seconds())
		if err != nil {
			if l.unmeasured(i, err) {
				break
			}
			continue
		}
		l.learn(i, nv, 2)
		if useless++; taughtSomething(known, nv.Audio, wantedLanguages(l.P, l.orig)) {
			useless = 0
		}
		c.Logf(key, "  %s really has: %s", short(r.Title, 70), soundsOf(nv))
	}
	return nil
}

// sources says what each version is worth to the planner. EVERY version found is judged: no cut-off.
func (l *shortlist) sources() []*Cand {
	c, key := l.c, l.key
	var out []*Cand
	var refused []string
	stays := onePerMeasuredRelease(l.twins())
	// "only add the sound and the languages": the picture is replaced only when it is damaged, or when you ask for it
	ownPicture := config.Bool(l.cfg, "preferences.video.keep_mine") && !c.Damaged(l.item) && c.replaceAsked(l.item) == ""
	known, cuts := l.cur != nil && !l.cur.Approx, 0
	for n, k := range l.keep { // EVERY version found is judged: no cut-off (copies of a measured one count once)
		if !stays[n] {
			continue
		}
		r, view := k.r, k.view
		if known && !r.FullSeason && wrongLength(l.cur.Duration, view.Length) {
			cuts++
			continue
		}
		v := vidOfGuess(view.Video)
		score := float64(r.CFScore)
		ps := penaltySettings(l.cfg)
		prel := penalties.Release{Title: r.Title, CustomFormats: r.CustomFormats, Score: &score}
		blocked := penalties.VideoBlockReasons(ps, prel, view, l.scores)
		if ownPicture {
			blocked = append(blocked, "you keep the picture you have")
		}
		dvPending := penalties.DVFallbackPending(ps, prel, l.scores)
		hdrPending := penalties.HDRPending(ps, prel, view)
		if len(blocked) > 0 {
			refused = append(refused, fmt.Sprintf("%s: %s", short(r.Title, 70), strings.Join(blocked, "; ")))
		}
		cache := view.Cache
		if cache != nil {
			if _, err := os.Stat(cache.Path); err != nil { // someone deleted it: it is only measured, not on disk
				cache = nil
			}
		}
		pen := 0.3
		if r.Protocol == l.pref {
			pen = 0
		}
		cf := r.CFScore
		if measuredLevel(k.row.Probed, view) < reallyRead && oldCopy(r.Title) {
			view.Audio = []media.AudioTrack{}
		}
		src := &planner.Source{ID: r.GUID, Kind: "release", Title: r.Title, Video: v, Tracks: announcedVFQ(r.Title, k.row.Probed, view.Audio), SizeGB: float64(r.Size) / GB,
			Penalty: pen, Here: cache != nil, VideoBlocked: blocked, CFScore: &cf, DVUnverified: dvPending, HDRUnverified: hdrPending,
			Perhaps: view.Multi && measuredLevel(k.row.Probed, view) < reallyRead}
		if l.cur != nil && !r.FullSeason {
			if e := estimateKbps(r.Size, l.cur.Duration, view.Audio); e != nil {
				src.EstKBPS = *e
			}
		}
		out = append(out, &Cand{S: src, Raw: r, Cache: cache, Cached: cache != nil})
	}
	if cuts > 0 {
		c.Logf(key, "%d versions are another cut than your file (their length was read before): left out", cuts)
	}
	if len(refused) > 0 {
		c.Logf(key, "%d versions refused as VIDEO (their sound can still be used): penalised by your profile or a fake 4K", len(refused))
		for _, t := range refused[:min(8, len(refused))] {
			c.Log(key, "  "+t)
		}
	}
	return out
}
