package engine

import (
	"encoding/binary"
	"fmt"
	"math"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/flipou83/audiograft/internal/media"
)

// Audio alignment: how must an audio track from another release be shifted (and, for PAL-speedup style differences,
// stretched) so it lines up with the base file? Pure listening: cross-correlation of the sound at several points.
// Nothing here modifies any file. Port of sync.py (numpy's FFT is replaced by a radix-2 FFT).

const (
	// SR is the sample rate the sound is brought to for comparing.
	SR        = 8000
	maxPoints = 30
)

// Ratio is a speed ratio donor/base as a fraction.
type Ratio struct{ Num, Den int }

func (r Ratio) F() float64     { return float64(r.Num) / float64(r.Den) }
func (r Ratio) String() string { return fmt.Sprintf("%d/%d", r.Num, r.Den) }
func (r Ratio) isOne() bool    { return r.Num == r.Den }

// KnownRatios are the speed ratios we know how to fix with a timestamp scale (no re-encode).
var KnownRatios = []Ratio{{1, 1}, {1001, 1000}, {1000, 1001}, {25, 24}, {24, 25}, {1001, 960}, {960, 1001}}

var fractions = []float64{0.08, 0.2, 0.32, 0.44, 0.56, 0.68, 0.8, 0.9}

// SyncPoint is one place where the two sounds were compared.
type SyncPoint struct {
	T      float64 `json:"t"`
	Offset float64 `json:"offset"`
	Conf   float64 `json:"conf"`
	// Base and Donor are the shape of the sound (loudness over time, 0-100) of the compared window in each file, once
	// the donor is placed where it was found: what the "Synchronisation" card draws.
	Base  []uint8 `json:"base,omitempty"`
	Donor []uint8 `json:"donor,omitempty"`
}

// SyncResult is the answer of Measure.
type SyncResult struct {
	OK         bool        `json:"ok"`
	Reason     string      `json:"reason"`
	DelayMS    float64     `json:"delay_ms"`
	Scale      *[2]int     `json:"scale"`
	Ratio      string      `json:"ratio,omitempty"`
	Points     []SyncPoint `json:"points"`
	Tried      []SyncPoint `json:"tried,omitempty"` // places where nothing reliable was found (shown in red)
	OtherCut   bool        `json:"other_cut,omitempty"`
	MaxResidMS float64     `json:"max_resid_ms"`
	Confidence float64     `json:"confidence"`
	NoVoices   string      `json:"no_voices,omitempty"` // compared by the music and the noises only: the voices were not the same (see novoices.go)
	Dur        float64     `json:"dur,omitempty"`       // length of the base file in seconds (for the card's time ruler)
}

const envBuckets = 80

// envelope is the loudness of a window of sound over time, in `n` steps from 0 to 100 (each file on its own scale).
func envelope(s []float32, n int) []uint8 {
	if len(s) < n {
		return nil
	}
	out := make([]float64, n)
	mx := 0.0
	for b := 0; b < n; b++ {
		lo, hi := b*len(s)/n, (b+1)*len(s)/n
		var e float64
		for _, v := range s[lo:hi] {
			e += float64(v) * float64(v)
		}
		out[b] = math.Sqrt(e / float64(hi-lo))
		if out[b] > mx {
			mx = out[b]
		}
	}
	res := make([]uint8, n)
	if mx <= 0 {
		return res
	}
	for b, v := range out {
		res[b] = uint8(math.Round(v / mx * 100))
	}
	return res
}

// Decoder reads mono 8 kHz samples of a window of one audio track.
type Decoder func(path string, ordinal int, start, dur float64) []float32

// FFDecode is the real decoder (ffmpeg).
func FFDecode(path string, ordinal int, start, dur float64) []float32 {
	return ffDecode(path, ordinal, start, dur, "")
}

