package engine

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/flipou83/audiograft/internal/media"
)

// Forensics: every time a file fails, extra tests are run on the files that are still on disk (they are removed right
// after) and written down in the doctor's report, so the cause can be found without asking for the files.

// Forensic is the result of those tests for one failure.
type Forensic struct {
	At    float64  `json:"at"`
	Key   string   `json:"key"`
	Title string   `json:"title"`
	Why   string   `json:"why"`
	Tests []string `json:"tests"`
}

const maxForensics = 40

func (c *Ctx) addForensic(f Forensic) {
	f.At = float64(time.Now().Unix())
	var l []Forensic
	c.DB.KVGet("forensics", &l)
	l = append(l, f)
	if len(l) > maxForensics {
		l = l[len(l)-maxForensics:]
	}
	c.DB.KVSet("forensics", l)
	c.Warn(f.Key, "Detailed tests of this failure are in the doctor's report (%d lines)", len(f.Tests))
}

// Forensics are the saved tests, oldest first.
func (c *Ctx) Forensics() []Forensic {
	var l []Forensic
	c.DB.KVGet("forensics", &l)
	return l
}

func (c *Ctx) forensicTitle(key string) string {
	if it := c.DB.GetItem(key); it != nil && it.Title != "" {
		return it.Title
	}
	return key
}

// verifyForensics runs the extra tests for the problems found by verify().
func (c *Ctx) verifyForensics(key string, plan StoredPlan, basePath, tmp string, problems []string, measures ...soundMiss) {
	defer func() { _ = recover() }() // a test must never break the real work
	f := Forensic{Key: key, Title: c.forensicTitle(key), Why: short(strings.Join(problems, "; "), 300)}
	add := func(format string, a ...any) { f.Tests = append(f.Tests, fmt.Sprintf(format, a...)) }
	add("original file: %s", basePath)
	add("new file: %s", tmp)
	for _, p := range problems {
		switch {
		case strings.Contains(p, "video data"):
			add("VIDEO original: %s", media.StreamFacts(basePath, "video", 0))
			add("VIDEO new     : %s", media.StreamFacts(tmp, "video", 0))
			a, e1 := media.PacketHashes(basePath, "v", 0)
			b, e2 := media.PacketHashes(tmp, "v", 0)
			if e1 != nil || e2 != nil {
				add("packet comparison impossible: %v %v", e1, e2)
			} else {
				add("VIDEO %s", media.ComparePackets(a, b))
			}
			add("the picture check said: %s", p)
		case strings.Contains(p, "added audio"), strings.Contains(p, "added track"):
			_, donorPos := outputPositions(plan)
			for n, d := range plan.Donors {
				for i, t := range d.Tracks {
					if !strings.Contains(p, t.Name) {
						continue
					}
					j := donorPos[n][i]
					add("AUDIO '%s' donor file: %s", t.Name, d.Path)
					add("AUDIO donor track %d: %s", t.Ordinal, media.StreamFacts(d.Path, "audio", t.Ordinal))
					add("AUDIO new track   %d: %s", j, media.StreamFacts(tmp, "audio", j))
					a, e1 := media.PacketHashes(d.Path, "a", t.Ordinal)
					b, e2 := media.PacketHashes(tmp, "a", j)
					if e1 != nil || e2 != nil {
						add("packet comparison impossible: %v %v", e1, e2)
					} else {
						add("AUDIO %s", media.ComparePackets(a, b))
					}
					stretch := "none"
					if t.Scale != nil {
						stretch = fmt.Sprintf("%d/%d", t.Scale[0], t.Scale[1])
					}
					add("sync asked: delay %.0f ms, stretch %s", t.DelayMS, stretch)
				}
			}
		default:
			add("problem: %s", p)
			if strings.HasPrefix(p, "video properties") {
				for _, path := range []string{basePath, tmp} {
					if mi, err := media.Probe(path, media.DefaultOptions); err == nil {
						s, _ := json.Marshal(media.VideoSignature(mi.Video))
						add("VIDEO %s", s)
					}
				}
			}
		}
		if strings.Contains(p, "out of sync") || strings.Contains(p, "sound drifts") || strings.Contains(p, "could not align") {
			for _, d := range plan.Donors {
				for _, t := range d.Tracks {
					add("SOUND '%s' of %s: moved by %.0f ms; before the assembly %d places, %.0f ms apart at most", t.Name, filepath.Base(d.Path), t.DelayMS, len(d.Sync.Points), d.Sync.MaxResidMS)
				}
			}
		}
	}
	for _, m := range measures {
		against := fmt.Sprintf("track %d of the new file", m.ref)
		if m.source != "" {
			against = fmt.Sprintf("its source, track %d of %s", m.ref, filepath.Base(m.source))
		}
		add("SOUND AFTER the assembly: track %d of the new file against %s: %s", m.track, against, soundPlaces(m.after))
		add("SOUND BEFORE the assembly, same file: %s", soundPlaces(m.before))
	}
	c.addForensic(f)
}

// soundMiss is a sound track refused after the assembly: the track it was compared with (of the new file, or of the file it
// comes from when source is set), and what was found at each place, after and before the assembly.
type soundMiss struct {
	track, ref    int // numbered from 1
	source        string
	after, before []SyncPoint
}

// soundPlaces writes each place of a measure: where in the film, how far the sound was found, how sure.
func soundPlaces(points []SyncPoint) string {
	if len(points) == 0 {
		return "no place matches"
	}
	l := make([]string, len(points))
	for i, p := range points {
		t := int(p.T)
		l[i] = fmt.Sprintf("%d:%02d:%02d %+.0f ms (%.2f)", t/3600, t/60%60, t%60, p.Offset*1000, p.Conf)
	}
	return strings.Join(l, ", ")
}

var pathInError = regexp.MustCompile(`(?:failed: |unreadable answer for |cannot read |no answer for )(/.+?\.(?:mkv|mp4|avi|m2ts|ts|mov|webm|wmv|mpg))`)

// errorForensics runs the tests on the file named in a "cannot read" error, before the downloads are removed.
func (c *Ctx) errorForensics(key string, err error) {
	defer func() { _ = recover() }()
	m := pathInError.FindStringSubmatch(err.Error())
	if m == nil {
		return
	}
	c.addForensic(Forensic{Key: key, Title: c.forensicTitle(key), Why: short(err.Error(), 300),
		Tests: []string{"file: " + m[1], "FILE " + media.Unreadable(m[1])}})
}

// ForensicsText is the section of the doctor's report.
func ForensicsText(l []Forensic) string {
	if len(l) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\nDETAILED TESTS OF THE LATEST FAILURES (newest last):\n")
	for _, f := range l {
		fmt.Fprintf(&b, "\n- %s [%s] %s\n", f.Title, time.Unix(int64(f.At), 0).Format("2006-01-02 15:04"), f.Why)
		for _, t := range f.Tests {
			fmt.Fprintf(&b, "    %s\n", t)
		}
	}
	return b.String()
}
