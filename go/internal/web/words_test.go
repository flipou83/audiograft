package web

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Every sentence of the page and of the server exists in the languages it must exist in. The sentences are read from the
// source files themselves, so that one that is added, changed or removed without its translations stops the build.

const pageDir = "../../../web/src"

var pageLangs = []string{"fr", "es", "de", "it", "pt", "nl", "pl", "sv", "ru", "ja", "zh"}

type langFile struct{ UI, Server map[string]string }

func readLang(t *testing.T, code string) langFile {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(pageDir, "lang", code+".json"))
	if err != nil {
		t.Skip("the sources of the page are not here: ", err)
	}
	var f langFile
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatalf("%s.json: %v", code, err)
	}
	return f
}

// ---- the page --------------------------------------------------------------------------------------------------------

// a text written in a source file: said = inside t(...), text = written straight in the page
type written struct {
	where, s   string
	said, text bool
}

// reader cuts a .svelte or .js file into its texts.
type reader struct {
	name string
	s    []rune
	i    int
	out  []written
}

func (r *reader) at(p string) bool {
	if r.i >= len(r.s) {
		panic(r.name + ": a bracket or a quote is not closed")
	}
	return strings.HasPrefix(string(r.s[r.i:min(len(r.s), r.i+len(p))]), p)
}

func (r *reader) add(s string, said, text bool) {
	line := 1 + strings.Count(string(r.s[:min(r.i, len(r.s))]), "\n")
	r.out = append(r.out, written{fmt.Sprintf("%s:%d", r.name, line), s, said, text})
}

func (r *reader) to(end string) {
	for r.i < len(r.s) && !r.at(end) {
		r.i++
	}
	r.i = min(len(r.s), r.i+len([]rune(end)))
}

// code reads JavaScript up to the closing bracket that ends it. said: these are the words of a t(...).
func (r *reader) code(end rune, said bool) {
	prev := "" // the last sign or word: tells a division from a pattern, and a comparison from a text to show
	for r.i < len(r.s) {
		c := r.s[r.i]
		switch {
		case end == 0 && r.at("</script"), c == end:
			return
		case r.at("//"):
			r.to("\n")
			continue
		case r.at("/*"):
			r.to("*/")
			continue
		case c == '\'' || c == '"' || c == '`':
			s := r.quoted(c)
			next := strings.TrimLeft(string(r.s[r.i:min(len(r.s), r.i+6)]), " ")
			compared := strings.HasSuffix(prev, "==") || strings.HasPrefix(next, "==") || strings.HasPrefix(next, "!=")
			r.add(s, said && !compared, false)
			prev = "text"
			continue
		case c == '/' && strings.ContainsAny(prev, "(,=:[!&|?{};>") || c == '/' && (prev == "" || prev == "return"):
			for r.i++; r.i < len(r.s) && r.s[r.i] != '/'; r.i++ {
				if r.s[r.i] == '\\' {
					r.i++
				} else if r.s[r.i] == '[' {
					for ; r.i < len(r.s) && r.s[r.i] != ']'; r.i++ {
						if r.s[r.i] == '\\' {
							r.i++
						}
					}
				}
			}
			r.i++
			prev = "text"
			continue
		case strings.ContainsRune("([{", c):
			r.i++
			r.code(map[rune]rune{'(': ')', '[': ']', '{': '}'}[c], c == '(' && prev == "t" || said && c == '(' && prev != "replace" && !isWord(prev))
			r.i++
			prev = "text"
			continue
		case c == ' ' || c == '\n' || c == '\t':
			r.i++
			continue
		}
		if isWord(string(c)) {
			from := r.i
			for r.i < len(r.s) && isWord(string(r.s[r.i])) {
				r.i++
			}
			prev = string(r.s[from:r.i])
			continue
		}
		if c == '=' && strings.HasSuffix(prev, "=") || c == '=' && prev == "!" {
			prev += "="
		} else {
			prev = string(c)
		}
		r.i++
	}
}