// ffDecode is FFDecode through one more filter ("" = none).
func ffDecode(path string, ordinal int, start, dur float64, filter string) []float32 {
	if start < 0 {
		start = 0
	}
	clock := "0" // from the first thing in the file: mkvmerge starts these files at zero
	if e := strings.ToLower(filepath.Ext(path)); e == ".mkv" || e == ".mka" || e == ".webm" {
		clock = "1" // the times written in the file: mkvmerge keeps them, even when nothing begins at zero
	}
	cmd := exec.Command(media.Exe("ffmpeg"), "-v", "error", "-nostdin", "-seek_timestamp", clock, "-ss", strconv.FormatFloat(start, 'f', 3, 64), "-t",
		strconv.FormatFloat(dur, 'f', 3, 64), "-i", path, "-map", fmt.Sprintf("0:a:%d", ordinal), "-vn", "-ac", "1",
		// TrueHD can only be read from certain points: the missing start is filled with silence, so positions stay right
		"-af", filter+fmt.Sprintf("aresample=%d:async=1:first_pts=0", SR), "-f", "f32le", "-")
	done := make(chan struct{})
	var out []byte
	go func() { out, _ = cmd.Output(); close(done) }()
	select {
	case <-done:
	case <-time.After(300 * time.Second):
		_ = cmd.Process.Kill()
		<-done
	}
	n := len(out) / 4
	s := make([]float32, n)
	for i := range s {
		s[i] = math.Float32frombits(binary.LittleEndian.Uint32(out[i*4:]))
	}
	return s
}

// CheckTimes are the start times (seconds) of the sound windows that are compared. every = 0: 8 fixed spots (8 % ... 90 %
// of the film). Otherwise one window every `every` seconds from 4 % to 96 %, at most 30.
func CheckTimes(baseDur, win, every float64) []float64 {
	fixed := func() []float64 {
		out := make([]float64, len(fractions))
		for i, f := range fractions {
			out[i] = f*baseDur - win/2
		}
		return out
	}
	if every <= 0 {
		return fixed()
	}
	centers := []float64{0.04 * baseDur}
	c := every
	for c < 0.96*baseDur {
		centers = append(centers, c)
		c += every
	}
	centers = append(centers, 0.96*baseDur)
	if len(centers) < len(fractions) {
		return fixed()
	}
	if len(centers) > maxPoints {
		sel := make([]float64, maxPoints)
		for i := 0; i < maxPoints; i++ {
			sel[i] = centers[int(math.RoundToEven(float64(i)*float64(len(centers)-1)/float64(maxPoints-1)))]
		}
		centers = sel
	}
	out := make([]float64, len(centers))
	for i, x := range centers {
		out[i] = x - win/2
	}
	return out
}

// CandidateRatios are the speed ratios (donor/base) that could explain the two durations, most likely first. Ratio 1 is
// always tried when the lengths are close.
func CandidateRatios(baseDur, donorDur float64) []Ratio {
	if baseDur == 0 || donorDur == 0 {
		return nil
	}
	r := donorDur / baseDur
	var near []Ratio
	for _, k := range KnownRatios {
		if !k.isOne() && math.Abs(r-k.F()) < 0.006 {
			near = append(near, k)
		}
	}
	sort.SliceStable(near, func(i, j int) bool { return math.Abs(r-near[i].F()) < math.Abs(r-near[j].F()) })
	if math.Abs(r-1) < 0.0004 || math.Abs(donorDur-baseDur) <= 60 {
		if math.Abs(r-1) >= 0.0004 {
			near = append(near, Ratio{1, 1})
		} else {
			near = append([]Ratio{{1, 1}}, near...)
		}
	}
	if len(near) > 3 {
		near = near[:3]
	}
	return near
}

// ---- FFT (iterative radix-2)

func fft(a []complex128, inverse bool) {
	n := len(a)
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			a[i], a[j] = a[j], a[i]
		}
	}
	for l := 2; l <= n; l <<= 1 {
		ang := 2 * math.Pi / float64(l)
		if !inverse {
			ang = -ang
		}
		half := l / 2
		w := make([]complex128, half)
		for k := range w {
			w[k] = complex(math.Cos(ang*float64(k)), math.Sin(ang*float64(k)))
		}
		for i := 0; i < n; i += l {
			for k := 0; k < half; k++ {
				u, v := a[i+k], a[i+k+half]*w[k]
				a[i+k], a[i+k+half] = u+v, u-v
			}
		}
	}
	if inverse {
		s := complex(1/float64(n), 0)
		for i := range a {
			a[i] *= s
		}
	}
}

