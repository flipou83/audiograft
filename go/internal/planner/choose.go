package planner

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/flipou83/audiograft/internal/media"
)

// How a version is chosen, step by step:
//   1. newChooser    what the file has, what is wished for
//   2. refuses       can this version give the picture?
//   3. lenders       which other versions may lend it their sound (none, one or two of them)
//   4. gather        the sound tracks the new file would have
//   5. judge         is that file complete, and what is it worth?
//   6. asRadarr      the score Radarr or Sonarr would give it
//   7. best          the best of them, if it is worth the change

// chooser holds what stays the same while every version is tried as the picture.
type chooser struct {
	p        Prefs
	orig     string // the original language of the film
	current  *Source
	sources  []*Source // the file itself first, then the versions
	byID     map[string]*Source
	o        Options
	in       *info
	strict   bool    // the required wishes really are required (the file itself meets them)
	curEd    string  // the cut of the film the file holds
	curScore float64 // what the file is worth today
	disc     map[*Source]bool
	order    []Wish          // the wishes, most important first, then what the file has and must keep
	keeps    []Wish          // what the file has and must keep
	curSat   []Wish          // the wishes the file already meets
	pool     map[string]bool // with many versions: the only ones worth borrowing sound from (nil = all)
	rm       map[string]bool // sound formats to remove
	rml      map[string]bool // languages to remove
	quebec   quebec
	curVFQ   bool // the file has the Québec voices, and can lend them
	heavy    bool // the picture of the file goes over your share of the Remux: a lighter one takes its place
	thin     bool // the picture of the file is too far under the Remux
}

// mix is the sound of a possible new file: tracks of the version giving the picture, and tracks borrowed from others.
type mix struct {
	donors  []*Source
	tracks  []Pair
	dropped []int           // tracks of the version giving the picture that are left out
	used    map[string]bool // the versions that lend something
	vfq     bool            // the Québec voices are there: the other French ones are left out
}

func plan(p Prefs, orig string, current *Source, candidates []*Source, o Options, in *info) (*Combo, string) {
	ch := newChooser(p, orig, current, candidates, o, in)
	var found []*Combo
	for _, V := range ch.sources {
		if V == current && (o.CurrentBad || o.CurrentAside) {
			continue
		}
		if why := ch.refuses(V); why != "" {
			in.vreason[V.ID] = why
			continue
		}
		remove := ch.languagesToRemove(V)
		for _, donors := range ch.lenders(V) {
			m := ch.gather(V, donors)
			if !ch.tidy(V, m, remove) {
				continue
			}
			ch.betterFrench(V, m)
			if c := ch.judge(V, m); c != nil {
				found = append(found, c)
			}
		}
	}
	found, why := ch.sameCut(found)
	if why != "" {
		return nil, why
	}
	curTotal := ch.curScore
	if ch.scoring() {
		if found, curTotal, why = ch.asRadarr(found); why != "" {
			return nil, why
		}
	}
	return ch.best(found, curTotal)
}

// scoring: the scores of Radarr/Sonarr count.
func (ch *chooser) scoring() bool { return ch.o.Scorer != nil && ch.o.ArrWeight != 0 }

// note says why a version was not taken; the first reason stays.
func (ch *chooser) note(V *Source, why string) {
	if _, has := ch.in.vreason[V.ID]; !has {
		ch.in.vreason[V.ID] = why
	}
}

func meets(tracks []media.AudioTrack, r Wish, orig string) bool {
	for _, t := range tracks {
		if media.Satisfies(t, r.req(), orig) {
			return true
		}
	}
	return false
}

// really is meets without the commentaries and the audio descriptions: they are not the film's sound in that language.
func really(tracks []media.AudioTrack, r Wish, orig string) bool {
	for i := range tracks {
		if !extra(&tracks[i]) && media.Satisfies(tracks[i], r.req(), orig) {
			return true
		}
	}
	return false
}

