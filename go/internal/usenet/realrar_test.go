package usenet

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// The same reading on archives made by the real programs (rar, 7z), in volumes, as they are posted: the first article
// of the first volume must give the start of the film, byte for byte, without unpacking anything.
func TestRealArchives(t *testing.T) {
	dir := t.TempDir()
	film := filepath.Join(dir, "Film.2020.mkv")
	noise := make([]byte, 40<<20)
	_, _ = rand.Read(noise)
	copy(noise, "\x1a\x45\xdf\xa3") // it starts like a mkv
	if err := os.WriteFile(film, noise, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		name, prog string
		args       []string
		want       string // "" = read, else a word of the error
	}{
		{"rar5 stored", "rar", []string{"a", "-m0", "-v10m", "-ep", "-idq"}, ""},
		{"rar4 stored", "rar", []string{"a", "-ma4", "-m0", "-v10m", "-ep", "-idq"}, ""},
		{"rar5 with recovery data", "rar", []string{"a", "-m0", "-rr5", "-v10m", "-ep", "-idq"}, ""},
		{"rar4 old names", "rar", []string{"a", "-ma4", "-m0", "-vn", "-v10m", "-ep", "-idq"}, ""},
		{"rar5 with a password", "rar", []string{"a", "-m0", "-psecret", "-v10m", "-ep", "-idq"}, "?"},
		{"rar5, names hidden too", "rar", []string{"a", "-m0", "-hpsecret", "-v10m", "-ep", "-idq"}, "?"},
		{"rar5 compressed", "rar", []string{"a", "-m3", "-v10m", "-ep", "-idq"}, "?"},
		{"7z stored", "7z", []string{"a", "-mx0", "-v10m", "-bso0"}, ""},
		{"7z compressed", "7z", []string{"a", "-mx1", "-v10m", "-bso0"}, "?"},
	} {
		if _, err := exec.LookPath(x.prog); err != nil {
			t.Logf("%s: %s is not installed", x.name, x.prog)
			continue
		}
		d := filepath.Join(dir, strings.ReplaceAll(x.name, " ", "_"))
		_ = os.MkdirAll(d, 0o755)
		ext := ".rar"
		if x.prog == "7z" {
			ext = ".7z"
		}
		if out, err := exec.Command(x.prog, append(x.args, filepath.Join(d, "a8f3"+ext), film)...).CombinedOutput(); err != nil {
			t.Logf("%s: this version of %s does not make it (%v %s)", x.name, x.prog, err, bytes.TrimSpace(out))
			continue
		}
		ents, _ := os.ReadDir(d)
		var names []string
		for _, e := range ents {
			names = append(names, e.Name())
		}
		sort.Sort(sort.Reverse(sort.StringSlice(names))) // the first volume is not the first of the list
		p := &post{bodies: map[string][]byte{}}
		z := &NZB{}
		for _, n := range names {
			b, _ := os.ReadFile(filepath.Join(d, n))
			z.Files = append(z.Files, p.add(n, b))
		}
		a, b := net.Pipe()
		go p.serve(b)
		c, err := Dial(a, "", "")
		if err != nil {
			t.Fatal(err)
		}
		in, head, err := Head(c, z, 8<<20, 12)
		a.Close()
		if x.want == "" {
			if err != nil || len(head) < 8<<20 || !bytes.Equal(head, noise[:len(head)]) || (in.Name != "Film.2020.mkv" && x.prog == "rar") {
				t.Errorf("%s: %v, %d bytes, %+v", x.name, err, len(head), in)
			} else {
				t.Logf("%s: %d volumes, %.1f MB fetched for the start of a %d MB film", x.name, len(names), float64(p.sent)/1e6, len(noise)>>20)
			}
		} else if err == nil {
			t.Errorf("%s: must be refused, not read as a film", x.name)
		} else {
			t.Logf("%s: refused (%v)", x.name, err)
		}
	}
}

// post is a news server in memory.
type post struct {
	bodies map[string][]byte
	sent   int
}

func (p *post) add(name string, data []byte) File {
	const art = 700_000
	f := File{Subject: `"` + name + `" yEnc`}
	for i, at := 0, 0; at < len(data); i, at = i+1, at+art {
		d := data[at:min(len(data), at+art)]
		var o bytes.Buffer
		fmt.Fprintf(&o, "=ybegin part=%d line=128 size=%d name=%s\r\n=ypart begin=%d end=%d\r\n", i+1, len(data), name, at+1, at+len(d))
		col := 0
		for _, x := range d {
			c := x + 42
			if c == 0 || c == '\n' || c == '\r' || c == '=' || (col == 0 && c == '.') {
				o.WriteByte('=')
				c += 64
			}
			o.WriteByte(c)
			if col++; col >= 128 {
				o.WriteString("\r\n")
				col = 0
			}
		}
		o.WriteString("\r\n=yend size=1\r\n.\r\n")
		id := fmt.Sprintf("%s-%d@x", name, i)
		p.bodies[id] = o.Bytes()
		f.Segments = append(f.Segments, Segment{Bytes: int64(len(d)), Number: i + 1, ID: id})
	}
	return f
}

func (p *post) serve(c net.Conn) {
	_, _ = c.Write([]byte("200 hi\r\n"))
	b, line := make([]byte, 1), ""
	for {
		if _, err := c.Read(b); err != nil {
			return
		}
		if line += string(b); !strings.HasSuffix(line, "\r\n") {
			continue
		}
		w := strings.Fields(line)
		line = ""
		x, ok := p.bodies[strings.Trim(w[len(w)-1], "<>")]
		if !ok {
			_, _ = c.Write([]byte("430 no such article\r\n"))
			continue
		}
		p.sent += len(x)
		_, _ = c.Write([]byte("222 body\r\n"))
		if _, err := c.Write(x); err != nil {
			return
		}
	}
}