func bitLen(n int) int {
	l := 0
	for ; n > 0; n >>= 1 {
		l++
	}
	return l
}

// NccPeak says where `ref` (short) best matches inside `sig` (longer): (lag in samples, confidence 0..1).
func NccPeak(ref, sig []float32) (int, float64) {
	if len(ref) < SR*5 {
		return 0, 0
	}
	return nccPeak(ref, sig, SR, 1<<bitLen(len(sig)+len(ref)))
}

// nccPeak is NccPeak for any sample rate; size is the one of the Fourier transform (a power of two, at least len(sig)).
func nccPeak(ref, sig []float32, rate float64, size int) (int, float64) {
	n, m := len(ref), len(sig)
	if m < n {
		return 0, 0
	}
	var mr, ms float64
	for _, v := range ref {
		mr += float64(v)
	}
	for _, v := range sig {
		ms += float64(v)
	}
	mr /= float64(n)
	ms /= float64(m)
	z := make([]complex128, size) // sig in the real part, ref in the imaginary part: one FFT gives both spectra
	for i, v := range sig {
		z[i] = complex(float64(v)-ms, 0)
	}
	var refE float64
	for i, v := range ref {
		x := float64(v) - mr
		refE += x * x
		z[i] += complex(0, x)
	}
	fft(z, false)
	p := make([]complex128, size)
	for k := 0; k < size; k++ {
		zk, zn := z[k], z[(size-k)%size]
		cn := complex(real(zn), -imag(zn))
		s := (zk + cn) / 2
		r := (zk - cn) / complex(0, 2)
		p[k] = s * complex(real(r), -imag(r))
	}
	fft(p, true)
	cum := make([]float64, m+1)
	for i, v := range sig {
		x := float64(v) - ms
		cum[i+1] = cum[i] + x*x
	}
	den0 := math.Sqrt(math.Max(refE, 1e-9))
	cnt := m - n + 1
	ncc := make([]float64, cnt)
	k, peak := 0, math.Inf(-1)
	for i := 0; i < cnt; i++ {
		e := cum[i+n] - cum[i]
		ncc[i] = real(p[i]) / (math.Sqrt(math.Max(e, 1e-9)) * den0)
		if ncc[i] > peak {
			peak, k = ncc[i], i
		}
	}
	guard := int(0.2 * rate)
	other := 0.0
	lo, hi := max(0, k-guard), min(cnt, k+guard)
	for i := 0; i < cnt; i++ {
		if i >= lo && i < hi {
			continue
		}
		if a := math.Abs(ncc[i]); a > other {
			other = a
		}
	}
	if peak < 0.15 || peak < 1.6*other { // not a clear, unique match
		return k, 0
	}
	return k, peak
}

func pyRound(x float64, nd int) float64 {
	v, _ := strconv.ParseFloat(strconv.FormatFloat(x, 'f', nd, 64), 64)
	return v
}

func median(v []float64) float64 {
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2]) / 2
}

// Syncer measures the alignment of two tracks.
type Syncer struct {
	Decode Decoder
	plain  bool // the ordinary decoder
}

// NewSyncer uses ffmpeg to read the sound.
func NewSyncer() *Syncer { return &Syncer{Decode: FFDecode, plain: true} }

// MeasureOpts are the optional arguments of Measure.
type MeasureOpts struct {
	MaxShift float64 // seconds, default 60
	Win      float64 // seconds, default 40
	TolMS    float64 // default 60
	Ratio    *Ratio
	Progress func(pct float64)
	Every    float64
	Same     bool    // both tracks are in one file already checked: only its own drift matters (see coverage)
	LenDiff  float64 // seconds the donor is longer than the base (set by Measure)
	after    float64 // the places before this time are left out
}

