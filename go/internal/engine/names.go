//go:build cgo

package engine

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Is this name the one of that film? The same title is written in many ways: accents, apostrophes, "&", dots, a year.
// The announcements of the indexers, the downloads to import by hand and the library are compared here, and only here.

var (
	reItemYear  = regexp.MustCompile(`^(.*?)\s*\((\d{4})\)$`)
	reItemEp    = regexp.MustCompile(`^(.*?)\s+(S\d+E\d+)$`)
	reNewsYear  = regexp.MustCompile(`(?:19|20)\d{2}`)
	reNewsEp    = regexp.MustCompile(`(?i)^(.+?)[ ._\-\[(]+(S\d{1,4}E\d{1,5})(?:[^0-9]|$)`)
	reTechWord  = regexp.MustCompile(`(?i)[ ._\-\[(](?:\d{3,4}p|4k|uhd|bluray|blu-ray|bdrip|brrip|web|web-?dl|webrip|dvdrip|hdtv|remux|multi|french|truefrench|vff|vfq|vostfr|english|x26[45]|h\.?26[45]|hevc|av1|proper|repack)(?:[ ._\-\])]|$)`)
	reTrailYear = regexp.MustCompile(` (?:19|20)\d{2}$`)
)

var oneAsTwo = strings.NewReplacer("'", "", "’", "", "&", " and ", "œ", "oe", "æ", "ae", "ß", "ss", "ø", "o", "ł", "l", "đ", "d", "ð", "d", "þ", "th")

// newsName keeps the letters and the digits, one space between the words: "Spider-Man: No Way Home" = "spider man no way home".
func newsName(s string) string {
	var b strings.Builder
	gap := false
	for _, r := range oneAsTwo.Replace(strings.ToLower(s)) {
		if r = plainLetter(r); unicode.IsLetter(r) || unicode.IsDigit(r) {
			if gap && b.Len() > 0 {
				b.WriteByte(' ')
			}
			b.WriteRune(r)
			gap = false
		} else {
			gap = true
		}
	}
	return b.String()
}

// nameKey is what two writings of a title have in common: no space, no "and". "L'Année dernière" = "L.Annee.Derniere",
// "Fast & Furious" = "Fast.Furious".
func nameKey(s string) string {
	words := strings.Fields(newsName(s))
	kept := slices.DeleteFunc(slices.Clone(words), func(w string) bool { return w == "and" || w == "et" })
	if len(kept) == 0 {
		kept = words
	}
	return strings.Join(kept, "")
}

// bothKeys are the keys of a name, with the year it may end with and without it.
func bothKeys(s string) (out []string) {
	n := newsName(s)
	if out = append(out, nameKey(n)); reTrailYear.MatchString(n) {
		out = append(out, nameKey(reTrailYear.ReplaceAllString(n, "")))
	}
	return out
}

func plainLetter(r rune) rune {
	const from, to = "àâäáãåçéèêëíìîïñóòôöõúùûüýÿ", "aaaaaaceeeeiiiinooooouuuuyy"
	i := 0
	for _, f := range from {
		if f == r {
			return rune(to[i])
		}
		i++
	}
	return r
}

func epKey(ep string) string {
	var s, e int
	_, _ = fmt.Sscanf(strings.ToUpper(ep), "S%dE%d", &s, &e)
	return fmt.Sprintf("|s%de%d", s, e)
}

// newsKeysOf are the ways a file of the library may be announced; newsKeysIn those a name may be about.
func newsKeysOf(it Item) []string {
	if it.App == "sonarr" {
		m := reItemEp.FindStringSubmatch(it.Title)
		if m == nil {
			return nil
		}
		var out []string
		for _, k := range bothKeys(m[1]) {
			out = append(out, k+epKey(m[2]))
		}
		return out
	}
	if m := reItemYear.FindStringSubmatch(it.Title); m != nil {
		return []string{nameKey(m[1]) + "|" + m[2]}
	}
	return nil
}

func newsKeysIn(title string) (out []string) {
	if m := reNewsEp.FindStringSubmatch(title); m != nil {
		for _, k := range bothKeys(m[1]) {
			out = append(out, k+epKey(m[2]))
		}
		return out
	}
	digit := func(i int) bool { return i >= 0 && i < len(title) && title[i] >= '0' && title[i] <= '9' }
	for _, m := range reNewsYear.FindAllStringIndex(title, -1) { // a title may hold a year of its own ("Blade Runner 2049")
		if digit(m[0]-1) || digit(m[1]) || strings.HasPrefix(title[m[1]:], "p") {
			continue
		}
		if n := nameKey(title[:m[0]]); n != "" {
			out = append(out, n+"|"+title[m[0]:m[1]])
		}
	}
	return out
}

// titlesOf are all the names a film or a series is known by.
func titlesOf(owner map[string]any) map[string]bool {
	out := map[string]bool{}
	add := func(s string) {
		for _, k := range bothKeys(s) {
			out[k] = true
		}
	}
	add(jstr(owner, "title"))
	add(jstr(owner, "originalTitle"))
	l, _ := owner["alternateTitles"].([]any)
	for _, x := range l {
		if m, ok := x.(map[string]any); ok {
			add(jstr(m, "title"))
		}
	}
	delete(out, "")
	return out
}

var reChannel = regexp.MustCompile(`(?i)^(bbc|itv|pbs|nhk|arte)[ ._-]+`)

func cutChannel(name string) (string, bool) {
	at := reChannel.FindStringIndex(name)
	if at == nil {
		return name, false
	}
	return name[at[1]:], true
}

// romaji: the same Japanese title is written in several ways in our letters ("Jouheki", "Jyouheki", "Joheki").
var romaji = strings.NewReplacer("jy", "j", "ou", "o", "oo", "o", "uu", "u")

// nameSays compares a name with a film: 1 = it is this one, -1 = it is another one, 0 = it does not say.
func nameSays(app string, owner map[string]any, name string) int {
	titles := titlesOf(owner)
	keys := newsKeysIn(name)
	if len(titles) == 0 {
		return 0
	}
	if len(keys) == 0 { // no year, no episode: only a name that is exactly the title says something
		if at := reTechWord.FindStringIndex(name); app == "radarr" && at != nil && titles[nameKey(name[:at[0]])] {
			return 1
		}
		return 0
	}
	if app == "sonarr" { // releases leave out the subtitle of a series, or put the channel before its name
		for _, t := range []string{jstr(owner, "title"), jstr(owner, "originalTitle")} {
			if head, _, cut := strings.Cut(t, ": "); cut && len(strings.Fields(head)) >= 3 {
				for _, k := range bothKeys(head) {
					titles[k] = true
				}
			}
		}
		if rest, found := cutChannel(name); found && nameSays(app, owner, rest) == 1 {
			return 1
		}
	}
	if app == "sonarr" {
		for t := range titles {
			for _, k := range keys {
				if n, _, _ := strings.Cut(k, "|"); len(n) >= 10 && romaji.Replace(n) == romaji.Replace(t) {
					return 1
				}
			}
		}
	}
	for _, k := range keys {
		n, rest, _ := strings.Cut(k, "|")
		if !titles[n] {
			continue
		}
		if app == "sonarr" {
			return 1 // the episode itself is compared apart
		}
		y, _ := strconv.Atoi(rest)
		if d := y - jint(owner, "year"); d >= -1 && d <= 1 {
			return 1
		}
	}
	return -1
}
