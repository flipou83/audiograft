//go:build cgo

package engine

import (
	"cmp"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/langs"
	"github.com/flipou83/audiograft/internal/media"
)

// The chapters of a film. The version with the best picture often has none, or only "Chapter 1, Chapter 2": the marks and
// their titles are then taken from any other version of the same film that was read, even only its start (it holds them).

// chapterSet is what one version says.
type chapterSet struct {
	From   string          `json:"from"`
	Length float64         `json:"length"` // of that version, seconds (0 = not known)
	List   []media.Chapter `json:"list"`
	// where its marks fall in the file they are for, when the two were compared by their sound
	known bool
	delay float64
	scale float64
}

// chapterNote is what is remembered for one film.
type chapterNote struct {
	Sets  []chapterSet `json:"sets,omitempty"`
	Asked []string     `json:"asked,omitempty"` // versions already read for their chapters
	File  string       `json:"file,omitempty"`  // the file that was last looked at...
	State string       `json:"state,omitempty"` // ...titled | plain (marks without titles) | none
	At    float64      `json:"at,omitempty"`
}

func (c *Ctx) chapterNote(key string) (n chapterNote) {
	c.DB.KVGet("chapters:"+key, &n)
	return n
}

// noteChapters keeps what a version says of the chapters: a few with titles, and one without.
func (c *Ctx) noteChapters(key, from, guid string, length float64, list []media.Chapter) {
	if key == "" {
		return
	}
	c.chapterMu.Lock()
	defer c.chapterMu.Unlock()
	n := c.chapterNote(key)
	if guid != "" && !slices.Contains(n.Asked, guid) {
		n.Asked = append(n.Asked, guid)
		if len(n.Asked) > 60 {
			n.Asked = n.Asked[1:]
		}
	}
	good := media.Titled(list)
	same := func(s chapterSet) bool {
		return s.From == from || (math.Abs(s.Length-length) < 1 && slices.Equal(s.List, list))
	}
	room := 0
	for _, s := range n.Sets {
		if media.Titled(s.List) == good {
			room++
		}
	}
	if len(list) >= 3 && len(list) <= 200 && !slices.ContainsFunc(n.Sets, same) && (good && room < 6 || !good && room < 2) {
		n.Sets = append(n.Sets, chapterSet{From: from, Length: length, List: list})
	}
	c.DB.KVSet("chapters:"+key, n)
}

// small words of each language: the one whose words come back the most is the language of the titles.
var wordsOf = map[string]map[string]bool{
	"eng": words(strings.Fields("the of and a an to in on for with is at my you your it from his her he she we i'm it's what who")),
	"fra": words(strings.Fields("le la les l d un une des du de et au aux dans sur avec pour est en se ce ne pas qui que chez vers sans à")),
	"deu": words(strings.Fields("der die das und ein eine im am von zu mit auf den dem ist des für nicht ich")),
	"spa": words(strings.Fields("el la los las un una del de y por con al para es en sin que")),
	"ita": words(strings.Fields("il lo la gli i di del della dello dei e un una per con nel al a che")),
	"por": words(strings.Fields("o a os as um uma do da dos das de e em no na com por para que")),
	"nld": words(strings.Fields("de het een van en in op met voor is naar niet te")),
	"pol": words(strings.Fields("i w z na do się nie o po za")),
}

var ownLetters = map[string]string{"fra": "êèàçùœ", "deu": "ß", "spa": "ñ¿¡", "por": "ãõ", "pol": "ąęłńśźż"}

func words(l []string) map[string]bool {
	m := map[string]bool{}
	for _, w := range l {
		m[w] = true
	}
	return m
}

// titlesLanguage tells the language of the titles: the one with the most small words of its own ("" = no idea).
func titlesLanguage(l []media.Chapter) string {
	for _, m := range l {
		for _, r := range m.Title {
			switch {
			case r >= 0x3040 && r <= 0x30ff:
				return "jpn"
			case r >= 0xac00 && r <= 0xd7a3:
				return "kor"
			case r >= 0x4e00 && r <= 0x9fff:
				return "zho"
			case r >= 0x400 && r <= 0x4ff:
				return "rus"
			}
		}
	}
	best, most, second := "", 0, 0
	for _, lang := range []string{"eng", "fra", "deu", "spa", "ita", "por", "nld", "pol"} {
		n := 0
		for _, m := range l {
			t := strings.ToLower(m.Title)
			for _, w := range strings.FieldsFunc(t, func(r rune) bool {
				return strings.ContainsRune(" .,:;!?-–—()\"/’", r) || r == '\'' && lang == "fra"
			}) {
				if wordsOf[lang][w] {
					n++
				}
			}
			if x := ownLetters[lang]; x != "" && strings.ContainsAny(t, x) {
				n += 2
			}
		}
		if n > most {
			best, most, second = lang, n, most
		} else {
			second = max(second, n)
		}
	}
	if most == 0 || most == second {
		return ""
	}
	return best
}