func isWord(s string) bool {
	return s != "" && strings.IndexFunc(s, func(c rune) bool {
		return !(c == '_' || c == '$' || c == '.' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z')
	}) < 0
}

func (r *reader) quoted(q rune) string {
	var b strings.Builder
	for r.i++; r.i < len(r.s) && r.s[r.i] != q; r.i++ {
		if r.s[r.i] == '\\' {
			r.i++
			if r.s[r.i] == 'u' {
				n, _ := strconv.ParseInt(string(r.s[r.i+1:r.i+5]), 16, 32)
				b.WriteRune(rune(n))
				r.i += 4
			} else if r.s[r.i] == 'n' {
				b.WriteRune('\n')
			} else {
				b.WriteRune(r.s[r.i])
			}
			continue
		}
		if q == '`' && r.at("${") {
			r.i += 2
			r.code('}', false)
			b.WriteString("%s")
			continue
		}
		b.WriteRune(r.s[r.i])
	}
	if r.i++; r.i > len(r.s) {
		panic(r.name + ": a quote is not closed, after " + b.String()[:min(b.Len(), 60)])
	}
	return b.String()
}

// shownIn are the attributes a person reads or hears.
var shownIn = map[string]bool{"title": true, "placeholder": true, "aria-label": true, "label": true, "sub": true, "alt": true}

func (r *reader) markup() {
	var text strings.Builder
	flush := func() {
		if s := strings.Join(strings.Fields(text.String()), " "); s != "" {
			r.add(s, false, true)
		}
		text.Reset()
	}
	for r.i < len(r.s) {
		switch {
		case r.at("<!--"):
			r.to("-->")
		case r.at("<style"):
			r.to("</style>")
		case r.at("<script"):
			r.to(">")
			r.code(0, false)
			r.to("</script>")
		case r.at("{/"):
			r.to("}")
			text.WriteString(" ")
		case r.at("{"):
			r.i++
			r.code('}', false)
			r.i++
			text.WriteString(" ")
		case r.at("<"):
			flush()
			r.tag()
		default:
			text.WriteRune(r.s[r.i])
			r.i++
		}
	}
	flush()
}

func (r *reader) tag() {
	name := ""
	for r.i++; r.i < len(r.s) && r.s[r.i] != '>'; {
		switch c := r.s[r.i]; {
		case c == '{':
			r.i++
			r.code('}', false)
			r.i++
		case c == '"':
			var b strings.Builder
			for r.i++; r.i < len(r.s) && r.s[r.i] != '"'; {
				if r.s[r.i] == '{' {
					r.i++
					r.code('}', false)
					r.i++
					continue
				}
				b.WriteRune(r.s[r.i])
				r.i++
			}
			r.i++
			if shownIn[name] {
				r.add(b.String(), name == "label", name != "label") // (label: the parts of the page translate it themselves)
			}
		case isWord(string(c)) || c == '-':
			from := r.i
			for r.i < len(r.s) && (isWord(string(r.s[r.i])) || r.s[r.i] == '-' || r.s[r.i] == ':') {
				r.i++
			}
			name = string(r.s[from:r.i])
		default:
			r.i++
		}
	}
	r.i++
}

func pageTexts(t *testing.T) []written {
	t.Helper()
	var out []written
	err := filepath.WalkDir(pageDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".svelte") && !strings.HasSuffix(p, ".js") {
			return err
		}
		b, err := os.ReadFile(p)
		r := &reader{name: filepath.Base(p), s: []rune(string(b))}
		if strings.HasSuffix(p, ".js") {
			r.code(-1, false)
		} else {
			r.markup()
		}
		out = append(out, r.out...)
		return err
	})
	if err != nil {
		t.Skip("the sources of the page are not here: ", err)
	}
	return out
}

