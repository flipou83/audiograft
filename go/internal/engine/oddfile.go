//go:build cgo

package engine

import (
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/langs"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/mux"
	"github.com/flipou83/audiograft/internal/planner"
)

// The odd one is your file. Everything is compared with the file of the library; when that file has a scene, a logo or a
// reel that runs unlike all the versions there are, every one of them is refused, for ever ("Taare Zameen Par": seven
// versions with the same 268 ms). When versions of different groups agree with each other, the film is replaced WHOLE: the
// picture and every sound come from versions in step with one another, and nothing of the old file is mixed in.
//
// It needs proof, and any doubt leaves the file alone:
//   - the same edition: the names and Radarr say the same thing, or nothing, about it, and the year is the right one;
//   - a second version, from another group, of the same length and in step with the first all along;
//   - everything that is heard and seen in your file is found in the new one, in the same order (see jumps.go);
//   - the languages, the Québec voices and the subtitles that your file has are there.

const (
	sameLength  = 2.0 // seconds between two versions of the same edition
	witnessGB   = 20  // a version downloaded only to be compared is not heavier than this
	witnessMax  = 3   // ... and there are not more of them for one film
	oddProofs   = 3   // versions examined for one film
	onlyYours   = 2.0 // seconds of picture that may exist in your file only
	oddMoments  = 16  // moments whose pictures are compared
	steadyDelay = 0.3 // subtitles moved by one delay are never farther than this from their place
)

// WholeFilm is the proof kept with the plan.
type WholeFilm struct {
	Why       string    `json:"why"`
	Witness   string    `json:"witness"`
	Stretches []Stretch `json:"stretches"` // where each part of the old file is in the new one
}

// steady: one delay suits the whole film.
func (p *WholeFilm) steady() bool {
	lo, hi := math.Inf(1), math.Inf(-1)
	for _, s := range p.Stretches {
		lo, hi = math.Min(lo, s.Off), math.Max(hi, s.Off)
	}
	return hi-lo <= steadyDelay
}

// oddFile is where the work stands on this for one film.
type oddFile struct {
	aside  bool // the file of the library no longer takes part: the versions are compared with each other
	proofs map[string]*WholeFilm
	seen   map[string]bool // versions already examined
	other  map[string]bool // versions of another length than the ones that agree
	length float64         // of the versions that agree
	missed int             // versions that were to replace the file whole and could not
	fetch  int
	mine   []int16 // the sound of the library file
}

func (o *oddFile) unlike(id string) bool { return o.aside && o.other[id] }

func (o *oddFile) whole(id string) *WholeFilm {
	if !o.aside {
		return nil
	}
	return o.proofs[id]
}

// reOdd: refused because it does not run like your file. (Not the 4 % of European television: another speed is no accident.)
var reOdd = regexp.MustCompile(reCut.String() + `|the sound matches at|could not align the sound`)

// otherLength: one of these versions does not last like those that agree with each other: it is of no use.
func (w *improving) otherLength(need []string) (some bool) {
	if !w.odd.aside {
		return false
	}
	for _, r := range w.c.DB.ListReleases(w.key) {
		if l := viewOf(r).Length; l > 0 && math.Abs(l-w.odd.length) > sameLength {
			some = some || slices.Contains(need, r.Guid)
			w.odd.other[r.Guid] = true
		}
	}
	return some
}

func (c *Ctx) oddFiles(item Item) bool {
	return item.App == "radarr" && config.At(c.Config(), "checks.odd_file") != false
}

// anotherChance: the versions refused because they do not run like this very file are looked at once more, now that the
// file itself may be the odd one.
func (c *Ctx) anotherChance(item Item) {
	if !c.oddFiles(item) {
		return
	}
	key, id, done := "odd:"+item.Key, careID(item.Size, item.MTime), ""
	if c.DB.KVGet(key, &done) && done == id {
		return
	}
	c.DB.KVSet(key, id)
	n := 0
	for _, a := range c.DB.q("SELECT guid,reason FROM attempts WHERE item_key=? AND result='failed'", item.Key) {
		if reOdd.MatchString(a.Str(1)) {
			_ = c.DB.x("DELETE FROM attempts WHERE item_key=? AND guid=?", item.Key, a.Str(0))
			c.DB.MarkRelease(item.Key, a.Str(0), "seen")
			n++
		}
	}
	if n > 0 {
		c.Logf(item.Key, "%d versions refused because they do not run like your file get another chance: your file may be the odd one", n)
	}
}