// chapterRank: titles in the first language wanted come first, then English, then those that say nothing of their
// language, then the language of the film. Any other language is worse than numbers (-1).
func chapterRank(lang, orig string, wanted []string) int {
	at := -1
	for i, w := range wanted {
		if w == "original" {
			w = orig
		}
		if w == lang && w != "" && w != orig {
			at = i
			break
		}
	}
	switch {
	case at >= 0:
		return 100 - at
	case lang == "eng":
		return 50
	case lang == "":
		return 40
	case lang == orig:
		return 30
	}
	return -1
}

// shiftOf finds how far apart two lists of marks are, when they are the marks of the same film: nearly all of the first
// ones must fall on one of the second ones, all moved by the same time.
func shiftOf(mine, theirs []media.Chapter, most float64) (float64, bool) {
	if len(mine) < 4 || len(theirs) < 4 {
		return 0, false
	}
	best, bestN, bestErr := 0.0, 0, 0.0
	for _, a := range mine[1:] { // (the first one is at zero in every file: it says nothing)
		for _, b := range theirs[1:] {
			d := a.Start - b.Start
			if math.Abs(d) > most {
				continue
			}
			n, e := 0, 0.0
			for _, m := range mine[1:] {
				near := 9.9
				for _, o := range theirs[1:] {
					near = min(near, math.Abs(o.Start+d-m.Start))
				}
				if near <= 0.6 {
					n++
					e += near
				}
			}
			if n > bestN || n == bestN && e < bestErr {
				best, bestN, bestErr = d, n, e
			}
		}
	}
	total := len(mine) - 1
	return best, bestN >= 3 && float64(bestN) >= 0.8*float64(total)
}

// evenly says whether the marks were made by a program, one every so many minutes: they are not those of the film.
func evenly(l []media.Chapter) bool {
	if len(l) < 4 {
		return true
	}
	step := l[1].Start - l[0].Start
	for i := 2; i < len(l)-1; i++ {
		if math.Abs(l[i].Start-l[i-1].Start-step) > 1 {
			return false
		}
	}
	return step > 30
}

// moved is the list of a version, at its place in a film of this length.
func (s chapterSet) moved(delay, scale, length float64) []media.Chapter {
	var out []media.Chapter
	for _, m := range s.List {
		at := m.Start*scale + delay
		if at < 1 {
			at = 0
			if len(out) > 0 {
				out = out[:0] // the last one before the start holds the start
			}
		}
		if length > 0 && at > length-5 {
			continue
		}
		out = append(out, media.Chapter{Start: at, Title: media.ChapterTitle(m.Title)})
	}
	if len(out) > 0 && out[0].Start > 0 && out[0].Start < 5 {
		out[0].Start = 0
	}
	return out
}

// place says where the marks of a version fall in a film of this length: by the sound when it was compared, else by the
// length: the same to the second, or the same film at the speed of European discs.
func (s chapterSet) place(length float64) (delay, scale float64, ok bool) {
	if s.known {
		return s.delay, cmp.Or(s.scale, 1), true
	}
	if length <= 0 || s.Length <= 0 {
		return 0, 0, false
	}
	for _, k := range []float64{1, 25 * 1001 / 24000.0, 24000 / 25025.0} {
		most := 1.5
		if k != 1 {
			most = 0.8
		}
		if math.Abs(s.Length*k-length) <= most {
			return 0, k, true
		}
	}
	return 0, 0, false
}

