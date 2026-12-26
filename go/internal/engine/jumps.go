package engine

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"os/exec"

	"github.com/flipou83/audiograft/internal/media"
)

// Two copies of a film whose sounds are in step, except for a few jumps: a logo, a change of reel, a scene more or less.
// Measure only says that they do not match. Here both sounds are read whole, to find every jump and its exact place.

const (
	jumpWin   = 8.0   // seconds compared at a time
	jumpHop   = 4.0   // ... one every so many seconds
	jumpNear  = 0.75  // where the next one is looked for first
	jumpFar   = 100.0 // and where it is looked for after that
	sameStep  = 0.015 // two places closer than this are in the same stretch
	maxJumps  = 5     // more is another edit of the film
	holeHeard = 1.0   // seconds of sound that may be missing in the middle of the film
	holeLogo  = 35.0  // ... and in its first minutes (the logo of a distributor)
	logoEnd   = 180.0
	jumpBlock = SR / 100 // a cut is placed to the hundredth of a second
)

// Stretch: between the moments From and To of the film, the donor's sound is the one heard Off seconds later in the donor.
type Stretch struct {
	From float64 `json:"from"`
	To   float64 `json:"to"`
	Off  float64 `json:"off"`
}

// jumpMap says which part of the donor's sound goes with which part of the film.
type jumpMap struct {
	Stretches []Stretch
	Alike     float64   // share of the places with sound that were recognised
	Lost      []float64 // the other places
}

// jumps lists how much the donor is moved at each cut, for the journal.
func (m jumpMap) jumps() string {
	s := ""
	for i := 1; i < len(m.Stretches); i++ {
		a, b := m.Stretches[i-1], m.Stretches[i]
		if s != "" {
			s += ", "
		}
		s += fmt.Sprintf("%+.0f ms at %s", (b.Off-a.Off)*1000, clockOf(a.To))
	}
	return s
}

func clockOf(s float64) string {
	return fmt.Sprintf("%d:%02d:%02d", int(s)/3600, int(s)/60%60, int(s)%60)
}

// wholeSound reads a sound track from end to end (8 kHz, one channel).
func wholeSound(path string, ordinal int) ([]int16, error) {
	cmd := exec.Command(media.Exe("ffmpeg"), "-v", "error", "-nostdin", "-i", path, "-map", fmt.Sprintf("0:a:%d", ordinal), "-vn", "-ac", "1",
		"-af", fmt.Sprintf("aresample=%d:async=1:min_hard_comp=0.01:first_pts=0", SR), "-f", "s16le", "-")
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("the sound could not be read: %v", err)
	}
	b := out.Bytes()
	s := make([]int16, len(b)/2)
	for i := range s {
		s[i] = int16(binary.LittleEndian.Uint16(b[2*i:]))
	}
	return s, nil
}

// cutSound is the sound from a to b (samples), with silence where there is none.
func cutSound(s []int16, a, b int) []float32 {
	out := make([]float32, b-a)
	for i := max(a, 0); i < min(b, len(s)); i++ {
		out[i-a] = float32(s[i]) / 32768
	}
	return out
}

// placed: what is heard at t in the film is heard off seconds later in the donor.
type placed struct{ t, off float64 }

type run struct {
	at   []placed
	off  float64
	from float64
	to   float64 // end of its last window
}

// coarse keeps one sample of four (their mean): enough to find a place, sixteen times quicker.
func coarse(s []float32) []float32 {
	out := make([]float32, len(s)/4)
	for i := range out {
		out[i] = (s[4*i] + s[4*i+1] + s[4*i+2] + s[4*i+3]) / 4
	}
	return out
}

// placeAt finds a window of the film in the donor, near an offset. ok = found, without a doubt.
func placeAt(base, donor []int16, t, near, around float64) (off float64, ok bool) {
	ref := cutSound(base, int(t*SR), int((t+jumpWin)*SR))
	a := int((t + near - around) * SR)
	sig := coarse(cutSound(donor, a, a+int((jumpWin+2*around)*SR)))
	lag, conf := nccPeak(coarse(ref), sig, SR/4, 1<<bitLen(len(sig)))
	if conf <= 0 {
		return 0, false
	}
	const more = 12 // samples looked at on each side, for the exact place
	a += 4*lag - more
	d := cutSound(donor, a, a+len(ref)+2*more)
	best, at := math.Inf(-1), 0
	for k := 0; k <= 2*more; k++ {
		var xy, yy float64
		for i := 0; i < len(ref); i += 3 {
			y := float64(d[k+i])
			xy, yy = xy+float64(ref[i])*y, yy+y*y
		}
		if c := xy / math.Sqrt(yy+1e-9); c > best {
			best, at = c, k
		}
	}
	return float64(a+at)/SR - float64(int(t*SR))/SR, true
}