// plain are the texts of the page that are the same in every language: names of programs, formats and examples.
var plain = regexp.MustCompile(`^(Audiograft|AudioGraft|Remux|HDR|ms|Radarr|Sonarr|Prowlarr|SABnzbd|qBittorrent|Bazarr|Tdarr|Jellyfin|Emby|Plex|Seerr|Trakt|Metacritic|Good|Escape|Enter|AbortError|toolsUp|https?:?|https?://.*|//.*|[\w.-]+/[\w./-]+|\./.*|Usenet|Newznab|Torrent|Torznab|Cleanuparr|Maintainerr|Huntarr|Profilarr|TrueHD.*|Dolby .*|DD\+? ?.*|Atmos|Opus|Vorbis|WavPack|Monkey's Audio|DTS.*|Best combination|.*FlareSolverr / Byparr|Radarr ?/ ?Sonarr|\x{a0}?Mbps|(?s:Audiograft could not draw.*)|color:.*|color-mix.*|Content-Type|%s min)$`)

var twoWords = regexp.MustCompile(`[A-Z]?[a-z]+[ '][a-z]{2,}|^[A-Z][a-z]+$`)

// looksSaid: a text of the code that a person would read, not a class, a path or a key.
func looksSaid(s string) bool { return twoWords.MatchString(s) && !plain.MatchString(s) }

func TestPageSentences(t *testing.T) {
	files := map[string]langFile{}
	for _, l := range pageLangs {
		files[l] = readLang(t, l)
	}
	keys := files["fr"].UI
	used := map[string]bool{}
	for _, w := range pageTexts(t) {
		used[w.s] = true
		switch {
		case strings.TrimSpace(w.s) == "" || keys[w.s] != "":
		case w.said && !plain.MatchString(w.s):
			t.Errorf("%s: no French for %q", w.where, w.s)
		case w.text && regexp.MustCompile(`[A-Za-z]{2}`).MatchString(w.s):
			for _, x := range strings.FieldsFunc(w.s, func(r rune) bool { return strings.ContainsRune(":·,()—%…", r) }) {
				if x = strings.TrimSpace(x); regexp.MustCompile(`[A-Za-z]{2}`).MatchString(x) && !plain.MatchString(x) {
					t.Errorf("%s: %q is written in the page without t()", w.where, x)
				}
			}
		case !w.text && looksSaid(w.s) && !strings.HasPrefix(w.where, "i18n.") && !strings.HasPrefix(w.s, "<svg "): // (the names of the languages; see TestCodes)
			t.Errorf("%s: %q is not in the language files (or, if nobody reads it, add it to `plain`)", w.where, w.s)
		}
	}
	for _, s := range serverTexts(t) { // some words of the server are given to t() as they are
		used[s.s] = true
	}
	marks := regexp.MustCompile(`\{\w+\}`)
	for _, l := range pageLangs {
		for k, v := range files[l].UI {
			if !used[k] {
				t.Errorf("%s: %q is used nowhere", l, k)
			}
			if _, ok := keys[k]; !ok {
				t.Errorf("%s: %q is not in fr.json", l, k)
			}
			if strings.TrimSpace(v) == "" || strings.Count(v, "|") > 2 {
				t.Errorf("%s: %q is empty or has too many forms", l, k)
			}
			want := marks.FindAllString(strings.Split(k, "|")[0], -1)
			slices.Sort(want)
			for _, form := range strings.Split(v, "|") {
				if got := marks.FindAllString(form, -1); !sameWords(got, want) {
					t.Errorf("%s: %q holds %v, its translation %v", l, k, want, got)
				}
			}
		}
		for k := range keys {
			if _, ok := files[l].UI[k]; !ok {
				t.Errorf("%s: %q is missing", l, k)
			}
		}
	}
	for k := range keys {
		if strings.ContainsAny(strings.ReplaceAll(k, "Québec", ""), "àâçéèêëîïôûùœ«»") {
			t.Errorf("the key %q is not English", k)
		}
	}
}

func sameWords(got, sorted []string) bool {
	got = slices.Clone(got)
	slices.Sort(got)
	return slices.Equal(got, sorted)
}

// ---- the server ------------------------------------------------------------------------------------------------------

type goText struct{ where, call, fn, s string }

func callName(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return callName(x.X) + "." + x.Sel.Name
	case *ast.CallExpr:
		return callName(x.Fun) + "()"
	}
	return "?"
}

