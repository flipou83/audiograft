//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/flipou83/audiograft/internal/arr"
	"github.com/flipou83/audiograft/internal/planner"
	"github.com/flipou83/audiograft/internal/titles"
)

// Audiograft and Radarr/Sonarr working together. Radarr/Sonarr rate a file with the custom formats of its quality
// profile, read from the FILE NAME. Audiograft therefore asks them, for invented names such as
// 'Movie.2020.2160p.WEB-DL.DV.AV1.TrueHD.Atmos.7.1-GRP', how they would rate such a file. From that it learns what each
// choice (codec, HDR, resolution, audio) is worth, the best score a file can reach under your menu, and where the
// profile and your menu disagree. It never changes your profiles: it tells you what to change by hand.

var (
	advVCodec = map[string]string{"av1": "AV1", "hevc": "x265", "h264": "x264"}
	advHDRW   = map[string][]string{"dv_hdr10plus": {"DV", "HDR10Plus"}, "dv": {"DV"}, "hdr10plus": {"HDR10Plus"}, "hdr10": {"HDR10"}, "hlg": {"HLG"}, "sdr": {}}
	advRes    = map[string]string{"2160p": "2160p", "1080p": "1080p", "720p": "720p", "sd": "480p"}
	advAudio  = map[string]int{"truehd_atmos": 8, "dts_x": 8, "ddp_atmos": 6, "truehd": 8, "dtshd_ma": 6, "flac": 2, "ddp": 6, "ac3": 6, "aac": 2, "opus": 6}
	advEdW    = map[string][]string{"theatrical": {}, "extended": {"Extended"}, "directors_cut": {"Directors", "Cut"}, "final_cut": {"Final", "Cut"},
		"special_edition": {"Special", "Edition"}, "ultimate": {"Ultimate", "Cut"}, "uncut": {"UNCUT"}, "unrated": {"UNRATED"}}
	advFeature = map[string][]string{"truehd_atmos": {"truehd_atmos"}, "ddp_atmos": {"ddp_atmos"}, "dts_x": {"dts_x"},
		"atmos": {"truehd_atmos", "ddp_atmos"}, "lossless": {"truehd", "dtshd_ma", "flac"}, "dolby_lossless": {"truehd_atmos", "truehd"},
		"dts_lossless": {"dts_x", "dtshd_ma"}}
	// the order of the groups and of their values is the one of the Python version (dicts keep insertion order there)
	advCodecs = []string{"av1", "hevc", "h264"}
	advHDRs   = []string{"dv_hdr10plus", "dv", "hdr10plus", "hdr10", "hlg", "sdr"}
	advRess   = []string{"2160p", "1080p", "720p", "sd"}
	advAudios = []string{"truehd_atmos", "dts_x", "ddp_atmos", "truehd", "dtshd_ma", "flac", "ddp", "ac3", "aac", "opus"}
	advEds    = []string{"theatrical", "extended", "directors_cut", "final_cut", "special_edition", "ultimate", "uncut", "unrated"}
)

const advMaxGrid = 400

func advBaseName(title string) string {
	t := strings.NewReplacer("(", " ", ")", " ").Replace(title)
	return strings.Join(strings.Fields(t), ".")
}

type advArgs struct{ res, codec, hdr, audio, edition string }

func advBuild(base string, a advArgs) string {
	w := []string{base}
	w = append(w, advEdW[a.edition]...)
	w = append(w, advRes[a.res], "WEB-DL")
	w = append(w, advHDRW[a.hdr]...)
	if a.codec != "" {
		w = append(w, advVCodec[a.codec])
	}
	if a.audio != "" {
		w = append(w, titles.AudioWords([]titles.Track{{Cls: a.audio, Channels: advAudio[a.audio], Bitrate: 1}}, ".", 3)...)
	}
	return strings.Join(w, ".") + "-GRP"
}

type advScore struct {
	score   int
	formats map[string]bool
}

// advScorer asks Radarr/Sonarr to rate invented names (cached).
type advScorer struct {
	a     *arr.Client
	item  arr.Item
	cache map[string]*advScore
	calls int
}

func (s *advScorer) rate(title string) *advScore {
	if v, ok := s.cache[title]; ok {
		return v
	}
	s.calls++
	info, err := s.a.Parse(title)
	var out *advScore
	if err == nil && info != nil && info.Score != nil && s.a.IsSameItem(info, s.item) {
		out = &advScore{*info.Score, map[string]bool{}}
		for _, f := range info.Formats {
			out.formats[f] = true
		}
	}
	s.cache[title] = out
	return out
}