// findJumps maps the donor's sound on the film's. "" = the donor has all of the film, in the same order; otherwise what is wrong.
func findJumps(base, donor []int16, progress func(float64)) (jumpMap, string) {
	dur := float64(len(base)) / SR
	var found []placed
	var lost []float64 // places with sound that the donor does not have
	loudAt := 0
	off, known, lastFar := 0.0, false, -100.0
	told := 0.0
	for t := 0.0; t+jumpWin <= dur; t += jumpHop {
		if progress != nil && t >= told {
			progress(t / dur * 100)
			told = t + 100
		}
		if !loud(cutSound(base, int(t*SR), int((t+jumpWin)*SR))) {
			continue
		}
		loudAt++
		t0, o, ok := t, off, false
		if known {
			o, ok = placeAt(base, donor, t, off, jumpNear)
		}
		if !ok && t-lastFar >= 2*jumpWin || !ok && !known { // elsewhere? (a long search: not at each place of a silent or a changed scene)
			lastFar = t
			o, ok = placeAt(base, donor, t, off, jumpFar)
		}
		if !ok {
			lost = append(lost, t)
			continue
		}
		if known && math.Abs(o-off) < sameStep {
			t += jumpWin - jumpHop // all goes well: the windows need not overlap
		}
		off, known = o, true
		found = append(found, placed{t0, o})
	}
	m := jumpMap{}
	if loudAt < 5 || len(found) < 5 {
		return m, "nothing in this sound is recognised: another language or another mix"
	}
	m.Alike = float64(len(found)) / float64(loudAt)
	runs := stretchesOf(found)
	switch {
	case m.Alike < 0.6:
		return m, fmt.Sprintf("only %.0f %% of the sound is recognised: another mix or another cut", m.Alike*100)
	case len(runs) == 0:
		return m, "the sound is never in step for long: another speed or another cut"
	case len(runs)-1 > maxJumps:
		return m, fmt.Sprintf("the sound jumps at %d places: another cut", len(runs)-1)
	}
	for _, r := range runs {
		if d := slope(r.at); math.Abs(d) > sameStep {
			return m, fmt.Sprintf("the sound slides by %.0f ms: another speed", d*1000)
		}
	}
	from := 0.0
	for i, r := range runs {
		s := Stretch{From: from, Off: r.off}
		if i == len(runs)-1 {
			s.To = dur
		} else {
			s.To = placeCut(base, donor, r, runs[i+1])
			from = s.To + math.Max(0, r.off-runs[i+1].off)
		}
		m.Stretches = append(m.Stretches, s)
	}
	m.Lost = lost
	return m, m.refuse(base, donor, lost)
}

// stretchesOf groups the places found one after the other at the same offset. Fewer than three in a row is a coincidence
// (the same tune played twice), and what is on both sides of it goes together again.
func stretchesOf(found []placed) (runs []run) {
	var all []run
	for _, p := range found {
		if n := len(all); n > 0 && math.Abs(p.off-all[n-1].off) <= sameStep {
			r := &all[n-1]
			r.at, r.to = append(r.at, p), p.t+jumpWin
			r.off = medianOff(r.at)
			continue
		}
		all = append(all, run{at: []placed{p}, off: p.off, from: p.t, to: p.t + jumpWin})
	}
	for _, r := range all {
		if len(r.at) < 3 {
			continue
		}
		if n := len(runs); n > 0 && math.Abs(r.off-runs[n-1].off) <= sameStep {
			p := &runs[n-1]
			p.at, p.to = append(p.at, r.at...), r.to
			p.off = medianOff(p.at)
			continue
		}
		runs = append(runs, r)
	}
	return runs
}

func medianOff(l []placed) float64 {
	v := make([]float64, len(l))
	for i, p := range l {
		v[i] = p.off
	}
	return median(v)
}

// slope is how much the offset changes from the first place to the last one, by the straight line that suits them best.
func slope(l []placed) float64 {
	var mt, mo, tt, to float64
	for _, p := range l {
		mt, mo = mt+p.t/float64(len(l)), mo+p.off/float64(len(l))
	}
	for _, p := range l {
		tt, to = tt+(p.t-mt)*(p.t-mt), to+(p.t-mt)*(p.off-mo)
	}
	if tt == 0 {
		return 0
	}
	return to / tt * (l[len(l)-1].t - l[0].t)
}