// pattern is a sentence put together with +, with %s for what is worked out.
func pattern(e ast.Expr) (s string, text bool) {
	switch x := e.(type) {
	case *ast.BasicLit:
		if x.Kind == token.STRING {
			s, _ = strconv.Unquote(x.Value)
			return s, true
		}
	case *ast.ParenExpr:
		return pattern(x.X)
	case *ast.BinaryExpr:
		if x.Op == token.ADD {
			a, ta := pattern(x.X)
			b, tb := pattern(x.Y)
			return a + b, ta || tb
		}
	case *ast.CallExpr:
		if callName(x.Fun) == "fmt.Sprintf" && len(x.Args) > 0 {
			return pattern(x.Args[0])
		}
	}
	return "%s", false
}

// serverTexts reads every text of the Go sources, with the call it is given to.
func serverTexts(t *testing.T) []goText {
	t.Helper()
	var out []goText
	fs := token.NewFileSet()
	err := filepath.WalkDir("../..", func(p string, d os.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return err
		}
		f, err := parser.ParseFile(fs, p, nil, 0)
		if err != nil {
			return err
		}
		var walk func(n ast.Node, call, fn string)
		walk = func(n ast.Node, call, fn string) {
			ast.Inspect(n, func(c ast.Node) bool {
				if c == n || c == nil {
					return true
				}
				switch x := c.(type) {
				case *ast.ImportSpec, *ast.Field:
					return false
				case *ast.FuncDecl:
					if x.Body != nil {
						walk(x.Body, "", x.Name.Name)
					}
					return false
				case *ast.CallExpr:
					name := callName(x.Fun)
					if name == "fmt.Sprintf" {
						name = call
						if s, ok := pattern(x); ok {
							out = append(out, goText{fs.Position(x.Pos()).String(), call, fn, s})
						}
					}
					walk(x.Fun, call, fn)
					for i, a := range x.Args {
						if i == 0 && callName(x.Fun) == "fmt.Sprintf" {
							continue
						}
						walk(&ast.ExprStmt{X: a}, name, fn)
					}
					return false
				case *ast.BinaryExpr:
					if x.Op == token.EQL || x.Op == token.NEQ {
						walk(x.X, "==", fn)
						walk(x.Y, "==", fn)
						return false
					}
					if s, ok := pattern(x); ok && x.Op == token.ADD {
						out = append(out, goText{fs.Position(x.Pos()).String(), call, fn, s})
						ast.Inspect(x, func(a ast.Node) bool { // what is worked out may hold texts of its own
							if ca, ok := a.(*ast.CallExpr); ok && callName(ca.Fun) != "fmt.Sprintf" {
								walk(&ast.ExprStmt{X: ca}, call, fn)
								return false
							}
							return true
						})
						return false
					}
				case *ast.CaseClause:
					for _, a := range x.List {
						walk(&ast.ExprStmt{X: a}, "==", fn)
					}
					for _, b := range x.Body {
						walk(&ast.BlockStmt{List: []ast.Stmt{b}}, call, fn)
					}
					return false
				case *ast.BasicLit:
					if s, ok := pattern(x); ok {
						out = append(out, goText{fs.Position(x.Pos()).String(), call, fn, s})
					}
				}
				return true
			})
		}
		walk(f, "", "")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// told says whether a sentence of the server is known in a language, the way web/src/lib/server.js looks for it.
type told struct {
	exact    map[string]bool
	patterns []*regexp.Regexp
}

var verb = regexp.MustCompile(`%%|%[+#]?\.?\d*[dfsvqwxgT]`)

func newTold(f langFile) *told {
	w := &told{exact: map[string]bool{}}
	for k := range f.UI { // the page also gives the words of the server to t()
		w.exact[k] = true
	}
	for k := range f.Server {
		re, fixed, last, vars := "^", 0, 0, false
		for _, m := range verb.FindAllStringIndex(k, -1) {
			re += regexp.QuoteMeta(k[last:m[0]])
			fixed += m[0] - last
			switch v := k[m[0]:m[1]]; {
			case v == "%%":
				re += "%"
			case strings.HasSuffix(v, "d"):
				re, vars = re+`[+-]?\d+`, true
			case strings.HasSuffix(v, "f"):
				re, vars = re+`[+-]?\d+(\.\d+)?`, true
			default:
				re, vars = re+`(?s:.*?)`, true
			}
			last = m[1]
		}
		fixed += len(k) - last
		if !vars {
			w.exact[strings.ReplaceAll(k, "%%", "%")] = true
		} else if fixed >= 3 {
			w.patterns = append(w.patterns, regexp.MustCompile(re+regexp.QuoteMeta(k[last:])+"$"))
		}
	}
	return w
}

var (
	leadSign = regexp.MustCompile(`^\s*(?:[•·→✓✗-]\s+)?`)
	filled   = regexp.MustCompile(`^Zq\d*$`)
	prose    = regexp.MustCompile(`[A-Za-z][a-z',]+ [a-zA-Z][a-z']+`)
	before   = regexp.MustCompile(`^([^:]{2,60}): ((?s:.+))$`)
)

// sample writes something in the place of each %s and %d.
func sample(s string) string {
	n := 0
	return verb.ReplaceAllStringFunc(s, func(v string) string {
		n++
		switch v[len(v)-1] {
		case '%':
			return "%"
		case 'd', 'x':
			return strconv.Itoa(6 + n)
		case 'f', 'g':
			return strconv.Itoa(6+n) + ".5"
		}
		return "Zq" + strconv.Itoa(n)
	})
}

func (w *told) knows(s string) bool {
	s = strings.TrimSpace(leadSign.ReplaceAllString(s, ""))
	if s == "" || filled.MatchString(s) || !prose.MatchString(s) || w.exact[s] || w.exact[strings.TrimSuffix(s, ".")] {
		return true
	}
	for _, re := range w.patterns {
		if re.MatchString(s) || strings.HasSuffix(s, ".") && re.MatchString(strings.TrimSuffix(s, ".")) {
			return true
		}
	}
	for _, sep := range []string{" | ", " · ", "; ", " — "} {
		if l := strings.Split(s, sep); len(l) > 1 && !slices.ContainsFunc(l, func(x string) bool { return !w.knows(x) }) {
			return true
		}
	}
	m := before.FindStringSubmatch(s)
	return m != nil && w.knows(m[1]) && w.knows(m[2])
}

// notRead are the calls and the functions whose texts nobody reads on the page: settings, requests, comparisons, the log of
// the container, and the reports written in English for whoever repairs the program.
var (
	notRead = regexp.MustCompile(`^(==|config\.|mux\.HandleFunc|strings\.|log\.|fmt\.Fprint|b\.Write|sb\.Write|x\.WriteString|c\.DB\.q|d\.|s\.db\.|s\.count|rx|bnd|flag\.|panic|regexp\.|exec\.|filepath\.|http\.|h\.Set|saysAny|run$|os\.|pr\.Search|c\.inTheirWords|r\.Header)`)
	reports = regexp.MustCompile(`^(\w*Text|text|getReport|journal|verifyForensics|soundPlaces|lookReason|StreamFacts|Unreadable|ComparePackets|migrate|ShowTrouble|EnsureMark|putBonus|explainPlan|StandardName|problem|readTrouble)$`)
	query   = regexp.MustCompile(`(?i)^\s*(select|insert|update \w+ set|delete from|create|alter|pragma)\b| WHERE |^sqlite`)
	// parts of sentences, known only once put together, and words that are looked for in the answers of other programs
	parts = regexp.MustCompile(`^( \(moved|, raised to| and stays under|, Radarr/Sonarr score|; %d download|Bazarr: %d %s|^(Prime Video|James Bond|Wes Anderson|Rotten Tomatoes)$|None None|fr en$| \(updated copy)`)
	// the lists of the words that Radarr, Sonarr and ffmpeg use
	lists = regexp.MustCompile(`engine/queue\.go|media/progress\.go`)
)

func TestServerSentences(t *testing.T) {
	fr := newTold(readLang(t, "fr"))
	for _, x := range serverTexts(t) {
		if notRead.MatchString(x.call) || reports.MatchString(x.fn) || query.MatchString(x.s) || parts.MatchString(x.s) || x.fn == "" && lists.MatchString(x.where) {
			continue
		}
		for _, l := range strings.Split(x.s, "\n") {
			if prose.MatchString(verb.ReplaceAllString(l, "#")) && !fr.knows(sample(l)) {
				t.Errorf("%s: no French for %q (told by %s)", x.where, l, x.call)
			}
		}
	}
	mark := regexp.MustCompile(`\{(\d+)(\|[^}]*)?\}`)
	for _, l := range pageLangs {
		for k, v := range readLang(t, l).Server {
			want := len(verb.FindAllString(strings.ReplaceAll(k, "%%", ""), -1))
			seen := map[string]bool{}
			for _, m := range mark.FindAllStringSubmatch(v, -1) {
				if seen[m[1]] = true; m[1] > strconv.Itoa(want) && want < 10 {
					t.Errorf("%s: %q has %d places, its translation asks for %s", l, k, want, m[0])
				}
			}
			for i := 1; i <= want; i++ {
				if !seen[strconv.Itoa(i)] && !strings.HasPrefix(k, "%s: this file") {
					t.Errorf("%s: the translation of %q leaves out {%d}", l, k, i)
				}
			}
		}
	}
}

// A component that uses a word of i18n.svelte.js without importing it only fails once it is shown.
func TestWordsAreImported(t *testing.T) {
	use := regexp.MustCompile(`\{colon\}|\+ colon\b|\bcolon \+|[{( ]code\([a-z]+\.|[^.\w]dec\(|[^.\w]unit\('`)
	from := regexp.MustCompile(`import \{([^}]*)\} from '\.(?:/lib)?/i18n\.svelte\.js'`)
	list, _ := filepath.Glob(pageDir + "/lib/*.svelte")
	for _, f := range list {
		b, _ := os.ReadFile(f)
		has := ""
		if m := from.FindSubmatch(b); m != nil {
			has = string(m[1]) + " "
		}
		for _, u := range use.FindAllString(string(b), -1) {
			if name := regexp.MustCompile(`[a-z]+`).FindString(u); !regexp.MustCompile(`\b` + name + `\b`).MatchString(has) {
				t.Errorf("%s uses %s without importing it", filepath.Base(f), name)
			}
		}
	}
}

// Every state, event and kind of work that the server names by a code has its words in the page.
func TestCodes(t *testing.T) {
	read := func(p string) string {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Skip(err)
		}
		return string(b)
	}
	module, tools := read(pageDir+"/lib/i18n.svelte.js"), read(pageDir+"/lib/Tools.svelte")
	fr := readLang(t, "fr").UI
	codes := map[string]string{}
	for _, m := range regexp.MustCompile(`(\w+): '([^']+)'`).FindAllStringSubmatch(module[strings.Index(module, "const CODES"):strings.Index(module, "export const code")], -1) {
		codes[m[1]] = m[2]
		if fr[m[2]] == "" {
			t.Errorf("no French for %q", m[2])
		}
	}
	event := regexp.MustCompile(`AddHistory\((?:[^",]|"[^"]+")+, "(\w+)"`)
	state := regexp.MustCompile(`"status": "(\w+)"`)
	kind := regexp.MustCompile(`(?:Submit\(|AddTiming\()"([\w:]+)"`)
	files, _ := filepath.Glob("../engine/*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		for _, m := range append(event.FindAllStringSubmatch(read(f), -1), state.FindAllStringSubmatch(read(f), -1)...) {
			if codes[m[1]] == "" && m[1] != "released" && m[1] != "completed" { // (the states of a download, not of a file)
				t.Errorf("%s: the page has no words for %q (CODES in i18n.svelte.js)", f, m[1])
			}
		}
		for _, m := range kind.FindAllStringSubmatch(read(f), -1) {
			k := m[1]
			if !strings.Contains(k, ":") {
				k = "job:" + k
			}
			if k != "job:" && !strings.HasSuffix(k, ":") && !strings.Contains(tools, "'"+k+"'") {
				t.Errorf("%s: the page has no words for the time spent on %q (PHASES in Tools.svelte)", f, k)
			}
		}
	}
}