func newChooser(p Prefs, orig string, current *Source, candidates []*Source, o Options, in *info) *chooser {
	strict := p.Fallback == "keep_current" || p.Fallback == ""
	all := append([]*Source{current}, candidates...)
	for _, s := range all {
		if s.Video.Edition == "" {
			s.Video.Edition = media.EditionOf(s.Title)
		}
	}
	curEd := current.Video.Edition
	disc := make(map[*Source]bool, len(all)) // read once: the same question comes back for every combination
	for _, s := range all {
		disc[s] = IsUntouchedDisc(s.Title, s.Video)
	}
	reqs := Wishes(p)
	reqs = append(reqs, plainWishes(p, orig)...)
	_, curScore, _ := Score(p, orig, current.Video, current.Tracks, false)
	curScore += lossyPoints(p, orig, current.Tracks) + languagePoints(p, orig, current.Tracks)
	if strict {
		if ok, _, _ := Score(p, orig, current.Video, current.Tracks, true); !ok {
			strict = false
		}
	}
	keeps := ImplicitKeeps(p, orig, current)
	allReqs := append(append([]Wish(nil), reqs...), keeps...)
	var curSat []Wish
	for _, r := range allReqs {
		if meets(current.Tracks, r, orig) {
			curSat = append(curSat, r)
		}
	}
	byID := map[string]*Source{}
	for _, s := range all {
		byID[s.ID] = s
	}
	order := append([]Wish(nil), reqs...)
	sort.SliceStable(order, func(i, j int) bool { return -weightOr(order[i].Level, 5) < -weightOr(order[j].Level, 5) })
	order = append(order, keeps...)
	var pool map[string]bool
	if len(all) > PoolAbove {
		pool = DonorPool(all, current, order, orig)
		addLossy(pool, all, order, orig)
		if p.Audio.PreferVFQ {
			addVFQ(pool, all)
		}
	}
	rm := map[string]bool{}
	for _, c := range p.Audio.RemoveCodecs {
		rm[c] = true
	}
	rml := map[string]bool{}
	for _, c := range p.Audio.RemoveLanguages {
		rml[c] = true
	}
	quebec := newQuebec(p)
	curVFQ := quebec.in(current.Tracks) && (!o.CurrentBad || o.SoundOK)
	ch := &chooser{p: p, orig: orig, current: current, sources: all, byID: byID, o: o, in: in, strict: strict, curEd: curEd, curScore: curScore,
		disc: disc, order: order, keeps: keeps, curSat: curSat, pool: pool, rm: rm, rml: rml, quebec: quebec, curVFQ: curVFQ}
	if limit := ch.limit(current.Video); limit > 0 && yes(p.Video.RemuxCap.Mine) && !o.CurrentBad && !o.CurrentAside && float64(current.Video.KBPS) > 1.02*limit {
		ch.heavy, in.heavy = true, float64(current.Video.KBPS)/limit*CapPercent(p.Video.RemuxCap, current.Video)
	}
	if w := ch.worth(current.Video, float64(current.Video.KBPS)); w > 0 && w < 1 && yes(p.Video.RemuxCap.Mine) && !o.CurrentBad && !o.CurrentAside && !disc[current] {
		ch.thin, in.thin = true, ch.share(current.Video, float64(current.Video.KBPS))
	}
	return ch
}

// limit is the video bit rate allowed for this kind of picture, in kb/s (0 = no Remux to compare with, or no limit).
func (ch *chooser) limit(v Vid) float64 {
	return float64(ch.o.VideoCaps[v.Res]) * CapPercent(ch.p.Video.RemuxCap, v) / 100
}

// share is the bit rate of a picture in % of the Remux of its resolution (0 = not known).
func (ch *chooser) share(v Vid, rate float64) float64 {
	if ref := float64(ch.o.VideoCaps[v.Res]); ref > 0 {
		return rate / ref * 100
	}
	return 0
}

// worth is the share against the least that its codec needs: under 1 it is too low, and two codecs can be compared.
func (ch *chooser) worth(v Vid, rate float64) float64 {
	if least := LeastShare(ch.p.Video.RemuxCap, v); least > 0 {
		return ch.share(v, rate) / least
	}
	return 0
}

// tooThin: a picture poorer than yours and too far under the Remux (real case: Black Panther, Dolby Vision at 18 Mbps, was
// about to give its place to Dolby Vision with HDR10+ at 4 Mbps). It gives the least that is asked for, in kb/s (0 = it is
// fine).
func (ch *chooser) tooThin(V *Source) float64 {
	cur, rate := ch.current.Video, V.rate()
	w := ch.worth(V.Video, rate)
	if w == 0 || w >= 1 || ch.o.CurrentBad {
		return 0
	}
	if mine := ch.worth(cur, float64(cur.KBPS)); mine > 0 && w >= mine || mine == 0 && cur.KBPS > 0 && rate >= float64(cur.KBPS) {
		return 0
	}
	return rate / w
}

