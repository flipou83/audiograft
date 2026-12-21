package engine

import (
	"compress/gzip"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"math"
	"math/rand"
	"os"
	"testing"
)

func loadSyncGolden(t *testing.T) (g struct {
	NCC []struct {
		Ref, Sig string
		Lag      int
		Conf     float64
		Off      int
	} `json:"ncc"`
	Times []struct {
		Base, Win, Every float64
		Times            []float64
	} `json:"times"`
	Ratios []struct {
		Base, Donor float64
		Ratios      []string
	} `json:"ratios"`
}) {
	f, err := os.Open("testdata/golden_sync.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.NewDecoder(z).Decode(&g); err != nil {
		t.Fatal(err)
	}
	return
}

func f32s(t *testing.T, b64 string) []float32 {
	b, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]float32, len(b)/4)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:]))
	}
	return out
}

func TestNccPeakMatchesNumpy(t *testing.T) {
	g := loadSyncGolden(t)
	for i, c := range g.NCC {
		lag, conf := NccPeak(f32s(t, c.Ref), f32s(t, c.Sig))
		if conf == 0 && c.Conf == 0 {
			continue // "no clear match": the lag is meaningless
		}
		if lag != c.Lag || math.Abs(conf-c.Conf) > 1e-3 {
			t.Fatalf("case %d: got lag %d conf %.5f, numpy says lag %d conf %.5f", i, lag, conf, c.Lag, c.Conf)
		}
	}
}

func TestCheckTimesMatchPython(t *testing.T) {
	for _, c := range loadSyncGolden(t).Times {
		got := CheckTimes(c.Base, c.Win, c.Every)
		if len(got) != len(c.Times) {
			t.Fatalf("%+v: %d times, want %d", c, len(got), len(c.Times))
		}
		for i := range got {
			if math.Abs(got[i]-c.Times[i]) > 1e-9 {
				t.Fatalf("%v/%v/%v #%d: %v want %v", c.Base, c.Win, c.Every, i, got[i], c.Times[i])
			}
		}
	}
}

func TestCandidateRatiosMatchPython(t *testing.T) {
	for _, c := range loadSyncGolden(t).Ratios {
		got := CandidateRatios(c.Base, c.Donor)
		var s []string
		for _, r := range got {
			s = append(s, r.String())
		}
		// Python prints Fraction(1, 1) as "1", Fraction(1001, 1000) as "1001/1000"
		want := c.Ratios
		for i := range want {
			if want[i] == "1" {
				want[i] = "1/1"
			}
		}
		if len(s) != len(want) {
			t.Fatalf("%v vs %v: %v want %v", c.Base, c.Donor, s, want)
		}
		for i := range s {
			if s[i] != want[i] {
				t.Fatalf("%v vs %v: %v want %v", c.Base, c.Donor, s, want)
			}
		}
	}
}

// track makes a fake film soundtrack: noise with a few loud events, so a shifted copy can be recognised.
func track(seconds int, seed int64) []float32 {
	r := rand.New(rand.NewSource(seed))
	s := make([]float32, seconds*SR)
	for i := range s {
		s[i] = float32(r.NormFloat64() * 0.2)
	}
	return s
}

func decodeFrom(tracks map[string][]float32) Decoder {
	return func(path string, ord int, start, dur float64) []float32 {
		s := tracks[path]
		a := int(start * SR)
		b := a + int(dur*SR)
		if a > len(s) {
			return nil
		}
		if b > len(s) {
			b = len(s)
		}
		return append([]float32(nil), s[a:b]...)
	}
}

// shifted is `s` delayed by `delay` seconds (the donor starts later than the base).
func shifted(s []float32, delay float64) []float32 {
	d := int(delay * SR)
	out := make([]float32, len(s))
	for i := range out {
		if j := i - d; j >= 0 && j < len(s) {
			out[i] = s[j]
		}
	}
	return out
}

func TestMeasureFindsADelayAndRejectsADrift(t *testing.T) {
	base := track(300, 1)
	sy := &Syncer{Decode: decodeFrom(map[string][]float32{"base": base, "donor": shifted(base, 2.5), "other": track(300, 99)})}
	r := sy.Measure("base", 0, "donor", 0, 300, 300, MeasureOpts{MaxShift: 8})
	if !r.OK || math.Abs(r.DelayMS-(-2500)) > 5 {
		t.Fatalf("a donor that starts 2.5 s later should be found at -2500 ms: %+v", r)
	}
	if r.Scale != nil {
		t.Fatalf("same speed: no scale, got %v", r.Scale)
	}
	bad := sy.Measure("base", 0, "other", 0, 300, 300, MeasureOpts{MaxShift: 8})
	if bad.OK {
		t.Fatalf("an unrelated sound must be refused: %+v", bad)
	}
	far := sy.Measure("base", 0, "donor", 0, 300, 520, MeasureOpts{})
	if far.OK || far.Reason == "" {
		t.Fatalf("durations too different must be refused: %+v", far)
	}
}

func TestCheckAlignedAfterMuxing(t *testing.T) {
	base := track(300, 5)
	sy := &Syncer{Decode: decodeFrom(map[string][]float32{"f": base})}
	ok, msg := sy.CheckAligned("f", 0, 0, 300, 60, 0)
	if !ok {
		t.Fatalf("a track against itself is aligned: %s", msg)
	}
}

func TestMeasureKeepsTheShapeOfTheSoundForTheCard(t *testing.T) {
	base := track(300, 1)
	sy := &Syncer{Decode: decodeFrom(map[string][]float32{"base": base, "donor": shifted(base, 2.5), "other": track(300, 99)})}
	r := sy.Measure("base", 0, "donor", 0, 300, 300, MeasureOpts{MaxShift: 8})
	if !r.OK || len(r.Points) == 0 {
		t.Fatalf("%+v", r)
	}
	for _, p := range r.Points {
		if len(p.Base) != envBuckets || len(p.Donor) != envBuckets {
			t.Fatalf("a point must carry both shapes: %d %d", len(p.Base), len(p.Donor))
		}
		// placed where it was found, the two shapes must look alike
		var d float64
		for i := range p.Base {
			d += math.Abs(float64(p.Base[i]) - float64(p.Donor[i]))
		}
		if d/float64(envBuckets) > 15 {
			t.Fatalf("aligned shapes differ by %.1f on average", d/float64(envBuckets))
		}
	}
	bad := sy.Measure("base", 0, "other", 0, 300, 300, MeasureOpts{MaxShift: 8})
	if bad.OK || len(bad.Points)+len(bad.Tried) == 0 {
		t.Fatalf("a refused version must still show where it was compared: %+v", bad)
	}
	if env := envelope(make([]float32, 10), envBuckets); env != nil {
		t.Fatal("too short a sound has no shape")
	}
}
