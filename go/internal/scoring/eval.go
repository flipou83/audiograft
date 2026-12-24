package scoring

import (
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// Release is what is known about a release when scoring it. Nil fields mean "not known".
type Release struct {
	Title     string
	Size      *int64
	Languages []string // nil = unknown
	Flags     *int
}

// Score is the local answer.
type Score struct {
	Score   int
	Formats []string
}

// ---------------------------------------------------------------- reading a release name
var sources = map[string]map[string]int{
	"radarr": {"cam": 1, "telesync": 2, "telecine": 3, "workprint": 4, "dvd": 5, "tv": 6, "webdl": 7, "webrip": 8, "bluray": 9},
	"sonarr": {"tv": 1, "webdl": 3, "webrip": 4, "dvd": 5, "bluray": 6, "remux": 7},
}

// bounded is a pattern with Python-style "not preceded / not followed by a letter" checks, which Go's regexp lacks.
// Both neighbours are matched as ordinary characters (or the start / end of the text), in one single search.
type bounded struct{ re *regexp.Regexp }

// bnd builds such a pattern: lead / trail ask for the check before / after, cls names the characters that must NOT be
// adjacent ("a-z" or "a-z0-9", upper case included).
func bnd(pat string, lead, trail bool, cls string) bounded {
	p := `(?:` + pat + `)`
	if lead {
		p = `(?:^|[^` + cls + `])` + p
	}
	if trail {
		p += `(?:$|[^` + cls + `])`
	}
	return bounded{re: regexp.MustCompile(`(?i)` + p)}
}

func anyOf(s string, alts ...bounded) bool {
	for _, a := range alts {
		if a.re.MatchString(s) {
			return true
		}
	}
	return false
}

var (
	mRemux    = []bounded{bnd(`remux`, true, true, "a-z")}
	mBrDisk   = []bounded{bnd(`bdmv|bd[ .-]?iso|complete[ .-]?(uhd[ .-]?)?blu[ .-]?ray`, false, false, "a-z"), bnd(`br[ .-]?disk`, true, false, "a-z")}
	mScreener = []bounded{bnd(`(dvd)?scr(eener)?`, true, true, "a-z")}
	mRawHD    = []bounded{bnd(`rawhd`, true, true, "a-z")}
	mWebRip   = []bounded{bnd(`web[ .-]?rip`, false, false, "a-z")}
	mWeb      = []bounded{bnd(`web[ .-]?(dl)?`, false, true, "a-z"), bnd(`(amzn|nf|dsnp|atvp|hmax|max)`, true, true, "a-z")}
	mBluray   = []bounded{bnd(`blu[ .-]?ray`, false, false, "a-z"), bnd(`(bd|br)[ .-]?(rip|remux)`, true, false, "a-z"),
		bnd(`bdrip|brrip`, false, false, "a-z"), bnd(`bd`, true, true, "a-z")}
	mTV     = []bounded{bnd(`hdtv|pdtv|dsr|tvrip`, false, false, "a-z")}
	mDVD    = []bounded{bnd(`dvd`, false, false, "a-z")}
	mCam    = []bounded{bnd(`(hd)?cam`, true, true, "a-z")}
	mTS     = []bounded{bnd(`(hd)?(ts|telesync)`, true, true, "a-z")}
	mTC     = []bounded{bnd(`(hd)?tc`, true, false, "a-z"), bnd(`telecine`, false, false, "a-z")}
	res2160 = []bounded{bnd(`2160p`, false, false, "a-z"), bnd(`4k`, true, false, "a-z"), bnd(`uhd`, true, true, "a-z")}
	groupRx = regexp.MustCompile(`-([A-Za-z0-9@_.]+?)(?:\[[^\]]*\])?(?:\.(?:mkv|mp4|avi))?$`)
)

func source(title, app string) (src *int, mod int) {
	low := strings.ReplaceAll(strings.ToLower(title), "_", ".")
	switch {
	case anyOf(low, mRemux...):
		mod = 5
	case anyOf(low, mBrDisk...):
		mod = 4
	case anyOf(low, mScreener...):
		mod = 2
	case anyOf(low, mRawHD...):
		mod = 3
	}
	var s string
	switch {
	case anyOf(low, mWebRip...):
		s = "webrip"
	case anyOf(low, mWeb...):
		s = "webdl"
	case mod == 5 && app == "sonarr":
		s = "remux"
	case anyOf(low, mBluray...):
		s = "bluray"
	case anyOf(low, mTV...):
		s = "tv"
	case anyOf(low, mDVD...):
		s = "dvd"
	case anyOf(low, mCam...):
		s = "cam"
	case anyOf(low, mTS...):
		s = "telesync"
	case anyOf(low, mTC...):
		s = "telecine"
	default:
		return nil, mod
	}
	v, ok := sources[app][s]
	if !ok {
		return nil, mod
	}
	return &v, mod
}

// lineCounts are the other picture heights a release name can carry (2160p is looked for first).
var lineCounts = []struct {
	rx *regexp.Regexp
	v  int
}{{regexp.MustCompile(`1080[pi]`), 1080}, {regexp.MustCompile(`720p`), 720}, {regexp.MustCompile(`576p`), 576},
	{regexp.MustCompile(`480p`), 480}, {regexp.MustCompile(`540p`), 540}, {regexp.MustCompile(`360p`), 360}}

// resolution is the picture height a release name announces (nil: not said).
func resolution(title string) *int {
	low := strings.ToLower(title)
	if anyOf(low, res2160...) {
		v := 2160
		return &v
	}
	for _, c := range lineCounts {
		if c.rx.MatchString(low) {
			v := c.v
			return &v
		}
	}
	return nil
}

func releaseGroup(t string) string {
	if m := groupRx.FindStringSubmatch(strings.TrimSpace(t)); m != nil {
		return m[1]
	}
	return ""
}

// ---------------------------------------------------------------- rules
var (
	rxCache = map[string]*regexp.Regexp{}
	rxMu    sync.Mutex
)

// compile turns a Radarr/Sonarr (.NET) regular expression into a Go one. Go's engine has no look-around and no
// back-references: such an expression returns nil, and the rule is then "unknown" (Radarr/Sonarr are asked).
func compile(pattern string) *regexp.Regexp {
	rxMu.Lock()
	defer rxMu.Unlock()
	if re, ok := rxCache[pattern]; ok {
		return re
	}
	re, err := regexp.Compile(`(?i)` + pattern)
	if err != nil {
		re = nil
	}
	rxCache[pattern] = re
	return re
}

func toInt(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	case string:
		n, _ := strconv.Atoi(x)
		return n
	}
	return 0
}

