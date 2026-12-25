package usenet

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func vint(x uint64) []byte {
	var o []byte
	for {
		c := byte(x & 0x7f)
		x >>= 7
		if x > 0 {
			o = append(o, c|0x80)
		} else {
			return append(o, c)
		}
	}
}
func block5(body []byte, data []byte) []byte {
	b := append(vint(uint64(len(body))), body...)
	o := binary.LittleEndian.AppendUint32(nil, crc32.ChecksumIEEE(b))
	return append(append(o, b...), data...)
}
func cat(p ...[]byte) (o []byte) {
	for _, x := range p {
		o = append(o, x...)
	}
	return
}

// stored RAR5 volumes of vol bytes of data each
func rar5Set(name string, data []byte, vol int) (out [][]byte) {
	for i := 0; i*vol < len(data); i++ {
		d := data[i*vol : min(len(data), (i+1)*vol)]
		more := (i+1)*vol < len(data)
		o := []byte("Rar!\x1a\x07\x01\x00")
		if i == 0 {
			o = append(o, block5(cat(vint(1), vint(0), vint(1)), nil)...)
		} else {
			o = append(o, block5(cat(vint(1), vint(0), vint(3), vint(uint64(i))), nil)...)
		}
		hf := uint64(2)
		if i > 0 {
			hf |= 8
		}
		if more {
			hf |= 16
		}
		crc := crc32.ChecksumIEEE(d)
		if !more {
			crc = crc32.ChecksumIEEE(data)
		}
		h := cat(vint(2), vint(hf), vint(uint64(len(d))), vint(4), vint(uint64(len(data))), vint(0o644), binary.LittleEndian.AppendUint32(nil, crc),
			vint(0), vint(1), vint(uint64(len(name))), []byte(name))
		o = append(o, block5(h, d)...)
		e := uint64(0)
		if more {
			e = 1
		}
		out = append(out, append(o, block5(cat(vint(5), vint(0), vint(e)), nil)...))
	}
	return
}
func block4(typ byte, fl uint16, rest []byte) []byte {
	b := cat([]byte{typ}, binary.LittleEndian.AppendUint16(nil, fl), binary.LittleEndian.AppendUint16(nil, uint16(7+len(rest))), rest)
	return append(binary.LittleEndian.AppendUint16(nil, uint16(crc32.ChecksumIEEE(b))), b...)
}
func rar4Set(name string, data []byte, vol int) (out [][]byte) {
	le := binary.LittleEndian
	for i := 0; i*vol < len(data); i++ {
		d := data[i*vol : min(len(data), (i+1)*vol)]
		mf, ff := uint16(0x11), uint16(0x8000)
		if i == 0 {
			mf |= 0x100
		} else {
			ff |= 1
		}
		if (i+1)*vol < len(data) {
			ff |= 2
		}
		crc := crc32.ChecksumIEEE(d)
		if ff&2 == 0 {
			crc = crc32.ChecksumIEEE(data)
		}
		h := cat(le.AppendUint32(nil, uint32(len(d))), le.AppendUint32(nil, uint32(len(data))), []byte{3}, le.AppendUint32(nil, crc), le.AppendUint32(nil, 0x5a218000),
			[]byte{20, 0x30}, le.AppendUint16(nil, uint16(len(name))), le.AppendUint32(nil, 0o100644), []byte(name))
		out = append(out, cat([]byte("Rar!\x1a\x07\x00"), block4(0x73, mf, make([]byte, 6)), block4(0x74, ff, h), d, block4(0x7b, 0x4000|ff>>1&1, nil)))
	}
	return
}

const art = 716800

type fake struct{ bodies map[string][]byte }

