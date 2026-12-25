//go:build cgo

package engine

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
	"unicode"

	"github.com/flipou83/audiograft/internal/arr"
	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/langs"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/planner"
	"github.com/flipou83/audiograft/internal/releases"
)

// Looking for a language is done in steps, each one only when the one before found no version that has the language:
//  1. by identifier (IMDb / TMDb / TVDB): the indexers answer whatever the title is called in each country,
//  2. by the other titles of the movie or show (French title, original title) with the year,
//  3. by the same titles with language words added (MULTI, TRUEFRENCH, VFF).
// The ordinary search by the title shown in Radarr/Sonarr always happens first.

type metaHit struct {
	t float64
	m *arr.Meta
}

const metaTTL = 6 * 3600

// itemMeta reads (and keeps for a while) the identifiers and other titles of a movie or show.
func (c *Ctx) itemMeta(item Item) *arr.Meta {
	k := fmt.Sprintf("%s:%d", item.App, item.ArrID)
	if item.App == "sonarr" {
		k = fmt.Sprintf("sonarr:s%d", item.SeriesID)
	}
	if h, ok := c.metaC.Get(k); ok && Now()-h.t < metaTTL {
		return h.m
	}
	m, err := c.Arr(item.App).Meta(item.Arr())
	if err != nil {
		c.Warn(item.Key, "Could not read the identifiers and other titles (%v): the language search will use the title only", err)
		m = &arr.Meta{}
	}
	c.metaC.Set(k, metaHit{Now(), m})
	return m
}

// NeededLanguages are the wanted languages that the current file does not have yet.
// "original" stands for the original language of the film (left out when it is not known).
func NeededLanguages(P planner.Prefs, cur *media.Info, orig string) []string {
	have := map[string]bool{}
	if cur != nil {
		for _, t := range cur.Audio {
			have[langs.Norm(t.Lang)] = true
		}
	}
	var need []string
	for _, n := range wantedLanguages(P, orig) {
		if !have[n] {
			need = append(need, n)
		}
	}
	return need
}

var reFrenchWords = regexp.MustCompile(`(?i)\b(truefrench|french|vf[fqib2]?|vq|vo[fq]|multi)\b`)

// HasNeededLanguage says whether a release looks like it carries one of the wanted languages: Radarr/Sonarr read it
// in the name, the name says MULTI/VFF/TRUEFRENCH..., or the guess made from the name lists it.
func HasNeededLanguage(r Rel, orig string, need []string) bool {
	if len(need) == 0 {
		return false
	}
	want := map[string]bool{}
	for _, n := range need {
		want[n] = true
	}
	for _, l := range r.Languages {
		if strings.EqualFold(l, "original") {
			l = orig
		}
		if want[langs.Norm(l)] {
			return true
		}
	}
	told := releases.AfterTitle(r.Title)
	if want["fra"] && reFrenchWords.MatchString(told) {
		return true
	}
	if m := reMultiWord.FindString(told); m != "" {
		// several languages, not said which: possible, unless Radarr/Sonarr read some and none of them is wanted. DUAL is
		// written in every country (Polish, Turkish, Brazilian...): there, one language read is enough to know
		read := map[string]bool{}
		for _, l := range r.Languages {
			if n := langs.Norm(l); n != "und" && n != langs.Norm(orig) {
				read[n] = true
			}
		}
		return len(read) == 0 || (!strings.EqualFold(m, "dual") && len(read) < 2)
	}
	if len(r.Languages) > 0 {
		return false // read by Radarr/Sonarr: what is not in the list is not announced
	}
	for _, t := range releases.ParseTitle(r.Title, r.Languages, orig, r.CustomFormats).Audio {
		if want[langs.Norm(t.Lang)] {
			return true
		}
	}
	return false
}