// thickens: this version takes the place of a picture that is too far under the Remux: it is not, and it is clearly
// richer. The kind of HDR may be a lesser one (never without the Dolby Vision or the HDR, see losesHDR), not the codec nor
// the resolution.
func (ch *chooser) thickens(V *Source) bool {
	if !ch.thin || V == ch.current || worseCodec(ch.p, V.Video, ch.current.Video) || resRank[V.Video.Res] < resRank[ch.current.Video.Res] {
		return false
	}
	w := ch.worth(V.Video, V.rate())
	return w >= 1 && w >= 1.25*ch.worth(ch.current.Video, float64(ch.current.Video.KBPS))
}

// repairs: this version brings the picture back between the two shares of the Remux.
func (ch *chooser) repairs(V *Source) bool { return ch.lightens(V) || ch.thickens(V) }

// lightens: this version, whose bit rate is known to be under the limit, takes the place of a picture that is over it.
func (ch *chooser) lightens(V *Source) bool {
	return ch.heavy && V != ch.current && ch.limit(V.Video) > 0 && max(V.Video.KBPS, V.EstKBPS) > 0
}

// languagesToRemove: those of the settings, and the ones nobody asked for, whoever holds them.
func (ch *chooser) languagesToRemove(V *Source) map[string]bool {
	unwanted := UnwantedLanguages(ch.p, ch.orig, V.Tracks)
	if len(unwanted) == 0 {
		return ch.rml
	}
	all := map[string]bool{}
	for l := range ch.rml {
		all[l] = true
	}
	for _, l := range unwanted {
		all[l] = true
	}
	return all
}

// refuses says why a version cannot give the picture ("" = it can). The file itself always can.
func (ch *chooser) refuses(V *Source) string {
	p, o, current := ch.p, ch.o, ch.current
	if V == current {
		return ""
	}
	if o.CurrentBad {
		if resRank[V.Video.Res] < badFloor(p, current.Video.Res) {
			return "too low a resolution to replace the damaged file"
		}
	} else if losesHDR(current.Video, V) {
		return "would lose the HDR or the Dolby Vision of your file"
	} else if !noDowngrade(ch.floor(V), current.Video, V.Video) {
		return "would downgrade your video (codec, resolution or HDR below what you have)"
	}
	if !o.CurrentBad && !ch.lightens(V) && lowerBitrate(p, current, V, ch.o.VideoCaps[V.Video.Res] == 0) {
		return "would downgrade your video (same codec and resolution, but a clearly lower bit rate)"
	}
	if least := ch.tooThin(V); least > 0 {
		return fmt.Sprintf("video bit rate too low (%s Mb/s; at least %s Mb/s, your share of the Remux)", f1(V.rate()/1000), f1(least/1000))
	}
	if limit := ch.limit(V.Video); limit > 0 {
		rate, allowed := V.Video.KBPS, limit
		if rate == 0 { // not measured yet: the estimate gets some room, the real file is checked after the download
			rate, allowed = V.EstKBPS, limit*1.15
		}
		if float64(rate) > allowed {
			return fmt.Sprintf("video bit rate over your limit (%s Mb/s, limit %s Mb/s of video)", f1(float64(rate)/1000), f1(limit/1000))
		}
	}
	if why := refused4K(p, V); why != "" {
		return why
	}
	// Dolby Vision profile 7 (disc format) is never taken as a picture: TVs cannot read it. Its audio still can be.
	if V.Video.DVProfile == 7 && !p.Video.AllowDV7 {
		return "video refused: Dolby Vision profile 7, which TVs cannot read (its audio can still be used)"
	}
	if len(V.VideoBlocked) > 0 {
		return "video refused: " + trunc(strings.Join(V.VideoBlocked, "; "), 170)
	}
	return ""
}

// floor is what a new picture may not be below: for a picture that is too heavy, "Remux before encode" does not count; for one
// that is too thin, nor does the kind of HDR.
func (ch *chooser) floor(V *Source) Prefs {
	p := ch.p
	if ch.heavy {
		p.Video.FormatOrder = nil
	}
	if ch.thickens(V) {
		p.Video.FormatOrder, p.Video.HDROrder = nil, nil
	}
	return p
}