func yenc(name string, total, begin int, d []byte) []byte {
	var o bytes.Buffer
	fmt.Fprintf(&o, "=ybegin part=1 line=128 size=%d name=%s\r\n=ypart begin=%d end=%d\r\n", total, name, begin+1, begin+len(d))
	col := 0
	for _, b := range d {
		c := b + 42
		if c == 0 || c == '\n' || c == '\r' || c == '=' || (col == 0 && c == '.') {
			o.WriteByte('=')
			c += 64
			col++
		}
		o.WriteByte(c)
		if col++; col >= 128 {
			o.WriteString("\r\n")
			col = 0
		}
	}
	fmt.Fprintf(&o, "\r\n=yend size=%d part=1\r\n", len(d))
	return o.Bytes()
}
func (f *fake) post(z *NZB, subject string, d []byte) {
	x := File{Subject: subject}
	for i, p := 0, 0; p < len(d); i, p = i+1, p+art {
		id := fmt.Sprintf("%d.%d@x", len(z.Files), i)
		if i < 40 { // the test never reads further
			f.bodies[id] = yenc(subject, len(d), p, d[p:min(len(d), p+art)])
		}
		x.Segments = append(x.Segments, Segment{Number: i + 1, ID: id, Bytes: art})
	}
	z.Files = append(z.Files, x)
}
func (f *fake) serve(c net.Conn) {
	defer c.Close()
	fmt.Fprint(c, "200 hi\r\n")
	s := bufio.NewScanner(c)
	for s.Scan() {
		l := s.Text()
		id := strings.Trim(l[strings.IndexByte(l+" ", ' '):], " <>")
		b, ok := f.bodies[id]
		switch {
		case !ok:
			fmt.Fprint(c, "430 no\r\n")
		case strings.HasPrefix(l, "STAT"):
			fmt.Fprintf(c, "223 0 <%s>\r\n", id)
		default:
			fmt.Fprint(c, "222 body\r\n")
			c.Write(b)
			fmt.Fprint(c, ".\r\n")
		}
	}
}

func TestHeadMeasure(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	src := t.TempDir() + "/film.mkv" // a small film, heavy enough for several volumes
	if out, err := exec.Command("ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc2=s=1280x720:d=8", "-f", "lavfi", "-i", "sine=d=8", "-f", "lavfi", "-i", "sine=f=900:d=8",
		"-map", "0", "-map", "1", "-map", "2", "-c:v", "mpeg4", "-q:v", "1", "-c:a:0", "ac3", "-c:a:1", "flac", "-metadata:s:a:0", "language=eng", "-metadata:s:a:1", "language=fra", src).CombinedOutput(); err != nil {
		t.Skip(string(out))
	}
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if d := os.Getenv("HEAD_OUT"); d != "" {
		dir = d
	}
	const vol = 5 << 20
	sets := map[string][][]byte{"rar5": rar5Set("Film.2020.mkv", data, vol), "rar4": rar4Set("Film.2020.mkv", data, vol), "raw": {data},
		"7z-copy": {cat([]byte("7z\xbc\xaf\x27\x1c\x00\x04"), make([]byte, 24), data)}}
	for kind, vols := range sets {
		for _, shuffled := range []bool{false, true} {
			f, z := &fake{map[string][]byte{}}, &NZB{}
			for i := range vols {
				k := i
				name := fmt.Sprintf("film.part%02d.%s", i+1, kind)
				if shuffled { // obfuscated: no meaning in the names, first volume last
					k = len(vols) - 1 - i
					name = fmt.Sprintf("a8f3%02d", i)
				}
				f.post(z, name, vols[k])
				if !shuffled && strings.HasPrefix(kind, "rar") {
					os.WriteFile(fmt.Sprintf("%s/%s.part%d.rar", dir, kind, i+1), vols[k], 0o644)
				}
			}
			a, b := net.Pipe()
			go f.serve(b)
			n, err := Dial(a, "", "")
			if err != nil {
				t.Fatal(err)
			}
			in, head, err := Head(n, z, 8<<20, 200)
			if err != nil {
				t.Errorf("%s shuffled=%v: %v", kind, shuffled, err)
				continue
			}
			if len(head) < 1<<20 || !bytes.Equal(head, data[:len(head)]) {
				t.Errorf("%s: bytes differ from the film", kind)
			}
			p := dir + "/head.mkv"
			os.WriteFile(p, head, 0o644)
			out, _ := exec.Command("ffprobe", "-v", "error", "-select_streams", "a", "-show_entries", "stream=codec_name,profile,channels:stream_tags=language", "-of", "csv=p=0", p).Output()
			if o := string(out); !strings.Contains(o, "eng") || !strings.Contains(o, "fra") {
				t.Errorf("%s: the tracks are not read: %q", kind, o)
			}
			t.Logf("%-7s obfuscated=%-5v articles=%d wire=%.1f MB of %.0f MB, inner=%q -> %s", kind, shuffled, n.Bodies, float64(n.Wire)/(1<<20), float64(len(data))/(1<<20),
				in.Name, strings.ReplaceAll(strings.TrimSpace(string(out)), "\n", " | "))
			a.Close()
		}
	}
}