// keepYours goes back to the usual way: the library file is the yardstick again.
func (w *improving) keepYours(why string) {
	w.c.Logf(w.key, "Your file is not replaced whole: %s", why)
	w.odd.aside, w.odd.fetch = false, witnessMax
	for g := range w.real {
		w.odd.seen[g] = true
	}
}

// oneOut looks at a plan whose versions are all here. true: the plan must be made again (your file is the odd one, or a
// version was set aside).
func (w *improving) oneOut(plan *planner.Combo) (again bool, err error) {
	c := w.c
	if !c.oddFiles(w.item) || w.cur.Approx || c.Damaged(w.item) {
		return false, nil
	}
	if w.odd.seen == nil {
		w.odd.seen, w.odd.proofs, w.odd.other = map[string]bool{}, map[string]*WholeFilm{}, map[string]bool{}
	}
	if w.odd.aside {
		if lost := w.languageLost(plan); lost != "" {
			w.keepYours("the new file would have no sound in this language: " + lost)
			return true, nil
		}
		g := plan.VideoSource
		if w.odd.proofs[g] != nil {
			return false, nil
		}
		p, why, err := w.prove(plan, g)
		if err != nil {
			return false, err
		}
		if p == nil {
			w.c.Logf(w.key, "'%s' cannot replace your file whole: %s", nameOf(g, w.cands), why)
			w.odd.other[g] = true // the others are still there
			if w.odd.missed++; w.odd.missed == oddProofs {
				w.keepYours(why)
			}
		}
		return true, nil
	}
	for _, g := range w.unlikeYours(plan) {
		if w.odd.seen[g] || len(w.odd.seen) >= oddProofs {
			continue
		}
		w.odd.seen[g] = true
		p, why, err := w.prove(plan, g)
		if err != nil {
			return false, err
		}
		if p == nil {
			c.Logf(w.key, "'%s' does not run like your file, and your file is not the odd one for certain: %s", nameOf(g, w.cands), why)
			continue
		}
		w.odd.aside, w.odd.length = true, w.real[g].MI.Duration
		c.Logf(w.key, "%s", p.Why)
		w.otherLength(nil)
		return true, nil
	}
	return false, nil
}

// unlikeYours lists the versions of a plan that are about to be refused because they do not run like the library file.
func (w *improving) unlikeYours(plan *planner.Combo) (out []string) {
	c := w.c
	if g := plan.VideoSource; g != "existing" {
		if rl := w.real[g]; rl != nil && reOdd.MatchString(c.sameFilm(w.cur, w.path, rl.MI, rl.Path, w.orig, false)) {
			out = append(out, g)
		}
		return out
	}
	for _, d := range plan.Donors {
		rl := w.real[d.Source]
		if rl == nil || rl.MI.Video == nil {
			continue // only its sound was kept: it cannot replace the film
		}
		a, b := pickRef(w.cur.Audio, rl.MI.Audio, w.orig)
		if a != nil && b != nil {
			r := c.sameSound(soundOf{w.path, a.Ordinal, w.cur.Duration}, soundOf{rl.Path, b.Ordinal, rl.MI.Duration}, nil)
			if !r.OK && reOdd.MatchString(r.Reason) {
				out = append(out, d.Source)
			}
		}
	}
	return out
}

// languageLost: a wished language that the file has and that the plan has not, or its Québec voices.
func (w *improving) languageLost(plan *planner.Combo) string {
	has := map[string]bool{}
	for _, a := range plan.FinalAudio {
		has[langs.Norm(a.Lang)] = true
	}
	want := append(wantedLanguages(w.P, w.orig), langs.Norm(w.orig), "fra")
	for i := range w.cur.Audio {
		t := &w.cur.Audio[i]
		if l := langs.Norm(t.Lang); !planner.Extra(t) && slices.Contains(want, l) && !has[l] {
			return l
		}
	}
	return ""
}