// otherTitles are the titles to try after the main one: the original title, then the translations, the ones with
// French letters first; titles in other alphabets are left out, and so is a title that only differs by its case.
func otherTitles(m *arr.Meta, max int) []string {
	norm := func(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }
	seen := map[string]bool{norm(m.Title): true}
	var first, rest []string
	add := func(t string) {
		t = strings.TrimSpace(t)
		if t == "" || seen[norm(t)] || !latin(t) {
			return
		}
		seen[norm(t)] = true
		if hasFrenchLetters(t) {
			first = append(first, t)
		} else {
			rest = append(rest, t)
		}
	}
	add(m.OrigTitle)
	for _, t := range m.Alt {
		add(t)
	}
	out := append(first, rest...)
	if len(out) > max {
		out = out[:max]
	}
	return out
}

func latin(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) && !unicode.Is(unicode.Latin, r) {
			return false
		}
	}
	return true
}

var reFrenchStart = regexp.MustCompile(`(?i)^(la|le|les|l'|un|une|des|du|au|aux)\s`)

// hasFrenchLetters: accents, or a title that starts like a French one ("La Reine des neiges" has no accent at all).
func hasFrenchLetters(s string) bool {
	return strings.ContainsAny(strings.ToLower(s), "éèêëàâçùûîïôœ") || reFrenchStart.MatchString(strings.TrimSpace(s))
}

type tier struct {
	name    string
	queries []string
}

// languageTiers are the extra searches, in the order they are tried.
func languageTiers(item Item, m *arr.Meta) []tier {
	tv := item.App == "sonarr"
	season := 0
	if item.Season != nil {
		season = *item.Season
	}
	var byID []string
	if tv {
		if m.TvdbID != 0 {
			byID = append(byID, fmt.Sprintf("{TvdbId:%d} {Season:%d}", m.TvdbID, season))
		}
		if m.ImdbID != "" {
			byID = append(byID, fmt.Sprintf("{ImdbId:%s} {Season:%d}", m.ImdbID, season))
		}
	} else {
		if m.TmdbID != 0 {
			byID = append(byID, fmt.Sprintf("{TmdbId:%d}", m.TmdbID))
		}
		if m.ImdbID != "" {
			byID = append(byID, fmt.Sprintf("{ImdbId:%s}", m.ImdbID))
		}
	}
	suffix := ""
	if tv {
		suffix = fmt.Sprintf(" S%02d", season)
	} else if m.Year != 0 {
		suffix = fmt.Sprintf(" %d", m.Year)
	}
	var titles []string
	for _, t := range otherTitles(m, 4) {
		titles = append(titles, SearchQuery(t)+suffix)
	}
	var words []string
	main := SearchQuery(m.Title)
	if main == "" {
		main = SearchQuery(strings.TrimSpace(reEpTail.ReplaceAllString(item.Title, "")))
	}
	bases := []string{main + suffix}
	if len(titles) > 0 {
		bases = append(bases, titles[0])
	}
	for _, b := range bases {
		for _, w := range []string{"MULTI", "TRUEFRENCH", "VFF"} {
			words = append(words, b+" "+w)
		}
	}
	return []tier{{"by identifier (IMDb/TMDb/TVDB)", byID}, {"by the other titles", titles}, {"with language words (MULTI, TRUEFRENCH, VFF)", words}}
}

// tierKey names one kept answer: the series and the question (which already carries the season). It must only hold
// values: it once held the season's memory address, so two episodes never shared an answer and the indexers were asked
// again for every episode.
func tierKey(item Item, q string) string { return fmt.Sprintf("%d:%s", item.SeriesID, q) }

// tierAtOnce: how many questions of one step are asked at the same time.
const tierAtOnce = 3