// NZB files as they come: another alphabet, compressed, a password.
func TestParseNZB(t *testing.T) {
	doc := []byte("<?xml version=\"1.0\" encoding=\"iso-8859-1\" ?>\n<!DOCTYPE nzb PUBLIC \"-//newzBin//DTD NZB 1.1//EN\" \"http://www.newzbin.com/DTD/nzb/nzb-1.1.dtd\">\n" +
		"<nzb xmlns=\"http://www.newzbin.com/DTD/2003/nzb\"><head><meta type=\"password\">x</meta></head><file subject=\"Am\xe9lie &quot;a.mkv&quot; yEnc\"><segments><segment bytes=\"5\" number=\"2\">b@x</segment><segment bytes=\"5\" number=\"1\">a@x</segment></segments></file></nzb>")
	var z bytes.Buffer
	w := gzip.NewWriter(&z)
	_, _ = w.Write(doc)
	_ = w.Close()
	for _, b := range [][]byte{doc, z.Bytes()} {
		n, err := ParseNZB(b)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(n.Files[0].Subject, "Amélie") || n.Files[0].Segments[0].ID != "a@x" || !n.Password() {
			t.Fatalf("%+v", n)
		}
	}
	if _, err := ParseNZB([]byte("<html>limit reached</html>")); err == nil {
		t.Fatal("a web page is not an NZB")
	}
}

func FuzzLocate(f *testing.F) {
	f.Add(rar5Set("Film.mkv", make([]byte, 300), 200)[0])
	f.Add(rar4Set("Film.mkv", make([]byte, 300), 200)[0])
	f.Fuzz(func(t *testing.T, b []byte) { _, _ = Locate(b) })
}

func TestEncryptedHeadersRefused(t *testing.T) {
	b := cat([]byte("Rar!\x1a\x07\x01\x00"), block5(cat(vint(4), vint(0), vint(0), vint(0), []byte{15}, make([]byte, 16)), nil))
	if in, err := Locate(b); err == nil || !in.Encrypted {
		t.Fatal("encrypted headers must be reported")
	}
	for i := 0; i < len(b); i++ { // damaged input must never crash
		_, _ = Locate(b[:i])
	}
	r := rar4Set("a.mkv", make([]byte, 300), 200)[0]
	for i := range r[:80] {
		c := append([]byte(nil), r...)
		c[i] ^= 0xff
		_, _ = Locate(c)
	}
}

// Sizes that overflow must be refused, not followed.
func TestAbsurdNameLength(t *testing.T) {
	h := cat(vint(2), vint(2), vint(10), vint(0), vint(10), vint(0), vint(0), vint(0), vint(1<<63-1), []byte("Film.mkv"))
	if _, err := Locate(cat([]byte("Rar!\x1a\x07\x01\x00"), block5(h, nil), make([]byte, 100))); err == nil {
		t.Fatal("accepted")
	}
}

