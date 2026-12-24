//go:build cgo

package engine

import (
	"fmt"
	"sort"
	"strings"
)

// StageTime is how long one step took for a file.
type StageTime struct {
	Name string  `json:"name"`
	Secs float64 `json:"secs"`
}

// FailView is the last failure of a file, explained.
type FailView struct {
	Note       string   `json:"note"`
	When       float64  `json:"when"`
	Cause      string   `json:"cause"`
	Hypotheses []string `json:"hypotheses,omitempty"`
	TryFirst   []string `json:"try_first,omitempty"`
	Releases   []Rel2   `json:"releases,omitempty"` // the versions that took part in the failed work
}

// Rel2 is a release named in a failure.
type Rel2 struct {
	GUID  string `json:"guid"`
	Title string `json:"title"`
	Avoid bool   `json:"avoided"`
}

// Inspection is everything the card of one file shows: where it is, how long each step took, why it failed, what can be done.
type Inspection struct {
	Item    *Item       `json:"item"`
	Phases  []StageTime `json:"phases"` // prepare, waiting, download, assembly
	Steps   []StageTime `json:"steps"`  // the detail of each step
	Dl      []StageTime `json:"dl"`     // where the download time went: waiting in the downloader's queue, downloading, repair/unpacking
	Failure *FailView   `json:"failure,omitempty"`
	Tries   int         `json:"tries"`
	Flagged bool        `json:"flagged"`
	Actions []string    `json:"actions"`
}

var phaseNames = []struct{ key, name string }{{"prepare", "Preparation"}, {"ready", "Waiting for a download slot"}, {"download", "Download"}, {"assemble", "Assembly"}}

// Flagged is the list of files the person put in the report.
type Flagged struct {
	Key   string  `json:"key"`
	Title string  `json:"title"`
	Note  string  `json:"note"`
	TS    float64 `json:"ts"`
}

func (c *Ctx) FlaggedList() []Flagged {
	var l []Flagged
	_ = c.DB.KVGet("flagged", &l)
	return l
}

// Inspect builds the card of a file.
func (c *Ctx) Inspect(key string) *Inspection {
	it := c.DB.GetItem(key)
	if it == nil {
		return nil
	}
	in := &Inspection{Item: it, Tries: it.FailCount}
	st := c.DB.StageTimes(key)
	for _, p := range phaseNames {
		if v, ok := st[p.key]; ok {
			in.Phases = append(in.Phases, StageTime{p.name, v})
		}
	}
	for _, d := range []struct{ k, n string }{{"dl:queued", "Waiting in the downloader's queue"}, {"dl:download", "Really downloading"},
		{"dl:post", "Repair and unpacking"}, {"dl:analyse", "Analysing the file"}} {
		if v, ok := st[d.k]; ok {
			in.Dl = append(in.Dl, StageTime{d.n, v})
		}
	}
	for k, v := range st {
		if strings.HasPrefix(k, "s:") {
			in.Steps = append(in.Steps, StageTime{strings.TrimPrefix(k, "s:"), v})
		}
	}
	sort.Slice(in.Steps, func(i, j int) bool { return in.Steps[i].Secs > in.Steps[j].Secs })
	tried := c.DB.TriedGuids(key)
	var last *Change
	ch := c.DB.ChangesOf(key)
	for i := len(ch) - 1; i >= 0; i-- {
		if ch[i].Outcome == "failed" {
			last = &ch[i]
			break
		}
	}
	note := it.Note
	if last != nil && (it.Status == "failed" || it.Status == "no_source" || note == "") {
		note = last.Note
	}
	if it.Status == "failed" || it.Status == "no_source" || last != nil && it.Status != "up_to_date" && it.Status != "applied" {
		fv := &FailView{Note: note}
		if last != nil {
			fv.When = last.TS
			if arr, ok := last.Sources.([]any); ok {
				for _, a := range arr {
					if m, ok := a.(map[string]any); ok {
						g, _ := m["guid"].(string)
						t, _ := m["release"].(string)
						if g != "" {
							fv.Releases = append(fv.Releases, Rel2{g, t, tried[g]})
						}
					}
				}
			}
		}
		if sg, ok := signatureOf(note); ok {
			fv.Cause, fv.Hypotheses, fv.TryFirst = sg.title, sg.hypotheses, sg.tryFirst
		} else if note != "" {
			fv.Cause = genericKey(note)
		}
		if fv.Note != "" {
			in.Failure = fv
		}
	}
	for _, f := range c.FlaggedList() {
		if f.Key == key {
			in.Flagged = true
		}
	}
	switch it.Status {
	case "failed", "no_source", "skipped", "up_to_date":
		in.Actions = []string{"retry", "first", "flag"}
		if in.Failure != nil && len(in.Failure.Releases) > 0 {
			in.Actions = append(in.Actions, "avoid")
		}
		if it.Status != "skipped" {
			in.Actions = append(in.Actions, "ignore")
		}
	case "ready", "wanted":
		in.Actions = []string{"first", "flag", "ignore"}
	case "queued", "running":
		in.Actions = []string{"first", "cancel", "flag"}
	case "awaiting_approval":
		in.Actions = []string{"approve", "reject", "flag"}
	default:
		in.Actions = []string{"retry", "flag"}
	}
	return in
}