// chooseChapters makes the best list for a film. from: where it comes from; "" = the film keeps its own.
func chooseChapters(own []media.Chapter, length float64, sets []chapterSet, orig string, wanted []string) (list []media.Chapter, from, how string) {
	if media.Titled(own) {
		return own, "", "titled"
	}
	type option struct {
		s    chapterSet
		rank int
	}
	var named, plain []option
	for _, s := range sets {
		if !media.Titled(s.List) {
			if !evenly(s.List) {
				plain = append(plain, option{s: s})
			}
			continue
		}
		if r := chapterRank(titlesLanguage(s.List), orig, wanted); r >= 0 {
			named = append(named, option{s, r})
		}
	}
	slices.SortStableFunc(named, func(a, b option) int { return b.rank - a.rank })
	for _, o := range named {
		// the marks of the film stay: they are exact, and prove that the titles are those of the same film
		if d, ok := shiftOf(own, o.s.List, 60); ok && !evenly(own) {
			var out []media.Chapter
			for i, m := range own {
				t := ""
				for j, b := range o.s.List {
					if math.Abs(b.Start+d-m.Start) <= 0.6 || i == 0 && j == 0 {
						t = media.ChapterTitle(b.Title)
					}
				}
				out = append(out, media.Chapter{Start: m.Start, Title: t})
			}
			return out, o.s.From, "names"
		}
		if d, k, ok := o.s.place(length); ok {
			if out := o.s.moved(d, k, length); media.Titled(out) {
				return out, o.s.From, "all"
			}
		}
	}
	if len(own) >= 3 {
		return own, "", "plain"
	}
	for _, o := range plain {
		if d, k, ok := o.s.place(length); ok {
			if out := o.s.moved(d, k, length); len(out) >= 3 {
				return out, o.s.From, "marks"
			}
		}
	}
	return nil, "", "none"
}

// madeChapters is a mark every so many minutes, for a film no version of which has any.
func madeChapters(length, minutes float64) (l []media.Chapter) {
	if minutes < 1 || length < 2*minutes*60 {
		return nil
	}
	for at := 0.0; at < length-60; at += minutes * 60 {
		l = append(l, media.Chapter{Start: at})
	}
	return l
}

func (c *Ctx) wantedLanguages() []string {
	var out []string
	if l, ok := config.At(c.Config(), "preferences.audio.languages").([]any); ok {
		for _, x := range l {
			if s, _ := x.(string); s == "original" {
				out = append(out, s)
			} else if s != "" {
				out = append(out, langs.Norm(s))
			}
		}
	}
	return out
}

// numberedTitles gives a number to the marks without a title.
func (c *Ctx) numberedTitles(l []media.Chapter) (out []media.Chapter, lang string) {
	word := "Chapter"
	if slices.Contains(c.wantedLanguages(), "fra") {
		word = "Chapitre"
	}
	lang = map[string]string{"fra": "fre", "deu": "ger", "nld": "dut", "zho": "chi"}[titlesLanguage(l)]
	if lang == "" {
		lang = or(titlesLanguage(l), "und")
	}
	for i, m := range l {
		if strings.TrimSpace(m.Title) == "" {
			m.Title = fmt.Sprintf("%s %d", word, i+1)
		}
		out = append(out, m)
	}
	return out, lang
}

// chaptersFor works out the chapters of a film. nil = it keeps what it has.
func (c *Ctx) chaptersFor(key string, item Item, own []media.Chapter, length float64, more []chapterSet) (list []media.Chapter, state string) {
	cfg := c.Config()
	if config.At(cfg, "chapters.on") == false {
		return nil, ""
	}
	sets := append(more, c.chapterNote(key).Sets...)
	wanted := c.wantedLanguages()
	l, from, how := chooseChapters(own, length, sets, item.OrigLang, wanted)
	for how != "titled" && how != "names" && how != "all" && c.askChapters(key, item) { // another version may hold the titles
		l, from, how = chooseChapters(own, length, append(slices.Clone(more), c.chapterNote(key).Sets...), item.OrigLang, wanted)
	}
	switch how {
	case "titled":
		return nil, "titled"
	case "names", "all":
		c.Logf(key, "Chapters: %d titles taken from '%s'", len(l), short(from, 80))
		return l, "titled"
	case "marks":
		c.Logf(key, "Chapters: %d marks taken from '%s'", len(l), short(from, 80))
		return l, "plain"
	case "plain":
		for _, m := range l {
			if strings.TrimSpace(m.Title) == "" {
				return l, "plain" // at least a number on each
			}
		}
		return nil, "plain"
	}
	if config.At(cfg, "chapters.make") != false {
		if l = madeChapters(length, config.Or(cfg, "chapters.minutes", 10)); len(l) > 0 {
			c.Logf(key, "Chapters: no version has any, one mark every %.0f minutes", config.Or(cfg, "chapters.minutes", 10))
			return l, "plain"
		}
	}
	return nil, "none"
}