// The French of the page: "tu", one word for one thing, and its own signs.
func TestFrenchWords(t *testing.T) {
	f := readLang(t, "fr")
	refused := map[string]*regexp.Regexp{
		"’ is written '":             regexp.MustCompile(`’`),
		"the page says tu":           regexp.MustCompile(`(?i)\b(vous|votre|vos|veuillez|cliquez|appuyez)\b`),
		"de nouveau":                 regexp.MustCompile(`(?i)à nouveau`),
		"puce graphique":             regexp.MustCompile(`(?i)cartes? (vidéo|graphique)`),
		"supprimer":                  regexp.MustCompile(`(?i)effac`),
		"retirer":                    regexp.MustCompile(`(?i)enlev`),
		"vérification":               regexp.MustCompile(`(?i)contrôle`),
		"logiciel de téléchargement": regexp.MustCompile(`(?i)téléchargeur`),
		"format personnalisé":        regexp.MustCompile(`(?i)custom.format`),
		"appuyer (it is a phone)":    regexp.MustCompile(`(?i)\bcliqu`),
		"a space goes before : ; ! ? » and after «": regexp.MustCompile(`[a-zà-ü)][;!?»]|[a-zà-ü)]:(\s|$)|«\S|  `),
	}
	for _, m := range []map[string]string{f.UI, f.Server} {
		for k, v := range m {
			v = regexp.MustCompile(`« Upgrade[^»]*»|https?:\S+`).ReplaceAllString(v, "x")
			for why, re := range refused {
				if re.MatchString(v) {
					t.Errorf("%q: %s (%s)", v, why, k)
				}
			}
		}
	}
}