// leftAlone is the note of a file set aside by its owner: it is not a problem to fix.
const leftAlone = "left alone because you asked"

// leftAsIs is the note of a file set aside with the "ignore" button of the files to fix.
const leftAsIs = "Left as it is, by you"

// LeftByOwner says the owner asked to leave this file alone: no group command puts it back in line.
func LeftByOwner(it Item) bool { return it.Note == leftAlone || it.Note == leftAsIs }

// Act does what the person chose on a file's card. It returns a sentence saying what happened.
//
//	retry  : forget the failures and search again now, before the others
//	first  : move to the head of the line (done by the web layer: it owns the pinned list)
//	avoid  : never use the versions that made the last attempt fail, for this file
//	flag   : put the file and its error in the report (the doctor's text and /api/report)
//	unflag : take it out of the report
//	ignore : leave this file alone (status skipped) until the person asks again
func (c *Ctx) Act(key, action string) (string, error) {
	it := c.DB.GetItem(key)
	if it == nil {
		return "", fmt.Errorf("unknown file")
	}
	switch action {
	case "retry":
		c.DB.UpdateItem(key, F{"status": "wanted", "checked": 0, "fail_count": 0, "available": nil, "step": "", "progress": 0,
			"note": "searched again because you asked"})
		c.DB.AddHistory(key, "manual_retry", "you asked to try this file again")
		return "The file will be searched again at once.", nil
	case "avoid":
		in := c.Inspect(key)
		if in == nil || in.Failure == nil || len(in.Failure.Releases) == 0 {
			return "", fmt.Errorf("no version to avoid: the last attempt names none")
		}
		for _, r := range in.Failure.Releases {
			c.DB.AddAttempt(key, r.GUID, r.Title, "rejected", "avoided on your request after: "+short(in.Failure.Note, 120))
		}
		c.DB.UpdateItem(key, F{"status": "wanted", "checked": 0, "fail_count": 0, "step": "", "progress": 0,
			"note": "searched again without the version that failed"})
		c.DB.AddHistory(key, "avoid", fmt.Sprintf("%d version(s) will not be used again for this file", len(in.Failure.Releases)))
		return fmt.Sprintf("%d version(s) are banned for this file; a new search starts.", len(in.Failure.Releases)), nil
	case "flag", "unflag":
		var out []Flagged
		for _, f := range c.FlaggedList() {
			if f.Key != key {
				out = append(out, f)
			}
		}
		if action == "flag" {
			note := it.Note
			if in := c.Inspect(key); in != nil && in.Failure != nil {
				note = in.Failure.Note
			}
			out = append(out, Flagged{key, it.Title, short(note, 400), Now()})
			if len(out) > 50 {
				out = out[len(out)-50:]
			}
		}
		c.DB.KVSet("flagged", out)
		if action == "flag" {
			return "Added to the report (Tools > Doctor: Copy the report).", nil
		}
		return "Removed from the report.", nil
	case "ignore":
		c.DB.UpdateItem(key, F{"status": "skipped", "step": "", "progress": 0, "note": leftAlone})
		c.DB.AddHistory(key, "ignored", "you asked to leave this file alone")
		return "The file is left alone until you ask again.", nil
	}
	return "", fmt.Errorf("unknown action %q", action)
}