// tierSearch runs the queries of one step and keeps the results that are this movie/episode. For a series the answer
// is kept a while, because the other episodes of the season need the same one.
// enough (may be nil) says whether the answers of the indexers at home already have what is looked for: the sites on
// the Internet, slower and limited, are then not asked at all.
func (c *Ctx) tierSearch(key string, item Item, t tier, enough func([]Rel) bool) []Rel {
	tv := item.App == "sonarr"
	var found []Rel
	// first what is known already and what the indexers at home have, one question after the other...
	type ask struct {
		q, ck   string
		home    []Rel
		homeErr error
		got     []Rel
		err     error
	}
	var asks []*ask
	for _, q := range t.queries {
		ck := tierKey(item, q) + c.protoKey(item)
		if tv {
			if h, ok := c.tierC.Get(ck); ok && Now()-h.t < seasonTTL {
				found = append(found, h.r...)
				continue
			}
		}
		home, _, homeErr := c.askIndexers(key, q, tv, func(ix clients.Indexer) bool { return ix.Local })
		if len(home) > 0 && enough != nil {
			if good := c.matchResults(key, item, home, true); enough(good) {
				c.Logf(key, "Found at home (local indexers) for: %s", q)
				for _, a := range asks {
					found = append(found, a.home...)
				}
				found, asks = append(found, home...), nil
				break
			}
		}
		asks = append(asks, &ask{q: q, ck: ck, home: home, homeErr: homeErr})
	}
	// ...then the sites on the Internet, a few questions at the same time: they are all asked anyway
	var wg sync.WaitGroup
	sem := make(chan struct{}, tierAtOnce)
	for _, a := range asks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			c.Logf(key, "Asking Prowlarr (all indexers) for: %s", a.q)
			a.got, _, a.err = c.askIndexers(key, a.q, tv, func(ix clients.Indexer) bool { return !ix.Local })
		}()
	}
	wg.Wait()
	for _, a := range asks {
		r, err := append(a.home, a.got...), a.err
		if err == nil {
			err = a.homeErr
		}
		if err != nil {
			c.searchStopped(key, err)
		}
		if tv && err == nil {
			c.tierC.Set(a.ck, seasonHit{Now(), r})
		}
		found = append(found, r...)
	}
	if len(found) == 0 {
		return nil
	}
	return c.matchResults(key, item, found, true)
}

// mergeRels adds the new results to the ones already known (same release = same GUID).
func mergeRels(have, more []Rel) []Rel {
	seen := map[string]bool{}
	for _, r := range have {
		seen[r.GUID] = true
	}
	for _, r := range more {
		if !seen[r.GUID] {
			seen[r.GUID] = true
			have = append(have, r)
		}
	}
	return have
}

// WithLanguageTiers completes a first search: when a wanted language is missing from the file and no version found so
// far has it, the next step is tried, and so on until one has it or every step has been tried.
func (c *Ctx) WithLanguageTiers(key string, item Item, rels []Rel, need []string, orig string) []Rel {
	if len(need) == 0 {
		return rels
	}
	if v := config.At(c.Config(), "search.language_tiers"); v != nil && v != true {
		return rels
	}
	can := map[string]bool{}
	for _, p := range c.protocols(item) {
		can[p] = true
	}
	has := func(l []Rel) int {
		n := 0
		for _, r := range l {
			if len(can) > 0 && r.Protocol != "" && !can[r.Protocol] {
				continue // a torrent does not help someone who only downloads from Usenet
			}
			if HasNeededLanguage(r, orig, need) {
				n++
			}
		}
		return n
	}
	if n := has(rels); n > 0 {
		c.Logf(key, "%d versions seem to have the missing language (%s): no extra search needed", n, strings.Join(need, ", "))
		return rels
	}
	meta := c.itemMeta(item)
	for i, t := range languageTiers(item, meta) {
		if len(t.queries) == 0 {
			continue
		}
		c.Logf(key, "No version with %s yet: step %d, %s", strings.Join(need, ", "), i+1, t.name)
		more := c.tierSearch(key, item, t, func(l []Rel) bool { return has(l) > 0 })
		before := len(rels)
		rels = mergeRels(rels, more)
		if n := has(rels); n > 0 {
			c.Logf(key, "Step %d found %d new versions, %d seem to have the missing language: stopping here", i+1, len(rels)-before, n)
			return rels
		}
		c.Logf(key, "Step %d found %d new versions, none with the missing language", i+1, len(rels)-before)
	}
	return rels
}