// lenders lists the versions that may lend sound to V: none, each of them, and each pair of them (same cut of the film only).
func (ch *chooser) lenders(V *Source) [][]*Source {
	var others []*Source
	for _, s := range ch.sources {
		if s != V && !(s == ch.current && (ch.o.CurrentAside || ch.o.CurrentBad && !ch.o.SoundOK)) && s.Video.Edition == V.Video.Edition && (ch.pool == nil || ch.pool[s.ID]) {
			if s == ch.current { // the file's own tracks are handled by ApplyCodecPolicy
				others = append(others, s)
			} else {
				others = append(others, withoutNever(s))
			}
		}
	}
	donorSets := [][]*Source{nil}
	for _, a := range others {
		donorSets = append(donorSets, []*Source{a})
	}
	for i := 0; i < len(others); i++ {
		for j := i + 1; j < len(others); j++ {
			donorSets = append(donorSets, []*Source{others[i], others[j]})
		}
	}
	return donorSets
}

// gather puts together the sound of a possible new file: the tracks of V, then what the wishes lack, taken from the donors.
func (ch *chooser) gather(V *Source, donors []*Source) *mix {
	orig, current := ch.orig, ch.current
	var final []Pair
	var dropped []int
	// one of these versions has the Québec voices: the other French ones are left out
	mine := V != current && !ch.o.CurrentAside && ch.curVFQ && ch.curEd == V.Video.Edition // your file can always lend its own
	vfq := (len(donors) > 0 || V != current) && (mine || ch.quebec.among(V, donors))
	if vfq {
		donors = ch.quebec.only(donors)
	}
	for i := range V.Tracks {
		if vfq && otherFrenchVoice(&V.Tracks[i]) {
			dropped = append(dropped, V.Tracks[i].Ordinal)
			continue
		}
		final = append(final, Pair{V, &V.Tracks[i]})
	}
	used := map[string]bool{}
	if fr := (Wish{"fra", "any", ""}); vfq && !ch.quebec.in(V.Tracks) {
		from := donors
		if mine {
			from = append([]*Source{ch.quebec.view(current)}, donors...)
		}
		if d, t := pickFor(fr, from, orig); t != nil {
			final = append(final, Pair{d, t})
			used[d.ID] = true
		}
	}
	for _, r := range ch.order {
		have := false
		for _, pr := range final {
			if !extra(pr.T) && media.Satisfies(*pr.T, r.req(), orig) {
				have = true
				break
			}
		}
		if have {
			continue
		}
		if d, t := pickFor(r, donors, orig); t != nil {
			final = append(final, Pair{d, t})
			used[d.ID] = true
		}
	}
	if ch.scoring() {
		final = betterPerLanguage(final, donors, used)
	}
	final, more, _ := WidestPerLanguage(final, donors)
	for u := range more {
		used[u] = true
	}
	if yes(ch.p.Audio.Everywhere) {
		var cores map[string]bool
		final, cores = AddMissingCores(final, donors)
		for u := range cores {
			used[u] = true
		}
	}
	return &mix{donors: donors, tracks: final, dropped: dropped, used: used, vfq: vfq}
}

// betterPerLanguage adds, for each language, the best track of the donors when it beats the one already there.
func betterPerLanguage(final []Pair, donors []*Source, used map[string]bool) []Pair {
	langSet := map[string]bool{}
	for _, pr := range final {
		if pr.T.Lang != "und" {
			langSet[pr.T.Lang] = true
		}
	}
	var langs []string
	for l := range langSet {
		langs = append(langs, l)
	}
	sort.Strings(langs)
	for _, lg := range langs {
		have := 0
		first := true
		for _, pr := range final {
			if pr.T.Lang == lg {
				if r := ClassRank[pr.T.Cls]; first || r > have {
					have, first = r, false
				}
			}
		}
		var pd *Source
		var pt *media.AudioTrack
		var pk [2]int
		for _, d := range donors {
			for i := range d.Tracks {
				t := &d.Tracks[i]
				k := [2]int{ClassRank[t.Cls], t.Bitrate}
				if t.Lang == lg && k[0] > have && (pt == nil || k[0] > pk[0] || (k[0] == pk[0] && k[1] > pk[1])) {
					pd, pt, pk = d, t, k
				}
			}
		}
		if pt != nil {
			final = append(final, Pair{pd, pt})
			used[pd.ID] = true
		}
	}
	return final
}