// Measure says whether the donor's sound lines up with the base's, and by how much it must be shifted or stretched.
func (s *Syncer) Measure(basePath string, baseOrd int, donorPath string, donorOrd int, baseDur, donorDur float64, o MeasureOpts) SyncResult {
	if !s.plain { // a decoder of its own (only the music, a test): another computer could not do the same
		return s.measure(basePath, baseOrd, donorPath, donorOrd, baseDur, donorDur, o)
	}
	var r SyncResult
	w := media.Work{Name: "align", Do: "align", In: []string{basePath, donorPath}, Reply: &r, Cores: 1,
		Args: alignArgs{basePath, donorPath, baseOrd, donorOrd, baseDur, donorDur, o.MaxShift, o.Win, o.TolMS, o.Every, o.Ratio, o.Same}}
	if o.Same {
		w.Name = "aligned"
	}
	if o.Progress != nil {
		w.Tell = func(t media.Told) { o.Progress(t.P * 100) }
	}
	_ = media.ShareWork(w, func() { r = s.measure(basePath, baseOrd, donorPath, donorOrd, baseDur, donorDur, o) })
	return r
}

// alignArgs is Measure for another computer.
type alignArgs struct {
	Base, Donor                    string
	BaseOrd, DonorOrd              int
	BaseDur, DonorDur              float64
	MaxShift, Win, TolMS, EveryMin float64
	Ratio                          *Ratio
	Same                           bool
}

func (s *Syncer) measure(basePath string, baseOrd int, donorPath string, donorOrd int, baseDur, donorDur float64, o MeasureOpts) SyncResult {
	if o.MaxShift == 0 {
		o.MaxShift = 60
	}
	if o.Win == 0 {
		o.Win = 40
	}
	if o.TolMS == 0 {
		o.TolMS = 60
	}
	var cands []Ratio
	if o.Ratio != nil {
		cands = []Ratio{*o.Ratio}
	} else {
		cands = CandidateRatios(baseDur, donorDur)
	}
	if len(cands) == 0 {
		return SyncResult{Reason: fmt.Sprintf("durations too different (%.0fs vs %.0fs): another cut?", baseDur, donorDur)}
	}
	var res SyncResult
	for _, k := range cands {
		if math.Abs(k.F()-1) > 0.01 {
			// a film sped up by 4 % for European television: mkvmerge can only move the time stamps of the sound, not its
			// speed, and it would slide by a second and a half every 40 seconds
			if !res.OK && res.Reason == "" {
				res = SyncResult{Reason: "the sound runs 4 % faster or slower (European TV speed): it cannot be joined without being encoded again", Dur: baseDur}
			}
			continue
		}
		o.LenDiff = donorDur - baseDur*k.F()
		o.after = 0
		res = s.measureWith(k, basePath, baseOrd, donorPath, donorOrd, baseDur, o)
		if !res.OK && !o.Same && len(res.Points) > 0 && len(res.Points) < 3 {
			// the other places are only looked for around the first one that matches: when that one was a coincidence (a tune
			// played twice), nothing else is found. Once more, without it.
			o.after = res.Points[0].T + 1
			if again := s.measureWith(k, basePath, baseOrd, donorPath, donorOrd, baseDur, o); again.OK {
				res = again
			}
		}
		res.Dur = baseDur
		if res.OK {
			if k.isOne() && math.Abs(res.DelayMS) < tinyDelay {
				res.DelayMS = 0
			}
			return res
		}
	}
	return res
}

// tinyDelay (ms): below it nothing is moved. Nobody hears it, it is within the error of the measure, and the sound then
// goes into the new file without losing its first packets.
const tinyDelay = 10