var fromDisc = regexp.MustCompile(`(?i)remux|blu-?ray|bdrip|brrip|dvd`)

// askChapters reads the start of one more version, for its chapters only. The discs come first: the versions of the
// streaming sites seldom have titles. false = there is none left, or enough was asked today.
func (c *Ctx) askChapters(key string, item Item) bool {
	most := int(config.Or(c.Config(), "chapters.looks", 40))
	if most <= 0 || !c.looksOn() {
		return false
	}
	c.chapterMu.Lock()
	n := c.chapterNote(key)
	var day struct {
		Day string `json:"day"`
		N   int    `json:"n"`
	}
	c.DB.KVGet("chapter_looks", &day)
	if today := time.Now().Format("2006-01-02"); day.Day != today {
		day.Day, day.N = today, 0
	}
	var pick *Release
	rows := c.DB.ListReleases(key)
	slices.SortStableFunc(rows, func(a, b Release) int { return cmp.Compare(score(b), score(a)) })
	tried := 0
	for i, r := range rows {
		if slices.Contains(n.Asked, r.Guid) {
			tried++
			continue
		}
		if raw := relOf(r); pick == nil && raw.Protocol == "usenet" && raw.DownloadURL != "" && r.Status != "failed" {
			pick = &rows[i]
		}
	}
	if pick == nil || day.N >= most || tried >= 8 {
		c.chapterMu.Unlock()
		return false
	}
	day.N++
	c.DB.KVSet("chapter_looks", day)
	n.Asked = append(n.Asked, pick.Guid) // whatever happens, it is not asked twice
	c.DB.KVSet("chapters:"+key, n)
	c.chapterMu.Unlock()
	c.TouchStep(key)
	_, _ = c.LookUsenet(key, *pick)
	return true
}

func score(r Release) int {
	if fromDisc.MatchString(r.Title) {
		return 1
	}
	return 0
}

// chapters says which chapters the new file will have, and writes them for mkvmerge.
func (a *assembly) chapters() (file string, count int) {
	c := a.c
	defer func() {
		if r := recover(); r != nil {
			if IsCancelled(r) {
				panic(r)
			}
			c.Warn(a.key, "The chapters could not be worked out, those of the picture stay: %v", r)
			file, count = "", 0
		}
	}()
	own, err := media.Chapters(a.basePath)
	if err != nil {
		return "", 0
	}
	var more []chapterSet
	add := func(from, path string, delay float64, scale *[2]int) {
		l, err := media.Chapters(path)
		if err != nil || len(l) < 3 {
			return
		}
		s := chapterSet{From: from, List: l, known: true, delay: delay / 1000, scale: 1}
		if scale != nil && scale[1] != 0 {
			s.scale = float64(scale[0]) / float64(scale[1])
		}
		more = append(more, s)
	}
	mine := false
	for _, d := range a.plan.Donors {
		if !d.Sync.OK {
			continue
		}
		mine = mine || d.ID == "existing"
		from := "your file"
		if d.ID != "existing" {
			from = filepath.Base(d.Path)
		}
		add(from, d.Path, d.Sync.DelayMS, d.Sync.Scale)
	}
	if !mine && a.plan.Base.ID != "existing" && a.plan.Whole == nil {
		if s := a.plan.Subs; s != nil {
			add("your file", a.target, s.DelayMS, s.Scale)
		} else if l, err := media.Chapters(a.target); err == nil && len(l) >= 3 {
			if mi, err := media.Probe(a.target, media.Options{}); err == nil {
				more = append(more, chapterSet{From: "your file", Length: mi.Duration, List: l})
			}
		}
	}
	list, state := c.chaptersFor(a.key, a.item, own, a.baseInfo.Duration, more)
	a.chapterState = state
	if len(list) == 0 {
		return "", 0
	}
	file, count, err = c.chapterFile(list)
	if err != nil {
		return "", 0
	}
	return file, count
}

func (c *Ctx) chapterFile(list []media.Chapter) (string, int, error) {
	list, lang := c.numberedTitles(list)
	f, err := os.CreateTemp("", "ag-chapters-*.xml")
	if err != nil {
		return "", 0, err
	}
	_, err = f.Write(media.ChaptersXML(list, lang))
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		removeQuiet(f.Name())
		return "", 0, err
	}
	return f.Name(), len(list), nil
}