// tidy takes out what is not wanted or not needed any more. False: the donors lend nothing in the end, the mix is useless.
func (ch *chooser) tidy(V *Source, m *mix, remove map[string]bool) bool {
	p, o, current, rm := ch.p, ch.o, ch.current, ch.rm
	donors, final, dropped, used, vfq := m.donors, m.tracks, m.dropped, m.used, m.vfq
	final = DropUnwantedLanguages(p, ch.orig, current, final)
	if len(donors) > 0 || V != current { // a file is tidied only when it changes anyway
		var gone []int
		final, gone = ApplyCodecPolicy(final, V)
		dropped = append(dropped, gone...)
		var more map[string]bool
		lender := current
		if o.CurrentAside || o.CurrentBad && !o.SoundOK { // the damaged file, or the one that runs unlike the others, lends nothing
			lender = nil
		} else if vfq && V == current { // its tracks are already in the list
			lender = nil
		} else if vfq {
			lender = ch.quebec.view(current)
		}
		if yes(p.Audio.KeepLight) {
			final, more, gone = KeepBestLossy(final, donors, lender, V, rm)
			dropped = append(dropped, gone...)
		}
		still := map[string]bool{} // a version that no longer lends any track is not needed
		for _, pr := range final {
			still[pr.Src.ID] = true
		}
		for u := range more {
			used[u] = true
		}
		for u := range used {
			if !still[u] {
				delete(used, u)
			}
		}
	}
	if len(donors) > 0 && len(used) == 0 {
		return false
	}
	var droppedL int
	if len(rm) > 0 {
		var keep []Pair
		for _, pr := range final {
			t := pr.T
			othersSame := false
			for _, x := range final {
				if x.T != t && x.T.Lang == t.Lang && !rm[x.T.Cls] && !rm[x.T.Codec] {
					othersSame = true
				}
			}
			if pr.Src == V && (rm[t.Cls] || rm[t.Codec]) && othersSame {
				dropped = append(dropped, t.Ordinal)
			} else {
				keep = append(keep, pr)
			}
		}
		final = keep
	}
	if len(remove) > 0 {
		keepOrig := p.keepOriginal()
		var keep []Pair
		for _, pr := range final {
			protected := keepOrig && pr.T.Lang == ch.orig
			if pr.Src == V && remove[pr.T.Lang] && !protected && len(final)-droppedL > 1 {
				dropped = append(dropped, pr.T.Ordinal)
				droppedL++
			} else {
				keep = append(keep, pr)
			}
		}
		final = keep
	}
	{
		var gone []int
		final, gone = DropSupersededTracks(p, final, V)
		dropped = append(dropped, gone...)
	}
	m.tracks, m.dropped = final, dropped
	return true
}