// What the names inside an archive say: a Unicode name, a name without a meaning, the image of a disc.
func TestNamesInsideTheArchive(t *testing.T) {
	big := func(v [][]byte, at int) []byte { // the first volume says that the whole file is huge
		binary.LittleEndian.PutUint32(v[0][at:], 2<<30)
		return v[0]
	}
	mkv := cat(ebml, make([]byte, 4000))
	r4 := func(name string, d []byte) []byte { return big(rar4Set(name, d, 1000), 7+13+11) }
	if in, err := Locate(r4("a8f3c2", mkv)); err != nil || !in.First || !in.Stored {
		t.Errorf("no meaning: %+v %v", in, err)
	}
	u := r4("Amélie.mkv\x00\x01\x02", mkv)
	binary.LittleEndian.PutUint16(u[7+13+3:], binary.LittleEndian.Uint16(u[7+13+3:])|0x200)
	if in, err := Locate(u); err != nil || in.Name != "Amélie.mkv" {
		t.Errorf("unicode: %+v %v", in, err)
	}
	var no *NotUsable
	if _, err := Locate(r4("DISC.ISO", mkv[4:])); !errors.As(err, &no) {
		t.Errorf("a disc: %v", err)
	}
	if _, err := Locate(r4("abcdef", mkv[4:])); err == nil || errors.As(err, &no) {
		t.Errorf("unknown must stay unknown: %v", err)
	}
	if in, err := Locate(rar4Set("film.avi", cat([]byte("RIFF1234AVI "), make([]byte, 4000)), 1000)[1]); err != nil || in.First {
		t.Errorf("the second volume is not the start: %+v %v", in, err)
	}
	if in, err := Locate(rar5Set("film.mkv", mkv, 1000)[1]); err != nil || in.First {
		t.Errorf("rar5, second volume: %+v %v", in, err)
	}
}

// The posts of 24 December 2026 that could not be read (49 of 180): names without a meaning, in any order, and the first
// volume beyond the first twelve. "rar4: no video in the bytes read" was the answer of a volume of the middle whose film has no real name inside either.
func TestTheFirstVolumeIsFoundAmongMany(t *testing.T) {
	data := cat(ebml, bytes.Repeat([]byte("picture "), 5<<20)) // 40 MB
	for kind, vols := range map[string][][]byte{"rar4": rar4Set("a8f3c2.mkv", data, 1<<20), "rar5": rar5Set("a8f3c2.mkv", data, 1<<20)} {
		f, z := &fake{map[string][]byte{}}, &NZB{}
		for i := 0; i < 10; i++ { // the repair files are named like the rest, and of another size
			f.post(z, fmt.Sprintf("x%02d", i), bytes.Repeat([]byte("PAR2\x00PKT"), art/8*(i+3)))
		}
		for i := range vols {
			f.post(z, fmt.Sprintf("y%02d", i), vols[(i+10)%len(vols)]) // the first volume is the 31st
		}
		a, b := net.Pipe()
		go f.serve(b)
		n, err := Dial(a, "", "")
		if err != nil {
			t.Fatal(err)
		}
		_, head, err := Head(n, z, 8<<20, MaxTry)
		if err != nil || !bytes.HasPrefix(head, ebml) {
			t.Errorf("%s: %v", kind, err)
		}
		if n.Bodies > 34 {
			t.Errorf("%s: %d articles read", kind, n.Bodies)
		}
		a.Close()
	}
}

// Some news servers say 451 ("removed on request") or 423 for an article that is not there; SABnzbd reads them the same way.
func TestRemovedArticlesAreMissing(t *testing.T) {
	for line, want := range map[string]error{"430 no such article": nil, "451 removed": nil, "423 no such article": nil, "480 log in first": &Refusal{}} {
		a, b := net.Pipe()
		go func() {
			r := bufio.NewReader(b)
			_, _ = b.Write([]byte("200 hello\r\n"))
			_, _ = r.ReadString('\n')
			_, _ = b.Write([]byte(line + "\r\n"))
		}()
		n, err := Dial(a, "", "")
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := n.Exists("x@y"); ok || (err == nil) != (want == nil) {
			t.Errorf("%s: %v %v", line, ok, err)
		}
		a.Close()
		b.Close()
	}
}