// placeCut finds where the donor leaves the offset of a for the one of b: before the cut it must sound like the film at the
// first offset, after it at the second one. When nothing tells two places apart, the quietest one is taken.
func placeCut(base, donor []int16, a, b run) float64 {
	from, to := math.Max(0, a.at[len(a.at)-1].t-1), math.Min(float64(len(base))/SR, b.at[0].t+jumpWin+1)
	n := int((to - from) * SR / float64(jumpBlock))
	hole := int(math.Max(0, a.off-b.off)*SR/float64(jumpBlock) + 0.5)
	first := int(from * SR)
	film := cutSound(base, first, first+n*jumpBlock)
	level := make([]float64, n)
	total := 0.0
	for i := range level {
		for _, v := range film[i*jumpBlock : (i+1)*jumpBlock] {
			level[i] += float64(v) * float64(v)
		}
		total += level[i]
	}
	apart := func(off, l0, l1 float64) []float64 { // how far from the film the donor is, block after block
		// its loudness may differ: measured where the offset is sure
		var xy, yy float64
		x, y := cutSound(base, int(l0*SR), int(l1*SR)), cutSound(donor, int((l0+off)*SR), int((l0+off)*SR)+int(l1*SR)-int(l0*SR))
		for i := range x {
			xy, yy = xy+float64(x[i])*float64(y[i]), yy+float64(y[i])*float64(y[i])
		}
		gain := xy / math.Max(yy, 1e-9)
		d := cutSound(donor, first+int(math.Round(off*SR)), first+int(math.Round(off*SR))+n*jumpBlock)
		out := make([]float64, n+1) // sum of the blocks before each place
		for i := 0; i < n; i++ {
			e := 0.0
			for k := i * jumpBlock; k < (i+1)*jumpBlock; k++ {
				z := float64(film[k]) - gain*float64(d[k])
				e += z * z
			}
			out[i+1] = out[i] + e
		}
		return out
	}
	la, fb := a.at[len(a.at)-1].t, b.at[0].t
	ea := apart(a.off, math.Max(0, la-jumpWin), la)
	eb := apart(b.off, fb+jumpWin, math.Min(float64(len(base))/SR, fb+2*jumpWin))
	cost := func(i int) float64 { return ea[i] + eb[n] - eb[min(n, i+hole)] }
	best := 0
	for i := 1; i <= n; i++ {
		if cost(i) < cost(best) {
			best = i
		}
	}
	quiet := func(i int) (s float64) {
		for k := max(0, i-3); k < min(n, i+3); k++ {
			s += level[k]
		}
		return s
	}
	at := best
	for i := 0; i <= n; i++ {
		if cost(i) <= cost(best)+total*0.0005 && quiet(i) < quiet(at) {
			at = i
		}
	}
	return from + float64(at*jumpBlock)/SR
}

// refuse says what the donor lacks although its stretches are known. "" = nothing that can be heard.
func (m jumpMap) refuse(base, donor []int16, lost []float64) string {
	dur := float64(len(base)) / SR
	heard := func(a, b float64) (secs float64) { // how long the film makes a sound between two moments
		for t := a; t < b; t += 0.1 {
			if rms(cutSound(base, int(t*SR), int(math.Min(b, t+0.1)*SR))) > 0.003 {
				secs += math.Min(0.1, b-t)
			}
		}
		return secs
	}
	hole := func(a, b float64) string {
		limit := holeHeard
		if b <= logoEnd {
			limit = holeLogo
		}
		if h := heard(a, b); h > limit {
			return fmt.Sprintf("%.1f s of the sound of the film are missing at %s", h, clockOf(a))
		}
		return ""
	}
	in := func(t float64) bool { // a place that a hole explains
		for i := 1; i < len(m.Stretches); i++ {
			if t+jumpWin > m.Stretches[i-1].To && t < m.Stretches[i].From {
				return true
			}
		}
		return false
	}
	for i, s := range m.Stretches {
		if i == 0 {
			if why := hole(0, math.Min(dur, math.Max(0, -s.Off))); why != "" {
				return why
			}
			continue
		}
		if why := hole(m.Stretches[i-1].To, s.From); why != "" {
			return why
		}
	}
	if end := float64(len(donor))/SR - m.Stretches[len(m.Stretches)-1].Off; end < dur {
		if why := hole(math.Max(0, end), dur); why != "" {
			return why
		}
	}
	// something else is heard for a long time: another scene in place of this one
	since, last := -1.0, -100.0
	for _, t := range lost {
		if in(t) {
			continue
		}
		if t-last > jumpHop+0.1 {
			since = t
		}
		if last = t; t+jumpWin-since > 45 && since > 60 && t < 0.93*dur {
			return fmt.Sprintf("the sound is not the one of the film at %s", clockOf(since))
		}
	}
	return ""
}

func rms(s []float32) float64 {
	e := 0.0
	for _, v := range s {
		e += float64(v) * float64(v)
	}
	return math.Sqrt(e / math.Max(1, float64(len(s))))
}

// inStep compares two whole sounds that must be in step all along: the farthest place (ms), the share of the places
// recognised, and how many were compared.
func inStep(base, donor []int16) (worst, alike float64, places int) {
	loudAt := 0
	for t := 0.0; (t+jumpWin)*SR <= float64(len(base)); t += jumpWin {
		if !loud(cutSound(base, int(t*SR), int((t+jumpWin)*SR))) {
			continue
		}
		loudAt++
		if off, ok := placeAt(base, donor, t, 0, jumpNear); ok {
			places++
			worst = math.Max(worst, math.Abs(off)*1000)
		}
	}
	return worst, float64(places) / math.Max(1, float64(loudAt)), places
}
