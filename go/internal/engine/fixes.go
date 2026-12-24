package engine

import (
	"regexp"
	"strings"
)

type fixRule struct {
	kind string
	rx   *regexp.Regexp
	only string
}

// The first rule that matches wins (same list as fixes.py).
var fixRules = []fixRule{
	{"path", regexp.MustCompile(`file not found|cannot open it|check path mapping|folder is shared`), ""},
	{"space", regexp.MustCompile(`disk space|free disk`), ""},
	{"changed", regexp.MustCompile(`changed since the plan`), ""},
	{"verify", regexp.MustCompile(`verification failed`), ""},
	{"score", regexp.MustCompile(`rated .* lower|would be rated`), ""},
	{"network", regexp.MustCompile(`connection|does not answer|no answer for this one yet|timed out|timeout|refused|no answer|max retries|unreachable|name or service|http 5\d\d|bad gateway` +
		`|could not start the download|did not appear|did not show up|login|forbidden|unauthori[sz]ed`), ""},
	{"clients", regexp.MustCompile(`downloads failed in a row|stalled|took too long|sabnzbd|qbittorrent|torrent disappeared|no video file|` +
		`not found in sabnzbd|episode not found inside`), ""},
	{"unsupported", regexp.MustCompile(`.*`), "skipped"},
	{"nothing", regexp.MustCompile(`no suitable|no better|nothing|no version|no combination|no release|not found|none of|every version`), "no_source"},
	{"error", regexp.MustCompile(`.*`), "failed"},
	{"nothing", regexp.MustCompile(`.*`), "no_source"},
}

// FixActions are the buttons offered for each kind of problem.
var FixActions = map[string][]string{
	"path":        {"rescan", "check_paths", "remove"},
	"space":       {"free_space", "retry"},
	"changed":     {"retry"},
	"verify":      {"retry", "fresh", "logs"},
	"score":       {"retry", "ignore"},
	"network":     {"test", "retry"},
	"clients":     {"test", "retry", "fresh"},
	"unsupported": {"scan", "ignore"},
	"nothing":     {"retry", "fresh", "ignore"},
	"error":       {"retry", "logs", "ignore"},
}

// AutoWait is the first wait (seconds) before Audiograft tries a kind of problem again by itself; it doubles each time.
var AutoWait = map[string]int{"space": 900, "network": 600, "changed": 120, "verify": 21600, "clients": 1800, "error": 1800, "path": 3600}

// MaxAuto is how many times Audiograft tries again by itself before giving up.
const MaxAuto = 3

// Fix is the answer of Classify.
type Fix struct {
	Kind    string   `json:"kind"`
	Actions []string `json:"actions"`
	Auto    bool     `json:"auto"`
	Wait    int      `json:"wait"`
}

// Classify says why a file is in the "To fix" group and what can be done (nil for any other file).
func Classify(status, note string) *Fix {
	if status != "no_source" && status != "failed" && status != "skipped" {
		return nil
	}
	if note == leftAlone {
		return nil
	}
	note = strings.ToLower(note)
	kind := "error"
	for _, r := range fixRules {
		if r.only != "" && r.only != status {
			continue
		}
		if r.rx.MatchString(note) {
			kind = r.kind
			break
		}
	}
	w, auto := AutoWait[kind]
	return &Fix{Kind: kind, Actions: append([]string(nil), FixActions[kind]...), Auto: auto, Wait: w}
}

// NextTry is when Audiograft will try this file again by itself (0 = it will not, or it gave up).
func NextTry(it Item, now float64) float64 {
	c := Classify(it.Status, it.Note)
	if c == nil || !c.Auto || it.FailCount >= MaxTries(c.Kind) {
		return 0
	}
	upd := it.Updated
	if upd == 0 {
		upd = now
	}
	n := it.FailCount
	if c.Kind == "verify" { // the quick tries (VerifyQuick) are already used up: from there the wait doubles each time
		n = max(0, n-VerifyQuick)
	}
	return upd + float64(c.Wait)*float64(int(1)<<n)
}

// VerifyQuick is how many times a file whose verification failed is built again at once, with another combination.
const VerifyQuick = 4

// MaxTries is how many tries Audiograft makes by itself for a kind of problem before giving up.
func MaxTries(kind string) int {
	if kind == "verify" {
		return VerifyQuick + 4
	}
	return MaxAuto
}

// VerifyCause says what the failed checks found, from the text of the problems.
func VerifyCause(msg string) string {
	l := strings.ToLower(msg)
	switch {
	case strings.Contains(l, "video data") || strings.Contains(l, "expected"):
		return "video"
	case strings.Contains(l, "align") || strings.Contains(l, "sync") || strings.Contains(l, "offset"):
		return "sync"
	case strings.Contains(l, "dolby") || strings.Contains(l, "hdr") || strings.Contains(l, "atmos") || strings.Contains(l, "flag"):
		return "flags"
	case strings.Contains(l, "audio") || strings.Contains(l, "track"):
		return "audio"
	}
	return "other"
}