func (s *Syncer) measureWith(k Ratio, basePath string, baseOrd int, donorPath string, donorOrd int, baseDur float64, o MeasureOpts) SyncResult {
	kf := k.F()
	slope := kf - 1
	times := CheckTimes(baseDur, o.Win, o.Every)
	// window is the donor's sound around a time, brought onto the base's time scale
	window := func(t, expected, margin float64) (float64, []float32) {
		s0 := math.Max(0, expected-margin*kf)
		raw := s.Decode(donorPath, donorOrd, s0, (o.Win+2*margin)*kf)
		if !k.isOne() && len(raw) > 2 { // bring the donor onto the base's time scale before comparing
			n := int(math.Ceil(float64(len(raw)-1) / kf))
			out := make([]float32, n)
			for j := range out {
				x := float64(j) * kf
				i0 := int(x)
				if i0 >= len(raw)-1 {
					out[j] = raw[len(raw)-1]
					continue
				}
				f := x - float64(i0)
				out[j] = float32(float64(raw[i0])*(1-f) + float64(raw[i0+1])*f)
			}
			raw = out
		}
		return s0, raw
	}
	audible := 0              // places with sound in the base
	var firstT, lastT float64 // first and last places that match
	var jumps []float64       // places that match only far from where they should be: seconds away
	var points, tried []SyncPoint
	var prevT, prevD float64
	havePrev := false
	for i, t := range times {
		if t < 0 || t+o.Win > baseDur || t < o.after {
			continue
		}
		var expected, margin float64
		if !havePrev {
			expected, margin = t, o.MaxShift
		} else {
			expected, margin = prevD+(t-prevT)*(1+slope), 6.0
		}
		heard := make(chan []float32, 1) // the two files are often on two drives: read at the same time
		go func() { heard <- s.Decode(basePath, baseOrd, t, o.Win) }()
		s0, raw := window(t, expected, margin)
		ref := <-heard
		lag, conf := NccPeak(ref, raw)
		if o.Progress != nil {
			o.Progress(float64(i+1) / float64(len(times)) * 100)
		}
		if loud(ref) {
			audible++
		}
		if conf <= 0 {
			if havePrev && margin < o.MaxShift && loud(ref) {
				// not where it should be: is it elsewhere? A scene more or less moves everything after it.
				w0, wide := window(t, expected, o.MaxShift)
				if l, cf := NccPeak(ref, wide); cf > 0 {
					if far := w0 + float64(l)*kf/SR - expected; math.Abs(far)*1000 > o.TolMS {
						jumps = append(jumps, far)
					}
				}
			}
			if len(tried) < maxPoints {
				tp := SyncPoint{T: pyRound(t, 1), Base: envelope(ref, envBuckets)}
				if len(raw) >= len(ref) {
					tp.Donor = envelope(raw[:len(ref)], envBuckets)
				}
				tried = append(tried, tp)
			}
			continue
		}
		donorT := s0 + float64(lag)*kf/SR // time in donor where base time t is found
		sp := SyncPoint{T: pyRound(t, 1), Offset: donorT - t, Conf: pyRound(conf, 2), Base: envelope(ref, envBuckets)}
		if lag >= 0 && lag+len(ref) <= len(raw) {
			sp.Donor = envelope(raw[lag:lag+len(ref)], envBuckets)
		}
		if len(points) == 0 {
			firstT = t
		}
		lastT = t
		points = append(points, sp)
		prevT, prevD, havePrev = t, donorT, true
	}
	if len(points) < 3 {
		return SyncResult{Reason: fmt.Sprintf("could not align the sound (only %d reliable points)", len(points)), Points: points, Tried: tried}
	}
	if j, ok := anotherCut(jumps, o.LenDiff); ok {
		return SyncResult{Reason: fmt.Sprintf("the sound jumps by %.1f s in the film: another cut", j), OtherCut: true, Points: points, Tried: tried}
	}
	// a few matching places at one end say nothing about the rest of the film
	if !o.Same && baseDur > 300 && (lastT-firstT < 0.45*baseDur || len(points)*3 < audible) {
		return SyncResult{Reason: fmt.Sprintf("the sound matches at %d places of %d only: not sure enough", len(points), audible), Points: points, Tried: tried}
	}
	// donor_time = base_time * k + a
	avals := make([]float64, len(points))
	for i, p := range points {
		avals[i] = (p.T + p.Offset) - kf*p.T
	}
	a := median(avals)
	maxResid := 0.0
	for _, v := range avals {
		if r := math.Abs(v-a) * 1000; r > maxResid {
			maxResid = r
		}
	}
	if maxResid > o.TolMS {
		return SyncResult{Reason: fmt.Sprintf("sound drifts by up to %.0f ms: different cut or speed", maxResid), OtherCut: true, Points: points, Tried: tried}
	}
	var scale *[2]int
	if !k.isOne() { // map donor timestamps onto the base timeline: base_time = (donor_time - a) / k
		scale = &[2]int{k.Den, k.Num}
	}
	var cs float64
	for _, p := range points {
		cs += p.Conf
	}
	return SyncResult{OK: true, Reason: "ok", DelayMS: pyRound(-a/kf*1000, 1), Scale: scale, Ratio: k.String(), Points: points,
		MaxResidMS: pyRound(maxResid, 1), Confidence: pyRound(cs/float64(len(points)), 2)}
}

