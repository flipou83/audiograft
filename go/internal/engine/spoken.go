//go:build cgo

package engine

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/langs"
	"github.com/flipou83/audiograft/internal/media"
)

// The language really spoken, only when there is a doubt: a track without a language, or a version whose name announces
// French while none of its tracks says so. A few moments spread over the film vote; music and silence do not count.

// ErrNotInstalled: the recogniser is downloaded a while after the start.
var ErrNotInstalled = errors.New("the language recogniser is not installed yet")

const (
	hearSpots   = 14
	hearSecs    = 20.0
	hearVotes   = 5     // fewer moments with a voice than that: no answer
	hearSure    = 0.6   // share of the votes to give a language to a track that has none
	hearSurer   = 0.8   // ... to correct the language a track says it has
	quietBelow  = 0.004 // mean level of a moment without any voice
	heardPrefix = "heard:"
)

var reSaysFrench = regexp.MustCompile(`(?i)(^|[^a-z0-9])(vfq|vff|vfi|vf2|vof|truefrench|french)($|[^a-z0-9])`)

func hearable(t media.AudioTrack) bool {
	low := strings.ToLower(t.Title)
	return !t.Comment && !strings.Contains(low, "comment") && !strings.Contains(low, "descri")
}

// doubtful lists the tracks to listen to, and how sure the answer must be.
func doubtful(name string, tracks []media.AudioTrack) map[int]float64 {
	out := map[int]float64{}
	french := false
	for _, t := range tracks {
		french = french || langs.Norm(t.Lang) == "fra"
		if langs.Norm(t.Lang) == "und" && hearable(t) {
			out[t.Ordinal] = hearSure
		}
	}
	if !french && len(out) == 0 && reSaysFrench.MatchString(name) {
		for _, t := range tracks {
			if hearable(t) {
				out[t.Ordinal] = hearSurer
			}
		}
	}
	return out
}

func (c *Ctx) heardOf(path string) (id string, known map[string]string) {
	id, err := fileCareID(path)
	if err != nil {
		return "", nil
	}
	c.DB.KVGet(heardPrefix+id, &known)
	return id, known
}

// applyHeard writes in the description of a file what was heard in it before.
func (c *Ctx) applyHeard(path string, mi *media.Info) {
	_, known := c.heardOf(path)
	for i := range mi.Audio {
		if l := known[strconv.Itoa(mi.Audio[i].Ordinal)]; l != "" {
			mi.Audio[i].Lang = l
		}
	}
}

// hear settles the doubtful languages of a file. wanted: only these are written; any other answer changes nothing.
func (c *Ctx) hear(key, name, path string, mi *media.Info, wanted []string) {
	todo := doubtful(name, media.MarkFrench(name, mi.Audio))
	if len(todo) == 0 || c.Listen == nil || config.At(c.Config(), "checks.spoken_language") == false {
		return
	}
	id, known := c.heardOf(path)
	if known == nil {
		known = map[string]string{}
	}
	asked := false
	for i := range mi.Audio {
		t := &mi.Audio[i]
		k := strconv.Itoa(t.Ordinal)
		sure, doubt := todo[t.Ordinal]
		if _, done := known[k]; !doubt || done {
			continue
		}
		c.Step(key, "Listening to the language of a track", 0)
		lang, votes, err := c.spoken(path, *t, mi.Duration, sure)
		if errors.Is(err, ErrNotInstalled) {
			return
		}
		if err != nil {
			c.Logf(key, "The language of track %d could not be heard: %v", t.Ordinal+1, err)
			return // asked again another time
		}
		asked = true
		if lang != "" && !slices.Contains(wanted, lang) {
			c.Logf(key, "Track %d of '%s': %s is spoken (%s), its label is left as it is", t.Ordinal+1, short(name, 60), langs.Name(lang), votes)
			lang = ""
		} else if lang == "" {
			c.Logf(key, "Track %d of '%s': no clear language (%s)", t.Ordinal+1, short(name, 60), votes)
		} else if lang != langs.Norm(t.Lang) {
			c.Logf(key, "Track %d of '%s' is in %s (heard: %s), its label said %s", t.Ordinal+1, short(name, 60), langs.Name(lang), votes, or(t.Lang, "und"))
		}
		known[k] = lang
	}
	if asked && id != "" {
		c.DB.KVSet(heardPrefix+id, known)
	}
	for i := range mi.Audio {
		if l := known[strconv.Itoa(mi.Audio[i].Ordinal)]; l != "" {
			mi.Audio[i].Lang = l
		}
	}
}

// spoken lets a few moments of a track vote. "" = no clear answer.
func (c *Ctx) spoken(path string, t media.AudioTrack, dur, sure float64) (lang, votes string, err error) {
	dir, err := os.MkdirTemp("", "audiograft-listen-")
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(dir)
	count, n := map[string]int{}, 0
	for _, i := range spread(hearSpots) {
		start := dur * (0.08 + 0.82*float64(i)/float64(hearSpots-1))
		wav := filepath.Join(dir, "x.wav")
		if err := media.Snippet(path, t.Ordinal, start, min(hearSecs, dur), t.Channels, wav); err != nil {
			continue
		}
		if quiet(wav) {
			continue
		}
		l, err := c.Listen(wav)
		if err != nil {
			return "", "", err
		}
		if l == "nn" { // what it answers to noise
			continue
		}
		n++
		count[langs.Norm(l)]++
		if best, k := most(count); n >= hearVotes && k == n && best != "" {
			break // all agree
		}
	}
	best, k := most(count)
	votes = fmt.Sprintf("%d of %d moments", k, n)
	if n < hearVotes || float64(k) < sure*float64(n) {
		return "", votes, nil
	}
	return best, votes, nil
}

func most(count map[string]int) (best string, n int) {
	for l, k := range count {
		if k > n || (k == n && l < best) {
			best, n = l, k
		}
	}
	return best, n
}

// spread visits the moments far from each other first, so that a few votes already speak for the whole film.
func spread(n int) (out []int) {
	for step := 5; len(out) < n; step-- {
		for i := 0; i < n; i += max(1, step) {
			if !slices.Contains(out, i) {
				out = append(out, i)
			}
		}
	}
	return out
}

// quiet: nothing loud enough to be a voice (16-bit WAV).
func quiet(wav string) bool {
	b, err := os.ReadFile(wav)
	if err != nil || len(b) < 1000 {
		return true
	}
	b = b[44:]
	sum := 0.0
	for i := 0; i+1 < len(b); i += 2 {
		v := float64(int16(binary.LittleEndian.Uint16(b[i:]))) / 32768
		sum += v * v
	}
	return math.Sqrt(sum/float64(len(b)/2)) < quietBelow
}