func toFloat(v any, def float64) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int:
		return float64(x)
	case string:
		if f, err := strconv.ParseFloat(x, 64); err == nil {
			return f
		}
	}
	return def
}

type evalCtx struct {
	Release
	group    string
	res      *int
	source   *int
	modifier int
	langs    map[string]string
}

// ternary: 1 true, 0 false, -1 unknown
const (
	no      = 0
	yes     = 1
	unknown = -1
)

func b2t(b bool) int {
	if b {
		return yes
	}
	return no
}

func (s Spec) eval(c *evalCtx) int {
	r := unknown
	f := s.Fields
	switch s.Impl {
	case "ReleaseTitleSpecification", "EditionSpecification":
		if re := compile(strVal(f["value"])); re != nil {
			r = b2t(re.MatchString(c.Title))
		}
	case "ReleaseGroupSpecification":
		if re := compile(strVal(f["value"])); re != nil {
			r = b2t(re.MatchString(c.group))
		}
	case "ResolutionSpecification":
		if c.res != nil {
			r = b2t(*c.res == toInt(f["value"]))
		}
	case "SourceSpecification":
		if c.source != nil {
			r = b2t(*c.source == toInt(f["value"]))
		}
	case "QualityModifierSpecification":
		r = b2t(c.modifier == toInt(f["value"]))
	case "SizeSpecification":
		if c.Size != nil {
			gb := float64(*c.Size) / 1073741824
			r = b2t(toFloat(f["min"], 0) <= gb && gb <= toFloat(f["max"], 1e9))
		}
	case "LanguageSpecification":
		if c.Languages != nil {
			if want, ok := c.langs[strconv.Itoa(toInt(f["value"]))]; ok {
				found := false
				for _, l := range c.Languages {
					if strings.EqualFold(l, want) {
						found = true
					}
				}
				r = b2t(found)
				if b, _ := f["exceptLanguage"].(bool); b {
					r = b2t(!found)
				}
			}
		}
	case "IndexerFlagSpecification":
		if c.Flags != nil {
			r = b2t(*c.Flags&toInt(f["value"]) != 0)
		}
	}
	if r == unknown {
		return unknown
	}
	if s.Negate {
		return b2t(r == no)
	}
	return r
}

func strVal(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

// matches: does a custom format apply to this release? Same logic as Radarr/Sonarr: per kind of rule, every
// "required" one must hold and, if there are optional ones, at least one of them.
func (cf Format) matches(c *evalCtx) int {
	groups := map[string][]Spec{}
	var order []string
	for _, s := range cf.Specs {
		if _, ok := groups[s.Impl]; !ok {
			order = append(order, s.Impl)
		}
		groups[s.Impl] = append(groups[s.Impl], s)
	}
	unk := false
	for _, impl := range order {
		var req, opt []int
		bad := false
		for _, s := range groups[impl] {
			v := s.eval(c)
			if v == unknown {
				bad = true
				continue
			}
			if s.Required {
				req = append(req, v)
			} else {
				opt = append(opt, v)
			}
		}
		if bad {
			unk = true
			continue
		}
		for _, v := range req {
			if v == no {
				return no
			}
		}
		if len(opt) > 0 {
			any := false
			for _, v := range opt {
				if v == yes {
					any = true
				}
			}
			if !any {
				return no
			}
		}
	}
	if unk {
		return unknown
	}
	return yes
}

// LocalScore is what Radarr/Sonarr would score this release in this profile, worked out here. ok is false when the
// copy or the profile is missing, or when a rule that earns or costs points cannot be decided from what we have.
func LocalScore(sn *Snapshot, app string, profileID int, r Release) (Score, bool) {
	if sn == nil {
		return Score{}, false
	}
	var prof *Profile
	for i := range sn.Profiles {
		if sn.Profiles[i].ID == profileID {
			prof = &sn.Profiles[i]
		}
	}
	if prof == nil {
		return Score{}, false
	}
	src, mod := source(r.Title, app)
	c := &evalCtx{Release: r, group: releaseGroup(r.Title), res: resolution(r.Title), source: src, modifier: mod, langs: sn.Languages}
	byID := map[string]Format{}
	for _, f := range sn.Formats {
		byID[strconv.Itoa(f.ID)] = f
	}
	ids := make([]string, 0, len(prof.Scores))
	for k := range prof.Scores {
		ids = append(ids, k)
	}
	sortStrings(ids)
	total, names := 0, []string{}
	for _, id := range ids {
		sc := prof.Scores[id]
		cf, ok := byID[id]
		if !ok {
			continue
		}
		switch cf.matches(c) {
		case unknown:
			if sc != 0 {
				return Score{}, false
			}
		case yes:
			names = append(names, cf.Name)
			total += sc
		}
	}
	sortStrings(names)
	return Score{Score: total, Formats: names}, true
}