// prove examines whether version g can take the place of the whole film. nil = no, and why.
func (w *improving) prove(plan *planner.Combo, g string) (*WholeFilm, string, error) {
	c, rl, cd := w.c, w.real[g], findCand(w.cands, g)
	if rl == nil || cd == nil || rl.MI.Video == nil {
		return nil, "it is not here", nil
	}
	c.Step(w.key, "Your file runs unlike this version: which one is the odd one?", 0)
	year, minutes, edition, err := c.Arr("radarr").Known(w.item.Arr())
	if err != nil {
		return nil, "", awayOr("Radarr", err)
	}
	own := strings.TrimSuffix(filepath.Base(w.path), filepath.Ext(w.path))
	if a, b := cutWords(own+" "+edition, w.item.Title), cutWords(cd.S.Title, w.item.Title); a != b {
		return nil, fmt.Sprintf("not the same edition (yours: %s; this one: %s)", or(a, "the usual one"), or(b, "the usual one")), nil
	}
	if year == 0 || !strings.Contains(cd.S.Title, strconv.Itoa(year)) {
		return nil, "its name does not say the year of the film", nil
	}
	if d := math.Abs(rl.MI.Duration - float64(minutes)*60); minutes == 0 || d > math.Max(180, 2.4*float64(minutes)) {
		return nil, fmt.Sprintf("it does not last what Radarr announces (%.0f min instead of %d)", rl.MI.Duration/60, minutes), nil
	}
	if _, why := pictureEnd(rl.MI, rl.Path); why != "" {
		return nil, why, nil
	}
	if why := w.subtitlesLost(rl); why != "" {
		return nil, why, nil
	}
	p, why := w.mapped(rl)
	if p == nil {
		return nil, why, nil
	}
	if !p.steady() {
		if why := w.movedSubtitlesLost(rl); why != "" {
			return nil, why, nil
		}
	}
	witness, why, err := w.witness(plan, g)
	if witness == "" || err != nil {
		return nil, why, err
	}
	p.Witness = witness
	p.Why = fmt.Sprintf("Your file is the odd one: '%s' and '%s' run exactly alike, your file does not (%s). The whole film is replaced, picture and sound",
		short(cd.S.Title, 60), short(nameOf(witness, w.cands), 60), jumpMap{Stretches: p.Stretches}.jumps())
	w.odd.proofs[g] = p
	return p, "", nil
}

var reCutWords = regexp.MustCompile(`\b(extended|uncut|unrated|uncensored|censored|theatrical|redux|criterion|imax|open matte|alternat\w*|fan ?edit|despecialized|assembly|roadshow|international|workprint|rogue|longer|restored|` +
	`director s?|directors|final cut|ultimate|special|collector s?|collectors|producer s?|anniversary|black and chrome|noir|dc|ee|version|edition|cut|part \d+|vol \d+|cd ?\d)\b`)

// cutWords are the words of a name that say which edition of the film it is, without those of the title itself.
func cutWords(name, title string) string {
	plain := func(s string) string {
		return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return strings.ContainsRune(" ._'’-{}[]():,", r) }), " ")
	}
	n := strings.Replace(plain(name), plain(title), "", 1)
	l := reCutWords.FindAllString(n, -1)
	l = slices.DeleteFunc(l, func(x string) bool { return x == "theatrical" || x == "edition" || x == "cut" || x == "version" }) // these alone say nothing more
	sort.Strings(l)
	return strings.Join(slices.Compact(l), " ")
}

// missingSubsIn: the subtitles of your file that the other one does not have, in the languages that are read.
func (w *improving) missingSubsIn(rl *Real) []mux.Sub {
	have, e1 := mux.Subtitles(w.path)
	other, e2 := mux.Subtitles(rl.Path)
	if e1 != nil || e2 != nil {
		return []mux.Sub{{Lang: "?"}}
	}
	return missingSubs(have, other, subtitleLanguages(w.c.Config()))
}

// subtitlesLost: subtitles that nothing could carry over (another file format, unreadable).
func (w *improving) subtitlesLost(rl *Real) string {
	if m := w.missingSubsIn(rl); len(m) > 0 && m[0].Lang == "?" {
		return "the subtitles of the two files could not be compared"
	}
	return ""
}