// judge says whether the file V would become is complete and small enough, and what it is worth (nil = refused, the reason is noted).
func (ch *chooser) judge(V *Source, m *mix) *Combo {
	p, orig, o, current := ch.p, ch.orig, ch.o, ch.current
	final, dropped, donors, used := m.tracks, m.dropped, m.donors, m.used
	tracks := make([]media.AudioTrack, len(final))
	for i, pr := range final {
		tracks[i] = *pr.T
	}
	est := EstSizeGB(V, final, current.Duration)
	if o.NoRemux && V != current && ch.disc[V] {
		ch.note(V, "is an untouched Remux video (you want a compressed one)")
		return nil
	}
	var capGB *float64
	if ref, ok := o.SizeCaps[V.Video.Res]; ok {
		c := ref * CapPercent(p.Video.RemuxCap, V.Video) / 100
		capGB = &c
	}
	own := V == current // your own video is kept: added sound may pass the cap
	if capGB != nil && est > *capGB && !own && (len(donors) > 0 || len(dropped) > 0 || V != current) {
		ch.note(V, fmt.Sprintf("too big for your size cap (%s GB > %s GB)", f1(est), f1(*capGB)))
		return nil
	}
	valid, sc, why := Score(p, orig, V.Video, tracks, ch.strict)
	if !valid {
		ch.note(V, "does not meet your required criteria: "+trunc(strings.Join(why, "; "), 120))
		return nil
	}
	if lg, bad := LosesUniversal(current, final); bad && yes(p.Audio.Everywhere) {
		ch.note(V, "would leave the "+lg+" sound with only DTS or TrueHD (no Dolby track that every player reads)")
		return nil
	}
	isVFQ := ch.quebec.in(tracks)
	if !V.Perhaps && !speaks(tracks, o.MustSpeak, o.OneIsEnough) { // ("MULTI": it is read before anything is downloaded)
		ch.note(V, "would not hold the language that is asked for")
		return nil
	}
	if !ch.keepsWhatItHas(V, tracks, isVFQ) {
		ch.note(V, "would lose something your file already has")
		return nil
	}
	ids := map[string]bool{V.ID: true}
	for u := range used {
		ids[u] = true
	}
	delete(ids, current.ID)
	var idl []string
	for i := range ids {
		idl = append(idl, i)
	}
	sort.Strings(idl)
	sc += lossyPoints(p, orig, tracks) + languagePoints(p, orig, tracks)
	toFetch := 0.0
	for _, i := range idl {
		sc -= DownloadPenalty + ch.byID[i].Penalty
		if !ch.byID[i].Here {
			toFetch += ch.byID[i].SizeGB
		}
	}
	ch.in.okV[V.ID] = true
	ch.in.nFound++
	edOrder := p.Video.EditionOrder
	c := &Combo{VideoSource: V.ID, ScoreNew: round2(sc), ScoreCur: round2(ch.curScore), Edition: V.Video.Edition,
		BaseTitle: V.Title, FELBaked: V.Video.FELBaked, EstSizeGB: roundHalf1(est), Downloads: len(idl), v: V, tracks: final, toFetch: toFetch,
		switchEd: V.Video.Edition != ch.curEd,
		pref:     len(edOrder) > 0 && Rank(edOrder, V.Video.Edition) < Rank(edOrder, ch.curEd),
		isKeep:   V == current, vfq: isVFQ}
	if capGB != nil {
		v := roundHalf1(*capGB)
		c.SizeCapGB = &v
	}
	for _, pr := range final {
		c.FinalAudio = append(c.FinalAudio, FinalAudio{pr.T.Cls, pr.T.Channels, pr.T.Bitrate, pr.T.Lang})
	}
	c.Donors = []Donor{}
	for _, s := range ch.sources {
		if used[s.ID] && s != V {
			d := Donor{Source: s.ID, Tracks: []int{}}
			for _, pr := range final {
				if pr.Src.ID == s.ID && pr.Src != V {
					d.Tracks = append(d.Tracks, pr.T.Ordinal)
				}
			}
			c.Donors = append(c.Donors, d)
		}
	}
	if len(p.Audio.Languages) > 0 {
		c.Order = []OrderItem{}
		for _, pr := range ch.quebec.first(OrderTracks(p, orig, final)) {
			c.Order = append(c.Order, OrderItem{pr.Src.ID, pr.T.Ordinal})
		}
	}
	c.Drop = append([]int{}, dropped...)
	c.KeepBase = []int{}
	for _, pr := range final {
		if pr.Src == V {
			c.KeepBase = append(c.KeepBase, pr.T.Ordinal)
		}
	}
	return c
}

// speaks says whether the languages asked for are there (one of them, or all).
func speaks(tracks []media.AudioTrack, must []string, one bool) bool {
	n := 0
	for _, l := range must {
		if slices.ContainsFunc(tracks, func(t media.AudioTrack) bool { return t.Lang == l && !extra(&t) }) {
			n++
		}
	}
	return n == len(must) || one && n > 0
}

// keepsWhatItHas: nothing the file has today is lost (a wish it meets, a language, channels in lossless, the Québec voices).
func (ch *chooser) keepsWhatItHas(V *Source, tracks []media.AudioTrack, isVFQ bool) bool {
	o, current := ch.o, ch.current
	if ch.curVFQ && !isVFQ {
		ch.note(V, "would lose the Québec French voices (VFQ) of your file")
		return false
	}
	curTracks := current.Tracks
	if isVFQ { // the Québec voices take the place of the other French ones, whatever their quality
		curTracks = ch.quebec.view(current).Tracks
	}
	for _, r := range ch.curSat {
		if isVFQ && !meets(curTracks, r, ch.orig) { // only the French track that leaves gave it
			continue
		}
		if !o.CurrentBad && (!meets(tracks, r, ch.orig) || really(current.Tracks, r, ch.orig) && !really(tracks, r, ch.orig)) {
			return false
		}
	}
	if o.CurrentBad { // a damaged file is replaced, but not at the price of a language
		for _, r := range ch.keeps {
			if really(current.Tracks, r, ch.orig) && !really(tracks, r, ch.orig) {
				ch.in.vreason[V.ID] = "would lose a language of the damaged file"
				return false
			}
		}
	}
	// fewer channels in lossless is a loss too (7.1 must not become 5.1)
	if !o.CurrentBad && V.Video.Edition == ch.curEd && narrower(curTracks, tracks) {
		return false
	}
	return true
}

