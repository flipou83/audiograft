package mux

import (
	"context"
	"crypto/md5"
	"encoding/binary"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

const rate = 48000

// soundtrack is a reproducible noise that never repeats, with a silent second at the start.
func soundtrack(secs int, seed uint64) []int16 {
	out := make([]int16, secs*rate)
	x := seed*0x9E3779B97F4A7C15 + 1
	v := 0.0
	for i := rate; i < len(out); i++ {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		v = 0.7*v + 0.3*float64(int32(uint32(x)))/math.MaxInt32 // most of it under 4 kHz, like a film
		out[i] = int16(12000 * v * (1 + 0.6*math.Sin(float64(i)/rate*2)))
	}
	return out
}

func encode(t *testing.T, pcm []int16, out string, codec ...string) {
	t.Helper()
	cmd := exec.Command("ffmpeg", append(append([]string{"-v", "error", "-y", "-f", "s16le", "-ar", "48000", "-ac", "1", "-i", "-", "-af", "pan=5.1|c0=c0|c1=c0|c2=0.5*c0|c3=0*c0|c4=0.3*c0|c5=0.3*c0", "-strict", "-2",
		"-metadata:s:a:0", "language=fre", "-metadata:s:a:0", "title=Voix"}, codec...), out)...)
	in, _ := cmd.StdinPipe()
	go func() { _ = binary.Write(in, binary.LittleEndian, pcm); in.Close() }()
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
}

func decode(t *testing.T, path string) []int16 {
	t.Helper()
	cmd := exec.Command("ffmpeg", "-v", "error", "-i", path, "-af", "pan=mono|c0=c0,aresample=async=1:min_hard_comp=0.01:first_pts=0", "-ar", "48000", "-f", "s16le", "-")
	var complaint []byte
	b, err := cmd.Output()
	if ee, ok := err.(*exec.ExitError); ok {
		complaint = ee.Stderr
	}
	if err != nil || len(complaint) > 0 {
		t.Fatalf("%v %s", err, complaint)
	}
	out := make([]int16, len(b)/2)
	for i := range out {
		out[i] = int16(binary.LittleEndian.Uint16(b[2*i:]))
	}
	return out
}

// offsetAt is how many ms later than in a the sound of a at second s is heard in b, and how much they are alike there.
func offsetAt(a, b []int16, s, secs, around float64) (ms, like float64) {
	n, from, r := int(secs*rate), int(s*rate), int(around*rate)
	like = -1
	for d := -r; d <= r; d += 8 {
		if from+d < 0 || from+d+n > len(b) || from+n > len(a) {
			continue
		}
		var xy, xx, yy float64
		for i := 0; i < n; i += 7 {
			x, y := float64(a[from+i]), float64(b[from+d+i])
			xy, xx, yy = xy+x*y, xx+x*x, yy+y*y
		}
		if c := xy / math.Sqrt(xx*yy+1); c > like {
			like, ms = c, float64(d)/rate*1000
		}
	}
	return ms, like
}

// Every codec: the film has two seconds more than the sound at 20 s, and the sound 1.234 s more than the film at 40 s.
func TestASoundIsPutTogetherAgain(t *testing.T) {
	for _, p := range []string{"ffmpeg", "mkvmerge"} {
		if _, err := exec.LookPath(p); err != nil {
			t.Skip(p)
		}
	}
	film := soundtrack(60, 1)
	other := soundtrack(5, 7)
	extra := other[2*rate : 2*rate+59232]
	at := func(s float64) int { return int(s * rate) }
	var donor []int16
	donor = append(donor, film[:at(20)]...)
	donor = append(donor, film[at(22):at(40)]...)
	donor = append(donor, extra...)
	donor = append(donor, film[at(40):]...)
	st := []Stretch{{0, 20, 0}, {22, 40, -2}, {40, 60, 1.234 - 2}}
	for _, c := range []struct {
		name string
		args []string
		half float64 // half a packet, ms
	}{
		{"ac3", []string{"-c:a", "ac3", "-b:a", "448k"}, 16}, {"eac3", []string{"-c:a", "eac3", "-b:a", "448k"}, 16}, {"dts", []string{"-c:a", "dca", "-b:a", "1509k"}, 5.4},
		{"truehd", []string{"-c:a", "truehd"}, 0.5}, {"aac", []string{"-c:a", "aac", "-b:a", "384k"}, 10.7}, {"flac", []string{"-c:a", "flac"}, 48},
		{"opus", []string{"-c:a", "libopus", "-b:a", "256k", "-mapping_family", "1"}, 10}, {"pcm", []string{"-c:a", "pcm_s16le"}, 20},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			src, out := filepath.Join(dir, "s.mka"), filepath.Join(dir, "o.mka")
			encode(t, donor, src, c.args...)
			far, err := Glue(context.Background(), src, []int{0}, st, out)
			if err != nil {
				t.Fatal(err)
			}
			was, now := decode(t, src), decode(t, out)
			lag, _ := offsetAt(film, was, 10, 0.5, 0.05) // the delay of the encoder itself
			for _, s := range []float64{5, 19.3, 22.2, 39.3, 40.2, 59} {
				ms, like := offsetAt(film, now, s, 0.5, 0.3)
				t.Logf("at %4.1f s: %6.2f ms, alike %.3f", s, ms-lag, like)
				if math.Abs(ms-lag) > c.half+0.7 || like < 0.8 {
					t.Errorf("at %.1f s: %.2f ms out of place, alike %.3f", s, ms-lag, like)
				}
			}
			if far*1000 > c.half+0.1 {
				t.Errorf("a stretch is %.1f ms from its place", far*1000)
			}
			for i := at(20.1); i < at(21.9); i++ {
				if now[i] > 60 || now[i] < -60 {
					t.Fatalf("what the sound lacks is not silent: %d at %.3f s", now[i], float64(i)/rate)
				}
			}
			if d := float64(len(now))/rate - 60; math.Abs(d) > 0.1 {
				t.Errorf("%.3f s more than the film", d)
			}
			if got := descr(t, out); got != descr(t, src) {
				t.Errorf("another description: %s", got)
			}
			had := packetSums(t, src, dir)
			for s := range packetSums(t, out, dir) { // nothing was encoded: every packet comes from the track
				if !had[s] {
					t.Fatal("a packet that the track did not have")
				}
			}
		})
	}
}

func descr(t *testing.T, p string) string {
	b, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_name,profile,channels,channel_layout,sample_rate:stream_tags=language,title", "-of", "csv=p=0", p).Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func packetSums(t *testing.T, p, dir string) map[[16]byte]bool {
	t.Helper()
	plain := filepath.Join(dir, "sums")
	if err := plainTrack(context.Background(), p, 0, plain); err != nil {
		t.Fatal(err)
	}
	tr, err := readTrack(plain)
	if err != nil {
		t.Fatal(err)
	}
	f, _ := os.ReadFile(plain)
	out := map[[16]byte]bool{}
	for _, x := range tr.packets {
		out[md5.Sum(f[x.at:x.at+int64(x.size)])] = true
	}
	return out
}