// movedSubtitlesLost: subtitles stored in your file go into the new one with one delay. When the delay changes along the
// film, they would be out of step: the new file must have its own.
func (w *improving) movedSubtitlesLost(rl *Real) string {
	if m := w.missingSubsIn(rl); len(m) > 0 {
		return fmt.Sprintf("it does not have the subtitles that are in your file (%s)", m[0].Lang)
	}
	return ""
}

// mapped finds each part of your film in the new one: its sound all along, then its pictures.
func (w *improving) mapped(rl *Real) (*WholeFilm, string) {
	a, b := pickRef(w.cur.Audio, rl.MI.Audio, w.orig)
	if a == nil || b == nil || a.Lang != b.Lang {
		return nil, "no sound in the same language to compare"
	}
	if w.odd.mine == nil {
		s, err := wholeSound(w.path, a.Ordinal)
		if err != nil {
			return nil, err.Error()
		}
		w.odd.mine = s
	}
	its, err := wholeSound(rl.Path, b.Ordinal)
	if err != nil {
		return nil, err.Error()
	}
	m, why := findJumps(w.odd.mine, its, func(p float64) {
		w.c.Step(w.key, "Your file runs unlike this version: which one is the odd one?", p)
	})
	if why != "" {
		return nil, why
	}
	st := m.Stretches
	end := math.Min(w.cur.Duration, rl.MI.Duration-st[len(st)-1].Off)
	type gap struct{ from, to float64 } // what only your file has
	gaps := []gap{{0, -st[0].Off}, {end, w.cur.Duration}}
	for i := 1; i < len(st); i++ {
		gaps = append(gaps, gap{st[i-1].To, st[i].From})
	}
	for _, x := range gaps {
		if x.to-x.from <= onlyYours || x.to <= 60 { // (the logo of a distributor opens the film)
			continue
		}
		if n := len(thumbs(w.path, x.from, x.to-x.from, "2")); float64(n)/2 > onlyYours {
			return nil, fmt.Sprintf("your file has %.0f s of picture more at %s", x.to-x.from, clockOf(x.from))
		}
	}
	if t := w.otherScene(rl.Path, m); t > 0 {
		return nil, "your file has another scene at " + clockOf(t)
	}
	if same, seen := picturesAlong(w.path, rl.Path, w.cur.Duration, st); seen < oddMoments/2 || same*10 < seen*8 {
		return nil, fmt.Sprintf("the pictures are not the same (%d of %d alike)", same, seen)
	}
	return &WholeFilm{Stretches: st}, ""
}

// pictureArea is the part of the picture without its black bars, as a filter of ffmpeg ("" = all of it).
func pictureArea(path string, dur float64) string {
	const bw, bh = 96, 96
	most := make([]byte, bw*bh)
	for i := 1; i <= 6; i++ {
		out, _ := exec.Command(media.Exe("ffmpeg"), "-v", "error", "-nostdin", "-ss", strconv.FormatFloat(dur*float64(i)/7, 'f', 2, 64), "-i", path, "-map", "0:v:0", "-frames:v", "1",
			"-vf", fmt.Sprintf("scale=%d:%d:flags=area,format=gray", bw, bh), "-f", "rawvideo", "-").Output()
		for k := 0; k < min(len(out), len(most)); k++ {
			most[k] = max(most[k], out[k])
		}
	}
	x0, y0, x1, y1 := bw, bh, 0, 0
	for y := 0; y < bh; y++ {
		for x := 0; x < bw; x++ {
			if most[y*bw+x] > 30 {
				x0, y0, x1, y1 = min(x0, x), min(y0, y), max(x1, x+1), max(y1, y+1)
			}
		}
	}
	if x1-x0 < bw/2 || y1-y0 < bh/2 || (x1-x0 > bw-3 && y1-y0 > bh-3) {
		return ""
	}
	return fmt.Sprintf("crop=iw*%d/%d:ih*%d/%d:iw*%d/%d:ih*%d/%d,", x1-x0, bw, y1-y0, bh, x0, bw, y0, bh)
}

// picturesAlong compares moments spread over your film with the same moments of the other version.
func picturesAlong(yours, other string, dur float64, st []Stretch) (same, seen int) {
	at := make([]float64, oddMoments)
	for i := range at {
		at[i] = dur * (0.04 + 0.92*float64(i)/(oddMoments-1))
	}
	differ, seen := picturesAt(yours, other, dur, st, at)
	return seen - len(differ), seen
}