// sameCut leaves out the other cuts of the film, unless they are wished for or Radarr/Sonarr decides.
func (ch *chooser) sameCut(found []*Combo) ([]*Combo, string) {
	if len(found) == 0 {
		w := "no combination satisfies your required criteria"
		if len(ch.o.SizeCaps) > 0 {
			w += " and stays under your Remux size cap"
		}
		return nil, w
	}
	var f2 []*Combo
	for _, f := range found {
		if !f.switchEd || f.pref || ch.scoring() {
			f2 = append(f2, f)
		}
	}
	if len(f2) == 0 {
		return nil, "no combination of the same cut of the film satisfies your criteria"
	}
	return f2, ""
}

// asRadarr adds the score Radarr or Sonarr would give, and leaves out what they would refuse. Also returned: what the file is worth today.
func (ch *chooser) asRadarr(found []*Combo) ([]*Combo, float64, string) {
	o, current := ch.o, ch.current
	curArr, _ := o.Scorer(current, current.Tracks)
	ch.in.curArr = curArr
	poolC, curTotal := append([]*Combo(nil), found...), ch.curScore
	scores := ch.askScores(poolC)
	for _, f := range poolC {
		f.hasArr = true
		f.ArrScoreCur = curArr
		f.ArrScore = scores[soundKey(f)]
		text := trunc(f.BaseTitle, 60)
		if len(f.Donors) > 0 {
			text += fmt.Sprintf(" + sound from %d other version(s)", len(f.Donors))
		}
		ch.in.pool = append(ch.in.pool, poolEntry{v: f.v.ID, arr: f.ArrScore, menu: f.ScoreNew, keep: f.isKeep, text: text})
	}
	if curArr != nil {
		curTotal += o.ArrWeight * float64(*curArr) / 100
		for _, f := range poolC {
			if f.ArrScore != nil {
				f.ScoreNew = round2(f.ScoreNew + o.ArrWeight*float64(*f.ArrScore)/100)
			}
		}
	}
	var np []*Combo
	for _, f := range poolC {
		if !f.switchEd || f.pref || (f.ArrScore != nil && curArr != nil && *f.ArrScore > *curArr) {
			np = append(np, f)
		}
	}
	poolC = np
	if len(poolC) == 0 {
		return nil, 0, "another cut of the film would not be rated higher than your current one"
	}
	if o.NoLower && curArr != nil && !o.CurrentBad {
		var ok []*Combo
		for _, f := range poolC {
			if f.ArrScore == nil || *f.ArrScore >= *curArr || (f.v == current && len(f.Donors) > 0) || ch.repairs(f.v) && yes(ch.p.Video.RemuxCap.AnyScore) { // (your choice: between the two shares of the Remux, whatever the score)
				ok = append(ok, f)
			}
		}
		if len(ok) == 0 {
			return nil, 0, fmt.Sprintf("every combination would be rated lower than your current file (%d) by Radarr/Sonarr", *curArr)
		}
		poolC = ok
	}
	if o.MinScore != nil {
		var ok []*Combo
		for _, f := range poolC {
			if f.ArrScore == nil || *f.ArrScore >= *o.MinScore {
				ok = append(ok, f)
			}
		}
		if len(ok) == 0 {
			return nil, 0, fmt.Sprintf("no combination would reach the minimum score of your Radarr/Sonarr profile (%d)", *o.MinScore)
		}
		poolC = ok
	}
	return poolC, curTotal, ""
}