// ---- the names -------------------------------------------------------------------------------------------------------

var (
	reGiven   = regexp.MustCompile(`export (?:async )?(?:const|let|function) (\w+)`)
	reQuoted  = regexp.MustCompile(`'(?:\\.|[^'\\\n])*'|"(?:\\.|[^"\\\n])*"`)
	reComment = regexp.MustCompile(`(?m)(?:^|\s)//.*$|(?s:<!--.*?-->|/\*.*?\*/|<style>.*?</style>)`)
	reImport  = regexp.MustCompile(`import\s[^;]*;`)
)

// A function of another file that is used without being imported only fails once that part of the page is opened: the build
// says nothing. (2.74 closed the card of the sounds that way.)
func TestWhatThePageUsesIsImported(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join(pageDir, "lib", "*"))
	more, _ := filepath.Glob(filepath.Join(pageDir, "*.*"))
	given, texts := map[string]string{}, map[string]string{}
	for _, f := range append(files, more...) {
		b, err := os.ReadFile(f)
		if err != nil || !strings.HasSuffix(f, ".js") && !strings.HasSuffix(f, ".svelte") {
			continue
		}
		s := string(b)
		for _, m := range reGiven.FindAllStringSubmatch(s, -1) {
			if strings.HasSuffix(f, ".js") {
				given[m[1]] = f
			}
		}
		texts[f] = s
	}
	if len(given) == 0 {
		t.Skip("the sources of the page are not here")
	}
	for f, s := range texts {
		imports := strings.Join(reImport.FindAllString(s, -1), " ")
		code := reQuoted.ReplaceAllString(reComment.ReplaceAllString(reImport.ReplaceAllString(s, ""), " "), "''")
		for name, from := range given {
			word := regexp.MustCompile(`\b` + name + `\b`)
			if from == f || word.MatchString(imports) || !regexp.MustCompile(`(?:^|[^\w.$-])`+name+`\(`).MatchString(code) {
				continue
			}
			if !regexp.MustCompile(`(?:const|let|function|snippet) (?:[{\[][^}\]]*)?` + name + `\b|[({,] ?` + name + `\b[^;\n]{0,80}(?:=>|\$props)|, ` + name + ` = `).MatchString(code) {
				t.Errorf("%s uses %s of %s without importing it", filepath.Base(f), name, filepath.Base(from))
			}
		}
	}
}