// otherScene looks at the places whose sound was not recognised: another mix, or another scene? The first place of a scene
// that is another one (two such places at least), or 0.
func (w *improving) otherScene(other string, m jumpMap) float64 {
	const most = 60
	at := m.Lost
	if len(at) > most {
		at = nil
		for i := 0; i < most; i++ {
			at = append(at, m.Lost[i*len(m.Lost)/most])
		}
	}
	at = slices.Clone(at)
	for i := range at {
		at[i] += jumpWin / 2
	}
	if differ, _ := picturesAt(w.path, other, w.cur.Duration, m.Stretches, at); len(differ) >= 2 {
		return differ[0]
	}
	return 0
}

// picturesAt compares the pictures of both versions at these moments of your film: those that differ, and how many could
// be compared.
func picturesAt(yours, other string, dur float64, st []Stretch, at []float64) (differ []float64, seen int) {
	if len(at) == 0 {
		return nil, 0
	}
	ca, cb := pictureArea(yours, dur), pictureArea(other, dur)
	for _, t := range at {
		k := slices.IndexFunc(st, func(s Stretch) bool { return t >= s.From && t < s.To-0.5 })
		if k < 0 {
			continue
		}
		one := thumbsOf(yours, ca, t, 0.5, "4")
		if len(one) == 0 {
			continue
		}
		seen++
		best := 0.0
		for _, m := range thumbsOf(other, cb, t+st[k].Off-0.6, 1.4, "12") {
			s := 0.0
			for k := range m {
				s += m[k] * one[0][k]
			}
			best = max(best, s)
		}
		if best < alike {
			differ = append(differ, t)
		}
	}
	return differ, seen
}

// witness finds a version of another group that runs exactly like version g; when none is here yet, a light one is fetched.
func (w *improving) witness(plan *planner.Combo, g string) (string, string, error) {
	c, rl, cd := w.c, w.real[g], findCand(w.cands, g)
	group := func(title string) string { _, x := splitGroup(planner.PlainTitle(title)); return strings.ToLower(x) }
	mine := group(cd.S.Title)
	if mine == "" {
		return "", "its name does not say who made it", nil
	}
	ref, _ := pickRef(rl.MI.Audio, rl.MI.Audio, w.orig)
	agree := func(id string, x *Real) bool {
		if math.Abs(x.MI.Duration-rl.MI.Duration) > sameLength {
			return false
		}
		a, b := pickRef(rl.MI.Audio, x.MI.Audio, w.orig)
		return ref != nil && a != nil && b != nil && a.Lang == b.Lang &&
			c.sameSound(soundOf{rl.Path, a.Ordinal, rl.MI.Duration}, soundOf{x.Path, b.Ordinal, x.MI.Duration}, nil).OK
	}
	length := func() map[string]float64 {
		l := map[string]float64{}
		for _, r := range c.DB.ListReleases(w.key) {
			l[r.Guid] = viewOf(r).Length
		}
		return l
	}
	known := length()
	// as many groups on your side: your file is another edition of the film, not the odd one
	if with, without := map[string]bool{mine: true}, map[string]bool{}; math.Abs(w.cur.Duration-rl.MI.Duration) > sameLength {
		for _, r := range c.DB.ListReleases(w.key) {
			l, x := known[r.Guid], group(r.Title)
			if l > 0 && x != "" && math.Abs(l-rl.MI.Duration) <= sameLength {
				with[x] = true
			} else if l > 0 && x != "" && math.Abs(l-w.cur.Duration) <= sameLength {
				without[x] = true
			}
		}
		if len(without) >= len(with) {
			return "", "other versions last the same as your file: two editions of the film exist", nil
		}
	}
	other := func(title string) bool {
		return group(title) != "" && group(title) != mine && cutWords(title, w.item.Title) == cutWords(cd.S.Title, w.item.Title)
	}
	for _, id := range w.realOrder {
		if x := w.real[id]; id != g && x != nil && findCand(w.cands, id) != nil && other(nameOf(id, w.cands)) && agree(id, x) {
			return id, "", nil
		}
	}
	var l []*Cand
	for _, x := range w.cands {
		if n := known[x.S.ID]; x.S.ID != g && w.real[x.S.ID] == nil && other(x.S.Title) && (x.Raw.Protocol == "usenet" || x.Cached) && x.S.SizeGB <= witnessGB && !x.Raw.FullSeason &&
			(n == 0 || math.Abs(n-rl.MI.Duration) <= sameLength) {
			l = append(l, x)
		}
	}
	sort.SliceStable(l, func(i, j int) bool { // those whose length is known to be the same come first, then the lightest
		if a, b := known[l[i].S.ID] > 0, known[l[j].S.ID] > 0; a != b {
			return a
		}
		return l[i].S.SizeGB < l[j].S.SizeGB
	})
	for _, x := range l {
		if w.odd.fetch >= witnessMax {
			break
		}
		id := x.S.ID
		if c.lookBefore(w.key, w.item, w.cands, []string{id}, w.looked, w.failed, w.cur.Duration); w.failed[id] {
			continue
		}
		if n := length()[id]; n > 0 && math.Abs(n-rl.MI.Duration) > sameLength {
			continue // its start says that it is another length: not downloaded
		}
		w.odd.fetch++
		c.Logf(w.key, "Is your file the odd one? '%s' is fetched to be compared with '%s'", short(x.S.Title, 60), short(cd.S.Title, 60))
		got, err := c.downloadSource(w.key, w.item, x, w.cur, nil)
		if sk, ok := err.(*Skip); ok && !sk.Space {
			if sk.Later {
				w.failed[id] = true
			} else {
				w.giveUpOn(plan, id, x, sk.Msg)
			}
			continue
		}
		if err != nil {
			return "", "", err
		}
		w.real[id] = got
		w.realOrder = append(w.realOrder, id)
		if agree(id, got) {
			return id, "", nil
		}
	}
	return "", "no version of another group runs exactly like it", nil
}

