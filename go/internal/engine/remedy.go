//go:build cgo

package engine

import (
	"fmt"
	"sort"
	"strings"
)

// What to do when a file fails. Each failure has a class (the causes the doctor knows, or its own words). The history
// says how many times the same file already failed for the same reason, and the remedy grows with it:
//
//	1st time    the same again, later: a disk, a service or a network that was busy
//	2nd, 3rd    another version: the ones used the last time are set aside for this file
//	then        everything is searched again from zero, once
//	after that  it is left alone until the week is over: more tries would only download the same thing again
//
// A class that hits many different files at once is not the fault of the files: their retries wait.

const (
	remedyAgain = "again"
	remedyOther = "other"
	remedyFresh = "fresh"
	remedyStop  = "stop"
)

const maxSameFailure = 5 // in 7 days, for the same file and the same reason

// notTheVersion: the classes where another version changes nothing.
var notTheVersion = map[string]bool{"space": true, "changed": true, "no_source": true, "verify_kept": true}

// failureClass is the class of a note.
func failureClass(note string) string {
	if s, ok := signatureOf(note); ok {
		return s.id
	}
	return "other:" + genericKey(note)
}

// sameFailures counts how many times this file failed for this reason, in the last 7 days and since its last success.
func (c *Ctx) sameFailures(key, class string) int {
	n, now := 0, Now()
	for _, ch := range c.DB.ChangesOf(key) { // oldest first
		switch {
		case ch.Outcome == "applied":
			n = 0
		case ch.Outcome == "failed" && now-ch.TS < 7*86400 && failureClass(ch.Note) == class:
			n++
		}
	}
	return n
}

// remedyFor chooses the remedy of a file that failed.
func (c *Ctx) remedyFor(it Item) (remedy, class string) {
	class = failureClass(it.Note)
	fx := Classify(it.Status, it.Note)
	if fx == nil {
		return remedyAgain, class
	}
	outside := fx.Kind == "space" || fx.Kind == "network" || fx.Kind == "path" || fx.Kind == "changed"
	switch n := c.sameFailures(it.Key, class); {
	case outside: // nothing to blame in the versions: it waits longer each time (see NextTry)
		return remedyAgain, class
	case n > maxSameFailure:
		return remedyStop, class
	case n <= 1 && !c.againIsUseless(class):
		return remedyAgain, class
	case n == maxSameFailure && !notTheVersion[class]:
		return remedyFresh, class
	case notTheVersion[class]:
		return remedyAgain, class
	}
	return remedyOther, class
}

// setAside puts away, for this file, the versions used the last time it failed. Returns how many.
func (c *Ctx) setAside(it Item, reason string) int {
	names := map[string]bool{}
	last := 0.0
	for _, r := range c.DB.q("SELECT release,ts FROM sources_used WHERE item_key=? AND outcome='failed' ORDER BY ts DESC LIMIT 12", it.Key) {
		if last == 0 {
			last = r.Float(1)
		}
		if last-r.Float(1) < 5 { // (one plan writes all its versions at once)
			names[r.Str(0)] = true
		}
	}
	if last == 0 || absf(it.Updated-last) > 3600 { // the last failure came before any version was used
		return 0
	}
	n := 0
	for _, r := range c.DB.ListReleases(it.Key) {
		if names[r.Title] && r.Status != "failed" {
			c.DB.MarkRelease(it.Key, r.Guid, "failed")
			c.DB.AddAttempt(it.Key, r.Guid, r.Title, "failed", short(reason, 120))
			n++
		}
	}
	return n
}

// ---- what works, for each class

type remedyScore struct {
	N  int `json:"n"`  // tried
	OK int `json:"ok"` // the file succeeded right after
}

const remedyKey, remedyPendingKey = "remedies", "remedies_pending"

func (c *Ctx) remedyScores() map[string]map[string]remedyScore {
	m := map[string]map[string]remedyScore{}
	c.DB.KVGet(remedyKey, &m)
	return m
}

// againIsUseless: trying the same again was given a fair chance for this class, and never helped.
func (c *Ctx) againIsUseless(class string) bool {
	s := c.remedyScores()[class][remedyAgain]
	return s.N >= 8 && s.OK*10 < s.N
}

// noteRemedy remembers which remedy a file is trying.
func (c *Ctx) noteRemedy(key, class, remedy string) {
	c.remedyMu.Lock()
	defer c.remedyMu.Unlock()
	p := map[string][2]string{}
	c.DB.KVGet(remedyPendingKey, &p)
	p[key] = [2]string{class, remedy}
	c.DB.KVSet(remedyPendingKey, p)
}

// remedyResult closes the remedy a file was trying: it succeeded, or it failed again.
func (c *Ctx) remedyResult(key string, ok bool) {
	c.remedyMu.Lock()
	defer c.remedyMu.Unlock()
	p := map[string][2]string{}
	c.DB.KVGet(remedyPendingKey, &p)
	x, there := p[key]
	if !there {
		return
	}
	delete(p, key)
	c.DB.KVSet(remedyPendingKey, p)
	m := c.remedyScores()
	if m[x[0]] == nil {
		m[x[0]] = map[string]remedyScore{}
	}
	s := m[x[0]][x[1]]
	s.N++
	if ok {
		s.OK++
	}
	m[x[0]][x[1]] = s
	c.DB.KVSet(remedyKey, m)
}

// ---- many files at once

// Wave is a class that made several different films fail within the hour, without one success since.
type Wave struct {
	Class string  `json:"class"`
	Title string  `json:"title"`
	Files int     `json:"files"`
	Since float64 `json:"since"`
}

const waveFiles = 4

// Waves finds them.
func (c *Ctx) Waves() []Wave {
	now := Now()
	_, fails := c.DB.Changes("failed", "", 60, 0)
	_, wins := c.DB.Changes("applied", "", 1, 0)
	lastWin := 0.0
	if len(wins) > 0 {
		lastWin = wins[0].TS
	}
	files, since := map[string]map[string]bool{}, map[string]float64{}
	title := map[string]string{}
	for _, ch := range fails {
		if now-ch.TS > 3600 || ch.TS < lastWin {
			continue
		}
		id := failureClass(ch.Note)
		if files[id] == nil {
			files[id] = map[string]bool{}
			title[id] = short(ch.Note, 90)
			if s, ok := signatureOf(ch.Note); ok {
				title[id] = s.title
			}
		}
		files[id][ch.Key] = true
		if since[id] == 0 || ch.TS < since[id] {
			since[id] = ch.TS
		}
	}
	var out []Wave
	for id, f := range files {
		if len(f) >= waveFiles {
			out = append(out, Wave{Class: id, Title: title[id], Files: len(f), Since: since[id]})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Files > out[j].Files })
	return out
}

// ---- in words

var remedyWords = map[string]string{remedyAgain: "the same again", remedyOther: "another version", remedyFresh: "a new search"}

// remedyText sums up what was tried for a class.
func remedyText(m map[string]remedyScore) string {
	var l []string
	for _, k := range []string{remedyAgain, remedyOther, remedyFresh} {
		if s := m[k]; s.N > 0 {
			l = append(l, fmt.Sprintf("%s %d/%d", remedyWords[k], s.OK, s.N))
		}
	}
	return strings.Join(l, " · ")
}