// loud is false for a window with (almost) no sound: nothing can be expected to match there.
func loud(s []float32) bool {
	var e float64
	for _, v := range s {
		e += float64(v) * float64(v)
	}
	return len(s) > 0 && math.Sqrt(e/float64(len(s))) > 0.001
}

// anotherCut decides from the places found far from where they should be. One alone may be a tune played twice, unless it
// is off by just what the two lengths differ; two that agree, or three, are another cut.
func anotherCut(jumps []float64, lenDiff float64) (float64, bool) {
	for i, a := range jumps {
		if math.Abs(lenDiff) > 1 && math.Abs(a-lenDiff) < 2 {
			return a, true
		}
		for _, b := range jumps[i+1:] {
			if math.Abs(a-b) < 1 {
				return a, true
			}
		}
	}
	if len(jumps) >= 3 {
		return jumps[0], true
	}
	return 0, false
}

// CheckAligned: after muxing, the added track must sit at offset ~0 against the base's own track (same file).
func (s *Syncer) CheckAligned(path string, baseOrd, newOrd int, dur, tolMS float64, every float64) (bool, string) {
	ok, msg, _ := s.checkAligned(path, baseOrd, newOrd, dur, tolMS, every)
	return ok, msg
}

// checkAligned is CheckAligned with the measure itself, for the report of a failure.
func (s *Syncer) checkAligned(path string, baseOrd, newOrd int, dur, tolMS float64, every float64) (bool, string, SyncResult) {
	one := Ratio{1, 1}
	r := s.Measure(path, baseOrd, path, newOrd, dur, dur, MeasureOpts{MaxShift: 3, TolMS: tolMS, Ratio: &one, Every: every, Same: true})
	if !r.OK {
		return false, r.Reason, r
	}
	worst := 0.0
	for _, p := range r.Points {
		if a := math.Abs(p.Offset) * 1000; a > worst {
			worst = a
		}
	}
	if worst > tolMS {
		return false, fmt.Sprintf("added track is %.0f ms out of sync", worst), r
	}
	return true, fmt.Sprintf("aligned within %.0f ms", worst), r
}

// alignedLikeItsSource: the added track against the very same track in the file it comes from. It is used when the new
// file holds no sound to compare it with: the track the delay was measured on was not kept, or the only one there is in
// another language.
func (s *Syncer) alignedLikeItsSource(donor string, t PlanTrack, path string, newOrd int, dur, tolMS float64, every float64) (bool, string) {
	ok, msg, _ := s.likeItsSource(donor, t, path, newOrd, dur, tolMS, every)
	return ok, msg
}

// likeItsSource is alignedLikeItsSource with the measure itself, for the report of a failure.
func (s *Syncer) likeItsSource(donor string, t PlanTrack, path string, newOrd int, dur, tolMS float64, every float64) (bool, string, SyncResult) {
	k := Ratio{1, 1}
	if t.Scale != nil {
		k = Ratio{t.Scale[1], t.Scale[0]}
	}
	// place in the donor of what is heard at the time t of the new file: t*k + a, and the delay asked for is -a/k
	r := s.Measure(path, newOrd, donor, t.Ordinal, dur, dur*k.F(), MeasureOpts{MaxShift: math.Abs(t.DelayMS)/1000 + 3, TolMS: tolMS, Ratio: &k, Every: every, Same: true})
	if !r.OK {
		return false, r.Reason, r
	}
	if off := math.Abs(r.DelayMS - t.DelayMS); off > tolMS {
		return false, fmt.Sprintf("added track is %.0f ms out of sync", off), r
	}
	return true, "aligned with its source", r
}