var reStamp = regexp.MustCompile(`(\d{1,2}):(\d{2}):(\d{2})([.,])(\d{2,3})`)

// moveSubtitles gives the subtitles beside the film (.srt, .vtt, .ass) the times of the new one.
func (c *Ctx) moveSubtitles(key, film string, st []Stretch) {
	dir, stem := filepath.Dir(film), strings.TrimSuffix(filepath.Base(film), filepath.Ext(film))
	ents, _ := os.ReadDir(dir)
	n := 0
	for _, e := range ents {
		rest, ok := strings.CutPrefix(e.Name(), stem+".")
		x := strings.ToLower(filepath.Ext(rest))
		if x == "" {
			x = "." + strings.ToLower(rest)
		}
		if !ok || e.IsDir() || x != ".srt" && x != ".vtt" && x != ".ass" && x != ".ssa" {
			continue
		}
		p := filepath.Join(dir, e.Name())
		b, err := os.ReadFile(p)
		fi, e2 := os.Stat(p)
		if err != nil || e2 != nil || len(b) > 20<<20 {
			continue
		}
		part := p + ".audiograft-part"
		err = os.WriteFile(part, []byte(retimed(string(b), st)), fi.Mode())
		if err == nil {
			err = os.Rename(part, p)
		}
		if err != nil {
			removeQuiet(part)
			c.Warn(key, "The times of the subtitles '%s' could not be changed: %v", e.Name(), err)
			continue
		}
		n++
	}
	if n > 0 {
		c.Logf(key, "%d subtitle files beside the film were put in step with the new one", n)
	}
}

// retimed moves every time written in a subtitle file.
func retimed(s string, st []Stretch) string {
	return reStamp.ReplaceAllStringFunc(s, func(x string) string {
		m := reStamp.FindStringSubmatch(x)
		v := func(i int) float64 { f, _ := strconv.ParseFloat(m[i], 64); return f }
		t := v(1)*3600 + v(2)*60 + v(3) + v(5)/math.Pow(10, float64(len(m[5])))
		off := st[len(st)-1].Off
		for _, s := range st {
			if t < s.To {
				off = s.Off
				break
			}
		}
		one := math.Pow(10, float64(len(m[5])))
		k := int64(math.Max(0, math.Round((t+off)*one)))
		u := int64(one)
		return fmt.Sprintf("%0*d:%02d:%02d%s%0*d", len(m[1]), k/u/3600, k/u/60%60, k/u%60, m[4], len(m[5]), k%u)
	})
}