func accepted(order, ban, universe []string) []string {
	if len(order) == 0 {
		order = universe
	}
	var out []string
	for _, v := range order {
		if !contains(ban, v) && contains(universe, v) {
			out = append(out, v)
		}
	}
	return out
}

func contains(l []string, v string) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

func diff(a, b map[string]bool) []string {
	var out []string
	for k := range a {
		if !b[k] {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// AdvRow is the worth of one choice.
type AdvRow struct {
	Value    string         `json:"value"`
	Score    int            `json:"score"`
	Delta    int            `json:"delta"`
	Gained   []string       `json:"gained"`
	Lost     []string       `json:"lost"`
	CFScores map[string]any `json:"cf_scores"`
}

// AdvBest is the best combination found.
type AdvBest struct {
	Score   int      `json:"score"`
	Title   string   `json:"title"`
	Formats []string `json:"formats"`
}

// AdvLine is one line of advice.
type AdvLine struct {
	Level string `json:"level"`
	Text  string `json:"text"`
}

// Advice is the report for one quality profile.
type Advice struct {
	App         string              `json:"app,omitempty"`
	Items       int                 `json:"items,omitempty"`
	Error       string              `json:"error,omitempty"`
	Profile     string              `json:"profile,omitempty"`
	MinScore    int                 `json:"min_score"`
	CutoffScore int                 `json:"cutoff_score"`
	Sample      string              `json:"sample,omitempty"`
	Reference   map[string]any      `json:"reference,omitempty"`
	Groups      map[string][]AdvRow `json:"groups,omitempty"`
	BestMenu    *AdvBest            `json:"best_menu"`
	BestAny     *AdvBest            `json:"best_any"`
	Advice      []AdvLine           `json:"advice,omitempty"`
	ParseCalls  int                 `json:"parse_calls,omitempty"`
	Time        float64             `json:"time,omitempty"`
}

// Analyse builds the report for one item of a profile. lang is "en" or "fr".
func Analyse(a *arr.Client, app string, sum *arr.ProfileSummary, fmtScores map[string]int, item Item, P planner.Prefs, lang string) *Advice {
	fr := lang == "fr"
	say := func(en, f string) string {
		if fr {
			return f
		}
		return en
	}
	sc := &advScorer{a: a, item: item.Arr(), cache: map[string]*advScore{}}
	base := advBaseName(item.Title)
	V := P.Video
	codecs := accepted(V.CodecOrder, V.CodecBan, advCodecs)
	hdrs := accepted(V.HDROrder, V.HDRBan, advHDRs)
	ress := accepted(V.ResolutionOrder, V.ResolutionBan, advRess)
	var wished []string
	for _, w := range planner.Wishes(P) {
		for _, c := range advFeature[w.Feature] {
			if !contains(wished, c) {
				wished = append(wished, c)
			}
		}
	}
	if len(wished) == 0 && len(planner.Wishes(P)) > 0 {
		for _, w := range planner.Wishes(P) {
			if w.Feature == "any" {
				wished = append([]string(nil), advAudios...)
			}
		}
	}
	var audios []string
	for _, c := range func() []string {
		if len(wished) > 0 {
			return wished
		}
		return advAudios
	}() {
		if !contains(P.Audio.RemoveCodecs, c) {
			audios = append(audios, c)
		}
	}
	if len(audios) == 0 {
		audios = advAudios
	}
	res0 := "1080p"
	if len(ress) > 0 {
		res0 = ress[0]
	}
	b := advArgs{res: res0, hdr: "sdr", edition: "theatrical"}
	baseT := advBuild(base, b)
	ref := sc.rate(baseT)
	if ref == nil {
		return &Advice{Error: say("Radarr/Sonarr could not match a test name to this title, so no score can be predicted (needs Radarr 5+ / Sonarr 4+).",
			"Radarr/Sonarr n'a pas reconnu un nom de test pour ce titre : impossible de prédire un score (il faut Radarr 5+ / Sonarr 4+).")}
	}
	rows := map[string][]AdvRow{}
	type grp struct {
		g      string
		values []string
	}
	for _, g := range []grp{{"codec", advCodecs}, {"hdr", advHDRs}, {"res", advRess}, {"audio", advAudios}, {"edition", advEds}} {
		if g.g == "edition" && app != "radarr" {
			continue
		}
		rows[g.g] = []AdvRow{}
		for _, v := range g.values {
			bb := b
			switch g.g {
			case "codec":
				bb.codec = v
			case "hdr":
				bb.hdr = v
			case "res":
				bb.res = v
			case "audio":
				bb.audio = v
			case "edition":
				bb.edition = v
			}
			r := sc.rate(advBuild(base, bb))
			if r == nil {
				continue
			}
			gained, lost := diff(r.formats, ref.formats), diff(ref.formats, r.formats)
			cf := map[string]any{}
			for _, n := range append(append([]string{}, gained...), lost...) {
				if s, ok := fmtScores[n]; ok {
					cf[n] = s
				} else {
					cf[n] = nil
				}
			}
			rows[g.g] = append(rows[g.g], AdvRow{v, r.score, r.score - ref.score, nz1(gained), nz1(lost), cf})
		}
	}
	best := func(cs, hs, rs, au []string) *AdvBest {
		var top *AdvBest
		n := 0
		for _, c := range cs {
			for _, h := range hs {
				for _, a := range au {
					if n >= advMaxGrid {
						return top
					}
					n++
					t := advBuild(base, advArgs{res: rs[0], codec: c, hdr: h, audio: a, edition: "theatrical"})
					if r := sc.rate(t); r != nil && (top == nil || r.score > top.Score) {
						var fs []string
						for f := range r.formats {
							fs = append(fs, f)
						}
						sort.Strings(fs)
						top = &AdvBest{r.score, t, fs}
					}
				}
			}
		}
		return top
	}
	if len(ress) == 0 {
		ress = []string{"1080p"}
	}
	bestMenu := best(codecs, hdrs, ress, audios)
	bestAny := best(advCodecs, advHDRs, ress, advAudios)
	var advice []AdvLine
	add := func(level, en, f string) { advice = append(advice, AdvLine{level, say(en, f)}) }
	where := map[string]string{"radarr": "Radarr", "sonarr": "Sonarr"}[app]
	prof := sum.Name
	pathEN := fmt.Sprintf("%s > Settings > Profiles > '%s' > Custom Formats", where, prof)
	pathFR := fmt.Sprintf("%s > Paramètres > Profils > « %s » > Formats personnalisés", where, prof)
	cfNames := func(r *AdvRow) string {
		var p []string
		for _, n := range append(append([]string{}, r.Gained...), r.Lost...) {
			p = append(p, fmt.Sprintf("'%s' (%v)", n, r.CFScores[n]))
		}
		if len(p) == 0 {
			return "-"
		}
		return strings.Join(p, ", ")
	}
	row := func(g, v string) *AdvRow {
		for i := range rows[g] {
			if rows[g][i].Value == v {
				return &rows[g][i]
			}
		}
		return nil
	}
	for _, g := range []struct {
		g          string
		order, ban []string
	}{{"codec", V.CodecOrder, V.CodecBan}, {"hdr", V.HDROrder, V.HDRBan}, {"res", V.ResolutionOrder, V.ResolutionBan}} {
		for i := 0; i+1 < len(g.order); i++ {
			a, b2 := g.order[i], g.order[i+1]
			ra, rb := row(g.g, a), row(g.g, b2)
			if ra == nil || rb == nil {
				continue
			}
			switch {
			case ra.Delta < rb.Delta:
				what := "a format that recognises " + a
				whatFR := "un format qui reconnaît " + a
				if len(ra.Gained) > 0 {
					what, whatFR = cfNames(ra), cfNames(ra)
				}
				add("warn", fmt.Sprintf("You prefer %s over %s, but %s rates %s lower (%+d vs %+d). In %s: raise the score of %s above %+d. Without this, %s may replace your %s file with a %s one.", a, b2, where, a, ra.Delta, rb.Delta, pathEN, what, rb.Delta, where, a, b2),
					fmt.Sprintf("Tu préfères %s à %s, mais %s note %s plus bas (%+d contre %+d). Dans %s : monte le score de %s au-dessus de %+d. Sinon %s peut remplacer ton fichier %s par un fichier %s.", a, b2, where, a, ra.Delta, rb.Delta, pathFR, whatFR, rb.Delta, where, a, b2))
			case ra.Delta == 0 && rb.Delta == 0 && len(ra.Gained) == 0 && len(rb.Gained) == 0:
				add("info", fmt.Sprintf("No custom format tells %s and %s apart, so %s treats them the same; only Audiograft applies your preference. Optional: create custom formats for them in %s > Settings > Custom Formats.", a, b2, where, where),
					fmt.Sprintf("Aucun format personnalisé ne distingue %s et %s : %s les traite pareil, seul Audiograft applique ta préférence. Facultatif : crée des formats personnalisés pour eux dans %s > Paramètres > Formats personnalisés.", a, b2, where, where))
			}
		}
		for _, v := range g.order {
			if r := row(g.g, v); r != nil && r.Delta < 0 {
				add("warn", fmt.Sprintf("%s is accepted by your menu but lowers the %s score by %d because of %s. If you want to keep such files, set that score to 0 in %s.", v, where, -r.Delta, cfNames(r), pathEN),
					fmt.Sprintf("%s est accepté par ton menu mais baisse le score %s de %d à cause de %s. Pour garder de tels fichiers, mets ce score à 0 dans %s.", v, where, -r.Delta, cfNames(r), pathFR))
			}
		}
		for _, v := range g.ban {
			if r := row(g.g, v); r != nil && r.Delta > 0 {
				add("info", fmt.Sprintf("You banned %s in Audiograft, but %s gives it +%d (%s). Audiograft will never build such a file, yet %s may fetch one by itself: consider lowering that score in %s.", v, where, r.Delta, cfNames(r), where, pathEN),
					fmt.Sprintf("Tu as banni %s dans Audiograft, mais %s lui donne +%d (%s). Audiograft n'en fabriquera jamais, mais %s peut en télécharger de lui-même : pense à baisser ce score dans %s.", v, where, r.Delta, cfNames(r), where, pathFR))
			}
		}
	}
	var bestEd *AdvRow
	for i := range rows["edition"] {
		if bestEd == nil || rows["edition"][i].Delta > bestEd.Delta {
			bestEd = &rows["edition"][i]
		}
	}
	if bestEd != nil && bestEd.Delta > 0 {
		add("info", fmt.Sprintf("%s rates the '%s' cut %+d compared with the theatrical cut (%s): Audiograft will take that cut whenever the resulting file gets a higher total %s score (it looks at the whole score, not only this one).", where, bestEd.Value, bestEd.Delta, cfNames(bestEd), where),
			fmt.Sprintf("%s note la version « %s » à %+d par rapport à la version cinéma (%s) : Audiograft la prendra quand le fichier obtenu a un meilleur score %s total (il regarde le score au complet, pas seulement celui-ci).", where, bestEd.Value, bestEd.Delta, cfNames(bestEd), where))
	}
	for _, c := range wished {
		r := row("audio", c)
		if r == nil {
			continue
		}
		if r.Delta < 0 {
			add("warn", fmt.Sprintf("You want %s audio, but %s lowers the score by %d for it (%s). Set that score to a positive value in %s.", c, where, -r.Delta, cfNames(r), pathEN),
				fmt.Sprintf("Tu veux de l'audio %s, mais %s baisse le score de %d pour lui (%s). Mets ce score à une valeur positive dans %s.", c, where, -r.Delta, cfNames(r), pathFR))
		} else if r.Delta == 0 {
			add("info", fmt.Sprintf("You want %s audio, but no custom format of this profile rewards it, so %s cannot tell a file with %s from one without. Optional: add a custom format for it and give it a positive score.", c, where, c),
				fmt.Sprintf("Tu veux de l'audio %s, mais aucun format personnalisé de ce profil ne le récompense : %s ne voit pas la différence. Facultatif : ajoute un format personnalisé pour lui avec un score positif.", c, where))
		}
	}
	if bestMenu != nil && bestAny != nil && bestMenu.Score < bestAny.Score {
		add("info", fmt.Sprintf("The best score a file can reach under your menu is %d; the profile alone would give up to %d (%s). The gap comes from your menu's choices, which is fine if you want it that way.", bestMenu.Score, bestAny.Score, bestAny.Title),
			fmt.Sprintf("Le meilleur score possible avec ton menu est %d ; le profil seul irait jusqu'à %d (%s). L'écart vient des choix de ton menu, ce qui est normal si c'est voulu.", bestMenu.Score, bestAny.Score, bestAny.Title))
	}
	if bestMenu != nil && sum.MinScore != 0 && bestMenu.Score < sum.MinScore {
		add("warn", fmt.Sprintf("No file made under your menu can reach this profile's minimum score (%d); %s would reject it. Lower the minimum or raise the scores in %s.", sum.MinScore, where, pathEN),
			fmt.Sprintf("Aucun fichier fait avec ton menu ne peut atteindre le score minimum du profil (%d) ; %s le rejetterait. Baisse le minimum ou monte les scores dans %s.", sum.MinScore, where, pathFR))
	}
	if bestMenu != nil && sum.CutoffScore != 0 && bestMenu.Score < sum.CutoffScore && sum.UpgradeAllowed {
		add("warn", fmt.Sprintf("The profile wants a custom-format score of %d before it stops looking for upgrades, but your menu can reach at most %d: %s will keep trying to replace your files. Lower the cutoff score or raise the scores in %s (Audiograft's protection can also un-monitor titles).", sum.CutoffScore, bestMenu.Score, where, pathEN),
			fmt.Sprintf("Le profil veut un score de %d avant d'arrêter de chercher des améliorations, mais ton menu ne peut dépasser %d : %s va continuer à vouloir remplacer tes fichiers. Baisse le score de coupure ou monte les scores dans %s (la protection d'Audiograft peut aussi arrêter la surveillance).", sum.CutoffScore, bestMenu.Score, where, pathFR))
	}
	if len(advice) == 0 {
		add("info", fmt.Sprintf("Your menu and this %s profile agree: nothing to change.", where), fmt.Sprintf("Ton menu et ce profil %s concordent : rien à changer.", where))
	}
	return &Advice{App: app, Profile: prof, MinScore: sum.MinScore, CutoffScore: sum.CutoffScore, Sample: item.Title,
		Reference: map[string]any{"title": baseT, "score": ref.score}, Groups: rows, BestMenu: bestMenu, BestAny: bestAny, Advice: advice,
		ParseCalls: sc.calls, Time: float64(time.Now().UnixNano()) / 1e9}
}

var (
	advMu    sync.Mutex
	advCache = map[string]advHit{}
)

type advHit struct {
	t time.Time
	a *Advice
}

// ReportFor is the advice of one profile (cached 10 minutes). The first of the items that Radarr/Sonarr recognise by
// name is the sample.
func (c *Ctx) ReportFor(app string, pid int, items []Item, refresh bool) *Advice {
	cfg := c.Config()
	lang := "en"
	if v, ok := cfg["ui_language"].(string); ok && v != "" {
		lang = v
	}
	pb, _ := json.Marshal(cfg["preferences"])
	key := fmt.Sprintf("%s|%d|%s|%s", app, pid, lang, pb)
	advMu.Lock()
	if h, ok := advCache[key]; ok && !refresh && time.Since(h.t) < 10*time.Minute {
		advMu.Unlock()
		return h.a
	}
	advMu.Unlock()
	a := c.Arr(app)
	sum, err := a.ProfileSummary(pid)
	if err != nil {
		return &Advice{Error: err.Error()}
	}
	fs, _ := a.ProfileFormatScores(pid)
	var P planner.Prefs
	_ = json.Unmarshal(pb, &P)
	rep := &Advice{Error: "no item"}
	for _, it := range items[:min(5, len(items))] {
		rep = Analyse(a, app, sum, fs, it, P, lang)
		if rep.Error == "" {
			break
		}
	}
	advMu.Lock()
	advCache[key] = advHit{time.Now(), rep}
	advMu.Unlock()
	return rep
}

// AdviceAll is the advice for the three most used profiles of each enabled app (slow: many calls to Radarr/Sonarr).
func (c *Ctx) AdviceAll(refresh bool) []*Advice {
	cfg := c.Config()
	var out []*Advice
	for _, app := range []string{"radarr", "sonarr"} {
		if cfg[app] == nil || cfg[app].(map[string]any)["enabled"] != true {
			continue
		}
		by := map[int][]Item{}
		for _, i := range c.DB.ListItems() {
			if i.App == app && i.ProfileID != 0 {
				by[i.ProfileID] = append(by[i.ProfileID], i)
			}
		}
		var pids []int
		for p := range by {
			pids = append(pids, p)
		}
		sort.Slice(pids, func(i, j int) bool {
			if len(by[pids[i]]) != len(by[pids[j]]) {
				return len(by[pids[i]]) > len(by[pids[j]])
			}
			return pids[i] < pids[j]
		})
		for _, p := range pids[:min(3, len(pids))] {
			r := *c.ReportFor(app, p, by[p], refresh)
			r.App, r.Items = app, len(by[p])
			out = append(out, &r)
		}
	}
	return out
}