// soundKey names a combination by its picture and its tracks: two that share it get the same score.
func soundKey(f *Combo) string {
	var sb strings.Builder
	sb.WriteString(f.v.ID + "|")
	for _, pr := range f.tracks {
		fmt.Fprintf(&sb, "%s,%d,%d;", pr.T.Cls, pr.T.Channels, pr.T.Bitrate)
	}
	return sb.String()
}

// askScores asks for the score of each combination once, eight at a time.
func (ch *chooser) askScores(all []*Combo) map[string]*int {
	todo := map[string]*Combo{}
	var keys []string
	for _, f := range all {
		k := soundKey(f)
		if _, ok := todo[k]; !ok {
			todo[k] = f
			keys = append(keys, k)
		}
	}
	memo := map[string]*int{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for _, k := range keys {
		wg.Add(1)
		sem <- struct{}{}
		go func(k string, f *Combo) {
			defer wg.Done()
			defer func() { <-sem }()
			ts := make([]media.AudioTrack, len(f.tracks))
			for i, pr := range f.tracks {
				ts[i] = *pr.T
			}
			r, _ := ch.o.Scorer(f.v, ts)
			mu.Lock()
			memo[k] = r
			mu.Unlock()
		}(k, todo[k])
	}
	wg.Wait()
	return memo
}

// best picks the best combination, and says "no" when it is not clearly better than the file.
func (ch *chooser) best(all []*Combo, curTotal float64) (*Combo, string) {
	p, o, current := ch.p, ch.o, ch.current
	best := all[0]
	for _, f := range all[1:] {
		if ch.beats(f, best) {
			best = f
		}
	}
	// taking out the languages you did not ask for is worth doing on its own, with the same score
	unwanted := len(UnwantedLanguages(p, ch.orig, current.Tracks)) > 0
	cleanup := func(f *Combo) bool { return unwanted && f.isKeep && len(f.Donors) == 0 && len(f.Drop) > 0 }
	// video first: a clearly better video is worth taking whatever happens to the score of the sound
	better := p.Video.VideoFirst && best.v != current && compareSources(p, best.v, current) > 0
	// so are the Québec voices instead of other French ones
	better = better || best.vfq && !ch.curVFQ
	// and a picture that comes back between the two shares of the Remux
	better = better || ch.repairs(best.v)
	if best.ScoreNew < curTotal+MinGain && !cleanup(best) && !better && !o.CurrentBad {
		i := slices.IndexFunc(all, cleanup)
		if i < 0 {
			return nil, fmt.Sprintf("no improvement (best possible %s vs current %s)", pyRepr(best.ScoreNew), pyRepr(round2(curTotal)))
		}
		best = all[i] // what is online is not worth it, the cleaning is
	}
	best.ScoreCur, best.Lighter = round2(curTotal), ch.repairs(best.v) && yes(p.Video.RemuxCap.AnyScore)
	nd := []Donor{}
	for _, d := range best.Donors {
		if len(d.Tracks) > 0 {
			nd = append(nd, d)
		}
	}
	best.Donors = nd
	return best, "ok"
}

// beats compares two combinations. The same result with less to download wins; then the picture when it comes first in
// the settings; then the Québec voices; then the score; then the size of the download.
func (ch *chooser) beats(f, best *Combo) bool {
	if ch.o.Lightest && f.vfq == best.vfq && f.v == best.v && math.Abs(f.ScoreNew-best.ScoreNew) < 0.25 && sameSound(f.tracks, best.tracks) {
		return f.toFetch < 0.95*best.toFetch
	}
	if a, b := ch.repairs(f.v), ch.repairs(best.v); a && best.v == ch.current || b && f.v == ch.current {
		return a
	}
	if ch.p.Video.VideoFirst {
		if c := compareSources(ch.p, f.v, best.v); c != 0 {
			return c > 0
		}
	}
	if f.vfq != best.vfq {
		return f.vfq
	}
	if ch.o.Lightest && f.ScoreNew == best.ScoreNew && f.toFetch != best.toFetch && dvRank(f.v.Video) == dvRank(best.v.Video) {
		return f.toFetch < best.toFetch // the order of the answers of the indexers decides nothing
	}
	if ch.p.Video.VideoFirst || f.ScoreNew != best.ScoreNew {
		return f.ScoreNew > best.ScoreNew
	}
	return !IsUntouchedDisc(best.v.Title, best.v.Video) && dvRank(f.v.Video) > dvRank(best.v.Video)
}
