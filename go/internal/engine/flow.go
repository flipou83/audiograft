//go:build cgo

package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/langs"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/mux"
	"github.com/flipou83/audiograft/internal/planner"
)

// The treatment: what is done to the tracks of a file while it is built, without encoding anything again. It is a line of
// boxes (audio, commentaries, subtitles, cleaning), one line for the films, one for the series, one for the anime (only
// for those who watch some). A box that was never touched on its page follows the older settings.

// FlowKinds are the lines there can be.
var FlowKinds = []string{"movies", "series", "anime"}

// FlowLang is a language in the order wanted. Code: "fra-qc" (voices of Québec), "original", or a language.
type FlowLang struct {
	Code string `json:"code"`
	On   bool   `json:"on"`
}

// FlowAudio: Order language | quality | file; Default first | file; Names standard | file.
type FlowAudio struct {
	On      bool       `json:"on"`
	Langs   []FlowLang `json:"langs"`
	Others  bool       `json:"others"`
	Order   string     `json:"order"`
	Default string     `json:"default"`
	Names   string     `json:"names"`
	set     bool       // chosen on the page: it then has the last word on the tracks
}

// FlowSubs: true = this sort stays.
type FlowSubs struct {
	On     bool       `json:"on"`
	Langs  []FlowLang `json:"langs"`
	Others bool       `json:"others"`
	SDH    bool       `json:"sdh"`
	Forced bool       `json:"forced"`
	Images bool       `json:"images"`
	Srt    bool       `json:"srt"`
	set    bool
}

// FlowClean: true = taken out.
type FlowClean struct {
	On      bool `json:"on"`
	Posters bool `json:"posters"`
	Fonts   bool `json:"fonts"`
	Title   bool `json:"title"`
	Tags    bool `json:"tags"`
}

// FlowTalk is the box of the commentaries.
type FlowTalk struct {
	On bool `json:"on"`
}

// Flow is one line of boxes.
type Flow struct {
	Audio FlowAudio `json:"audio"`
	Talk  FlowTalk  `json:"talk"`
	Subs  FlowSubs  `json:"subs"`
	Clean FlowClean `json:"clean"`
}