// noteChapterState remembers which file was looked at, so that it is not looked at again.
func (c *Ctx) noteChapterState(key, path, state string) {
	id, err := fileCareID(path)
	if err != nil || state == "" {
		return
	}
	c.chapterMu.Lock()
	defer c.chapterMu.Unlock()
	n := c.chapterNote(key)
	n.File, n.State, n.At = id, state, Now()
	c.DB.KVSet("chapters:"+key, n)
}

// ---- the films that are already there

const chapterAgain = 30 * 86400 // a film without titles is looked at again after a month, or when another version was read

// chapterDue says whether the chapters of this file must be looked at.
func (c *Ctx) chapterDue(it Item, n chapterNote) bool {
	if n.File != careID(it.Size, it.MTime) {
		return true
	}
	return n.State != "titled" && Now()-n.At > chapterAgain
}

// chaptersOne gives its chapters to one film of the library. Only the table of the chapters is written, in the file
// itself: the picture and the sound are not touched. false = nothing was done.
func (w *Worker) chaptersOne(it Item) bool {
	c := w.c
	path := c.Local(it.Path)
	fi, err := os.Stat(path)
	if err != nil || careID(fi.Size(), float64(fi.ModTime().Unix())) != careID(it.Size, it.MTime) {
		return false
	}
	own, err := media.Chapters(path)
	if err != nil {
		c.noteChapterState(it.Key, path, "none")
		return true // (one film at a time, whatever comes out of it)
	}
	if media.Titled(own) {
		c.noteChapterState(it.Key, path, "titled")
		return true
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 { // a torrent still shares this very file: writing in it would break the torrent
		c.noteChapterState(it.Key, path, "plain")
		return true
	}
	was, err := media.Probe(path, media.Options{})
	if err != nil {
		return false
	}
	w.setCare(&CareNow{Key: it.Key, Title: it.Title, What: "chapters"})
	list, state := c.chaptersFor(it.Key, it, own, was.Duration, nil)
	if len(list) == 0 {
		c.noteChapterState(it.Key, path, or(state, "none"))
		return true
	}
	if on, err := c.watched(it, path, true); on || err != nil {
		return false
	}
	if _, taken := c.films.LoadOrStore(path, it.Key); taken {
		return false
	}
	defer c.films.Delete(path)
	if cur := c.DB.GetItem(it.Key); cur == nil || busyStatus(cur.Status) || cur.Size != it.Size {
		return false
	}
	xml, n, err := c.chapterFile(list)
	if err != nil {
		return false
	}
	defer removeQuiet(xml)
	known := c.DB.CareGet(careID(it.Size, it.MTime))
	err = media.SetChapters(path, xml)
	now, e := media.Probe(path, media.Options{})
	fi, e2 := os.Stat(path)
	if e != nil || e2 != nil {
		c.Warn(it.Key, "The file could not be read again after its chapters were written: it is checked in full")
		return true // (its size or its date changed: the inventory and the integrity check look at it again)
	}
	if err == nil && (now.NChapters != n || now.NSub != was.NSub || now.NAttach != was.NAttach || len(now.Audio) != len(was.Audio) || math.Abs(now.Duration-was.Duration) > 1) {
		err = fmt.Errorf("something else changed (%d chapters, %d sound tracks, %d subtitles)", now.NChapters, len(now.Audio), now.NSub)
		known.State = "" // read again from start to end
	}
	c.DB.UpdateItem(it.Key, F{"size": fi.Size(), "mtime": float64(fi.ModTime().UnixNano()) / 1e9})
	old := known.ID
	known.ID, known.Key, known.Title = careID(fi.Size(), float64(fi.ModTime().Unix())), it.Key, it.Title
	c.DB.CareSet(known)
	c.fileMarked(it.Key, or(old, careID(it.Size, it.MTime)), known.ID, it.Size, fi.Size())
	if err != nil {
		c.Warn(it.Key, "The chapters could not be written: %v", err)
		c.noteChapterState(it.Key, path, "plain")
		return true
	}
	c.noteChapterState(it.Key, path, state)
	c.DB.AddHistory(it.Key, "chapters", fmt.Sprintf("%d chapters written", n))
	c.Logf(it.Key, "%d chapters written in the file", n)
	return true
}