func flowList(v any) (out []string) {
	l, _ := v.([]any)
	for _, x := range l {
		if s, _ := x.(string); strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	return out
}

// normLang writes a language of the boxes always the same way.
func normLang(s string) string {
	if s = strings.TrimSpace(s); s == "fra-qc" || s == "original" {
		return s
	}
	return langs.Norm(s)
}

// FlowOf is the line of a kind, as it applies.
func FlowOf(cfg config.Map, kind string) Flow {
	f := Flow{
		Audio: FlowAudio{On: true, Others: config.At(cfg, "preferences.audio.keep_other_languages") == true, Order: "language", Default: "first", Names: "standard"},
		Talk:  FlowTalk{On: config.Bool(cfg, "clean.commentary")},
		Subs:  FlowSubs{On: config.Bool(cfg, "clean.subtitles"), SDH: true, Forced: true, Images: true},
	}
	if posters := config.Bool(cfg, "clean.posters"); posters {
		f.Clean = FlowClean{On: true, Posters: true}
	} else { // nothing chosen yet: once switched on, all of it is ticked, and one unticks what should stay
		f.Clean = FlowClean{Posters: true, Fonts: true, Title: true, Tags: true}
	}
	for _, l := range flowList(config.At(cfg, "clean.subtitle_languages")) {
		f.Subs.Langs = append(f.Subs.Langs, FlowLang{normLang(l), true})
	}
	at := func(box string, into any) bool {
		m, ok := config.At(cfg, "flow."+kind+"."+box).(config.Map)
		if !ok {
			return false
		}
		b, _ := json.Marshal(m)
		return json.Unmarshal(b, into) == nil
	}
	f.Audio.set = at("audio", &f.Audio)
	at("talk", &f.Talk)
	f.Subs.set = at("subs", &f.Subs)
	at("clean", &f.Clean)
	// a language asked for since then takes its place at the end
	has := func(code string) bool {
		return slices.ContainsFunc(f.Audio.Langs, func(l FlowLang) bool { return l.Code == code })
	}
	add := func(code string) {
		if !has(code) {
			f.Audio.Langs = append(f.Audio.Langs, FlowLang{code, true})
		}
	}
	quebec := config.At(cfg, "preferences.audio.prefer_vfq") != false
	for _, l := range flowList(config.At(cfg, "preferences.audio.languages")) {
		c := normLang(l)
		if c == "fra" && quebec {
			add("fra-qc")
		}
		add(c)
	}
	if config.At(cfg, "preferences.audio.keep_original_language") != false {
		add("original")
	}
	return f
}

// AnimeOn: the person watches anime, which then have a line of their own.
func AnimeOn(cfg config.Map) bool { return config.Bool(cfg, "anime.on") }

// Flows is what the page shows.
func (c *Ctx) Flows() map[string]any {
	cfg := c.Config()
	out := map[string]any{"anime": AnimeOn(cfg), "library": config.Bool(cfg, "clean.library")}
	for _, k := range FlowKinds {
		out[k+"_flow"] = FlowOf(cfg, k)
	}
	return out
}

var errFlow = errors.New("unknown box")

// SaveFlow writes one box of one line.
func (c *Ctx) SaveFlow(kind, box string, raw []byte) error {
	f := FlowOf(c.Config(), kind)
	into := map[string]any{"audio": &f.Audio, "talk": &f.Talk, "subs": &f.Subs, "clean": &f.Clean}[box]
	if into == nil || !slices.Contains(FlowKinds, kind) {
		return errFlow
	}
	if box == "audio" {
		f.Audio.Langs = nil
	} else if box == "subs" {
		f.Subs.Langs = nil
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return errFlow
	}
	tidy := func(l []FlowLang) []FlowLang {
		out, seen := []FlowLang{}, map[string]bool{}
		for _, x := range l {
			if x.Code = normLang(x.Code); x.Code != "" && x.Code != "und" && !seen[x.Code] {
				seen[x.Code] = true
				out = append(out, x)
			}
		}
		return out
	}
	f.Audio.Langs, f.Subs.Langs = tidy(f.Audio.Langs), tidy(f.Subs.Langs)
	one := func(v *string, words ...string) {
		if !slices.Contains(words, *v) {
			*v = words[0]
		}
	}
	one(&f.Audio.Order, "language", "quality", "file")
	one(&f.Audio.Default, "first", "file")
	one(&f.Audio.Names, "standard", "file")
	b, _ := json.Marshal(into)
	var m config.Map
	_ = json.Unmarshal(b, &m)
	patch := config.Map{"flow": config.Map{kind: config.Map{box: m}}}
	if kind == "movies" { // the older settings say the same thing (the looks, the assistant and Bazarr read them)
		clean := config.Map{}
		switch box {
		case "talk":
			clean["commentary"] = f.Talk.On
		case "subs":
			clean["subtitles"] = f.Subs.On
			var l []any
			for _, x := range f.Subs.Langs {
				if x.On && x.Code != "original" {
					l = append(l, langs.Short(x.Code))
				}
			}
			if len(l) > 0 {
				clean["subtitle_languages"] = l
			}
		case "clean":
			clean["posters"] = f.Clean.On && f.Clean.Posters
		}
		if len(clean) > 0 {
			patch["clean"] = clean
		}
	}
	return c.Cfg.Update(patch)
}

// FlowFollows: one of the older settings was changed elsewhere on the page: the boxes already chosen follow it.
func (c *Ctx) FlowFollows(old config.Map) {
	cfg := c.Config()
	moved := func(k string) bool {
		return fmt.Sprint(config.At(old, "clean."+k)) != fmt.Sprint(config.At(cfg, "clean."+k))
	}
	patch := config.Map{}
	for _, kind := range FlowKinds {
		line := config.Map{}
		put := func(box string, m config.Map) {
			if _, set := config.At(cfg, "flow."+kind+"."+box).(config.Map); set {
				line[box] = m
			}
		}
		if moved("commentary") {
			put("talk", config.Map{"on": config.Bool(cfg, "clean.commentary")})
		}
		subs := config.Map{}
		if moved("subtitles") {
			subs["on"] = config.Bool(cfg, "clean.subtitles")
		}
		if moved("subtitle_languages") {
			var l []any
			for _, x := range flowList(config.At(cfg, "clean.subtitle_languages")) {
				l = append(l, config.Map{"code": normLang(x), "on": true})
			}
			subs["langs"] = l
		}
		if len(subs) > 0 {
			put("subs", subs)
		}
		if moved("posters") {
			on := config.Bool(cfg, "clean.posters")
			f := FlowOf(cfg, kind).Clean
			put("clean", config.Map{"on": on || f.On && (f.Fonts || f.Title || f.Tags), "posters": on})
		}
		if len(line) > 0 {
			patch[kind] = line
		}
	}
	if len(patch) > 0 {
		_ = c.Cfg.Update(config.Map{"flow": patch})
	}
}

// ------------------------------------------------------------ which line a file goes through

type animeNote struct {
	Anime bool    `json:"anime"`
	At    float64 `json:"at"`
}

// isAnime asks Radarr or Sonarr, once a month for each film or series.
func (c *Ctx) isAnime(it Item) bool {
	id, path := it.SearchID, "movie/"
	if it.App == "sonarr" {
		id, path = it.SeriesID, "series/"
	}
	if id == 0 {
		return false
	}
	k := fmt.Sprintf("anime|%s|%d", it.App, id)
	var n animeNote
	if c.DB.KVGet(k, &n) && Now()-n.At < 30*86400 {
		return n.Anime
	}
	var x struct {
		Type   string   `json:"seriesType"`
		Genres []string `json:"genres"`
		Lang   struct {
			Name string `json:"name"`
		} `json:"originalLanguage"`
	}
	if c.Arr(it.App).Req("GET", path+strconv.Itoa(id), nil, nil, 0, &x) != nil {
		return n.Anime
	}
	drawn := slices.ContainsFunc(x.Genres, func(g string) bool { return strings.EqualFold(g, "Animation") || strings.EqualFold(g, "Anime") })
	n = animeNote{Anime: x.Type == "anime" || drawn && x.Lang.Name == "Japanese", At: Now()}
	c.DB.KVSet(k, n)
	return n.Anime
}

func (c *Ctx) flowFor(it Item) Flow {
	cfg, kind := c.Config(), "movies"
	if it.App == "sonarr" {
		kind = "series"
	}
	if AnimeOn(cfg) && c.isAnime(it) {
		kind = "anime"
	}
	return FlowOf(cfg, kind)
}

func (c *Ctx) flowOfKey(key string) Flow {
	if it := c.DB.GetItem(key); it != nil {
		return c.flowFor(*it)
	}
	return FlowOf(c.Config(), "movies")
}

// ------------------------------------------------------------ the audio

// flowPrefs: a language taken out in the audio box is not looked for either.
func flowPrefs(f FlowAudio, P *planner.Prefs) {
	if !f.set || !f.On {
		return
	}
	on := map[string]bool{}
	for _, l := range f.Langs {
		on[l.Code] = l.On
	}
	off := func(code string) bool { v, there := on[code]; return there && !v }
	P.Audio.Languages = slices.DeleteFunc(slices.Clone(P.Audio.Languages), func(l string) bool {
		n := normLang(l)
		return off(n) && !(n == "fra" && on["fra-qc"])
	})
	if off("fra") && on["fra-qc"] {
		P.Audio.PreferVFQ, P.Audio.KeepBetterVFF = true, false
	} else if off("fra-qc") && on["fra"] {
		P.Audio.PreferVFQ = false
	}
	if off("original") {
		no := false
		P.Audio.KeepOriginalLang = &no
	}
	P.Audio.DropOtherLanguages = !f.Others
}

// place is the rank of a track in the languages wanted; ok = false when it must go.
func (f FlowAudio) place(t media.AudioTrack, orig string) (rank int, ok bool) {
	lang, orig := langs.Norm(t.Lang), langs.Norm(orig)
	if lang == "und" || lang == "" || lang == "zxx" || lang == "mul" {
		return len(f.Langs), true // nobody knows what it says: it stays
	}
	quebec := lang == "fra" && t.IsVFQ() && slices.ContainsFunc(f.Langs, func(l FlowLang) bool { return l.Code == "fra-qc" })
	named := false
	for i, l := range f.Langs {
		same := l.Code == lang && !quebec || l.Code == "fra-qc" && quebec || l.Code == "original" && lang == orig
		if !same {
			continue
		}
		if l.On {
			return i, true
		}
		named = named || l.Code != "original"
	}
	return len(f.Langs) + 1, f.Others && !named
}

// arrange says which tracks stay, and in which order. The order given is the one the planner chose.
func (f Flow) arrange(l []media.AudioTrack, orig string) (keep []int) {
	talk := make([]bool, len(l))
	rank := make([]int, len(l))
	var film []int
	for i := range l {
		talk[i] = planner.IsCommentary(&l[i])
		r, ok := f.Audio.place(l[i], orig)
		if !f.Audio.On || !f.Audio.set {
			r, ok = 0, true
		}
		rank[i] = r
		if talk[i] {
			if f.Talk.On {
				continue
			}
			rank[i] = 1000
			keep = append(keep, i)
		} else if ok {
			film = append(film, i)
		}
	}
	if len(film) == 0 { // a film always keeps its sound
		for i := range l {
			if !talk[i] {
				film = append(film, i)
			}
		}
	}
	keep = append(keep, film...)
	slices.Sort(keep)
	if len(film) == 0 && len(keep) == 0 {
		for i := range l {
			keep = append(keep, i)
		}
	}
	if !f.Audio.set || !f.Audio.On {
		return keep
	}
	switch f.Audio.Order {
	case "language":
		slices.SortStableFunc(keep, func(a, b int) int { return rank[a] - rank[b] })
	case "quality":
		slices.SortStableFunc(keep, func(a, b int) int {
			switch {
			case talk[a] != talk[b]:
				return rank[a] - rank[b]
			case planner.Better(&l[a], &l[b]):
				return -1
			case planner.Better(&l[b], &l[a]):
				return 1
			}
			return rank[a] - rank[b]
		})
	}
	return keep
}

// treat applies the boxes to a plan about to be built: the tracks that go, then the order of those that stay.
func (a *assembly) treat() {
	f := a.c.flowOfKey(a.key)
	a.flow = f
	if !f.Audio.set && !f.Talk.On {
		return
	}
	heard := *a.baseInfo
	heard.Audio = slices.Clone(a.baseInfo.Audio)
	a.c.applyHeard(a.basePath, &heard)
	type ref struct{ donor, ordinal int } // donor -1: the version giving the picture
	var all []media.AudioTrack
	var refs []ref
	put := func(r ref) {
		if slices.Contains(refs, r) {
			return
		}
		if r.donor < 0 {
			if r.ordinal < len(heard.Audio) {
				all, refs = append(all, media.MarkFrench(a.baseName(), heard.Audio)[r.ordinal]), append(refs, r)
			}
			return
		}
		for _, t := range a.plan.Donors[r.donor].Tracks {
			if t.Ordinal == r.ordinal {
				all = append(all, media.AudioTrack{Ordinal: t.Ordinal, Lang: t.Lang, Cls: t.Cls, Channels: at(a.donorCh[r.donor], t.Ordinal), Title: t.Name})
				refs = append(refs, r)
			}
		}
	}
	asFile := f.Audio.set && (!f.Audio.On || f.Audio.Order == "file")
	if !asFile {
		for _, o := range a.plan.Order {
			if o.Src == a.plan.Base.ID && slices.Contains(a.plan.Keep, o.Ordinal) {
				put(ref{-1, o.Ordinal})
			}
			for n, d := range a.plan.Donors {
				if d.ID == o.Src {
					put(ref{n, o.Ordinal})
				}
			}
		}
	}
	for _, o := range a.plan.Keep {
		put(ref{-1, o})
	}
	for n, d := range a.plan.Donors {
		for _, t := range d.Tracks {
			put(ref{n, t.Ordinal})
		}
	}
	keep := f.arrange(all, a.item.OrigLang)
	if len(keep) == 0 || len(all) != len(a.plan.Keep)+countTracks(a.plan.Donors) {
		return
	}
	stays := map[ref]bool{}
	order := []planner.OrderItem{}
	for _, i := range keep {
		stays[refs[i]] = true
		src := a.plan.Base.ID
		if n := refs[i].donor; n >= 0 {
			src = a.plan.Donors[n].ID
		}
		order = append(order, planner.OrderItem{Src: src, Ordinal: refs[i].ordinal})
	}
	a.plan.Order = order
	a.plan.Keep = slices.DeleteFunc(slices.Clone(a.plan.Keep), func(o int) bool { return !stays[ref{-1, o}] })
	var donors []PlanDonor
	var ch [][]int
	for n, d := range a.plan.Donors {
		d.Tracks = slices.DeleteFunc(slices.Clone(d.Tracks), func(t PlanTrack) bool { return !stays[ref{n, t.Ordinal}] })
		if len(d.Tracks) > 0 {
			donors, ch = append(donors, d), append(ch, a.donorCh[n])
		}
	}
	a.plan.Donors, a.donorCh = donors, ch
	if gone := len(all) - len(keep); gone > 0 {
		a.c.Logf(a.key, "Treatment: %d audio tracks are not kept", gone)
	}
}

func countTracks(l []PlanDonor) (n int) {
	for _, d := range l {
		n += len(d.Tracks)
	}
	return n
}

// ------------------------------------------------------------ the rest of the file

// treatment is what mkvmerge must leave out for these boxes (nil = nothing to say).
func (f Flow) treatment(orig string) *mux.Treat {
	t := mux.Treat{Posters: f.Clean.On && f.Clean.Posters, Fonts: f.Clean.On && f.Clean.Fonts, Title: f.Clean.On && f.Clean.Title, Tags: f.Clean.On && f.Clean.Tags}
	if s := f.Subs; s.On {
		t.Others, t.NoSDH, t.NoForced, t.NoImages, t.InOrder = s.Others, !s.SDH, !s.Forced, !s.Images, s.set
		for _, l := range s.Langs {
			code := l.Code
			if code == "original" {
				code = langs.Norm(orig)
			}
			if l.On {
				t.Langs = append(t.Langs, code)
			} else {
				t.Refused = append(t.Refused, code)
			}
		}
		t.Subs = len(t.Langs) > 0 || s.set
	}
	if !t.Subs && !t.Posters && !t.Fonts && !t.Title && !t.Tags {
		return nil
	}
	return &t
}

// sideSubs writes the subtitles beside the film, in the simple form every player reads.
func (c *Ctx) sideSubs(key, path string) {
	f := c.flowOfKey(key).Subs
	if !f.On || !f.Srt || !strings.EqualFold(filepath.Ext(path), ".mkv") {
		return
	}
	l, err := mux.TextSubtitles(path)
	if err != nil {
		return
	}
	stem := strings.TrimSuffix(path, filepath.Ext(path))
	want := map[int]string{}
	var made []string
	for _, s := range l {
		name := stem
		if s.Lang != "und" {
			name += "." + langs.Short(s.Lang)
		}
		if s.SDH {
			name += ".sdh"
		}
		if s.Forced {
			name += ".forced"
		}
		name += ".srt"
		if exists(name) || slices.Contains(made, name) || len(filepath.Base(name)) > 250 {
			continue
		}
		made = append(made, name)
		want[s.ID] = name
	}
	if len(want) == 0 {
		return
	}
	if err := mux.Extract(path, want); err != nil {
		for _, n := range made {
			_ = os.Remove(n)
		}
		c.Warn(key, "The subtitles could not be copied beside the film: %v", err)
		return
	}
	c.Logf(key, "%d subtitles copied beside the film (.srt)", len(made))
}

// anyFlow: some box takes something out of the files, or moves it.
func anyFlow(cfg config.Map) bool {
	for _, k := range FlowKinds {
		if f := FlowOf(cfg, k); f.Talk.On || f.Audio.set && f.Audio.On || f.treatment("") != nil {
			return true
		}
	}
	return false
}

// flowWishes says it all in one line. Written as before while no box was touched, so that nothing is gone through again.
func flowWishes(cfg config.Map) string {
	now := fmt.Sprint(config.Bool(cfg, "clean.subtitles"), config.At(cfg, "clean.subtitle_languages"), config.Bool(cfg, "clean.posters"), config.Bool(cfg, "clean.commentary"))
	if m, ok := config.At(cfg, "flow").(config.Map); ok && len(m) > 0 {
		b, _ := json.Marshal(m)
		now += string(b) + fmt.Sprint(AnimeOn(cfg))
	}
	return now
}
