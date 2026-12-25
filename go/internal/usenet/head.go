// Package usenet reads the start of the video inside a Usenet post with a handful of articles (about 10 MB), instead of
// downloading the whole of it to know what it holds. It understands a bare file, RAR4/RAR5 volumes that are only stored
// (as all films are), and a stored 7z. Anything else is an error: the caller then downloads the version as before.
package usenet

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Segment struct {
	Bytes  int64  `xml:"bytes,attr"`
	Number int    `xml:"number,attr"`
	ID     string `xml:",chardata"`
}
type File struct {
	Subject  string    `xml:"subject,attr"`
	Segments []Segment `xml:"segments>segment"`
}
type NZB struct {
	Meta []struct {
		Type  string `xml:"type,attr"`
		Value string `xml:",chardata"`
	} `xml:"head>meta"`
	Files []File `xml:"file"`
}

// ParseNZB reads an NZB. Many are declared iso-8859-1, some come compressed.
func ParseNZB(b []byte) (*NZB, error) {
	if len(b) > 2 && b[0] == 0x1f && b[1] == 0x8b {
		z, err := gzip.NewReader(bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		if b, err = io.ReadAll(io.LimitReader(z, 200<<20)); err != nil {
			return nil, err
		}
	}
	var n NZB
	d := xml.NewDecoder(bytes.NewReader(b))
	d.Strict = false
	d.CharsetReader = func(charset string, in io.Reader) (io.Reader, error) { return &latin{r: bufio.NewReader(in)}, nil }
	if err := d.Decode(&n); err != nil {
		return nil, fmt.Errorf("the NZB cannot be read: %v", err)
	}
	if len(n.Files) == 0 {
		return nil, errors.New("the NZB is empty")
	}
	for i := range n.Files {
		s := n.Files[i].Segments
		sort.Slice(s, func(a, b int) bool { return s[a].Number < s[b].Number })
	}
	return &n, nil
}

// latin turns iso-8859-1 into UTF-8 (only the names of the files are concerned).
type latin struct {
	r    *bufio.Reader
	rest []byte
}

func (l *latin) Read(p []byte) (int, error) {
	n := 0
	for n < len(p) {
		if len(l.rest) > 0 {
			k := copy(p[n:], l.rest)
			l.rest, n = l.rest[k:], n+k
			continue
		}
		c, err := l.r.ReadByte()
		if err != nil {
			if n > 0 {
				return n, nil
			}
			return 0, err
		}
		if c < 0x80 {
			p[n] = c
			n++
			continue
		}
		l.rest = utf8.AppendRune(nil, rune(c))
	}
	return n, nil
}

// Password tells that the post says it needs one.
func (z *NZB) Password() bool {
	for _, m := range z.Meta {
		if strings.EqualFold(m.Type, "password") && strings.TrimSpace(m.Value) != "" {
			return true
		}
	}
	return false
}

type Conn struct {
	c      net.Conn
	r      *bufio.Reader
	Wire   int64 // bytes received
	Bodies int
}

func Dial(c net.Conn, user, pass string) (*Conn, error) {
	n := &Conn{c: c, r: bufio.NewReaderSize(c, 1<<16)}
	if _, err := n.line("20"); err != nil {
		return nil, err
	}
	if user != "" {
		var r *Refusal
		if _, err := n.cmd("AUTHINFO USER "+user, "3"); errors.As(err, &r) && strings.HasPrefix(r.Line, "281") {
			return n, nil // this server asks for no password
		} else if err != nil {
			return nil, err
		}
		if _, err := n.cmd("AUTHINFO PASS "+pass, "281"); err != nil {
			return nil, err
		}
	}
	return n, nil
}
func (n *Conn) line(want string) (string, error) {
	s, err := n.r.ReadString('\n')
	n.Wire += int64(len(s))
	if err == nil && !strings.HasPrefix(s, want) {
		err = &Refusal{strings.TrimSpace(s)}
	}
	return s, err
}
func (n *Conn) cmd(s, want string) (string, error) {
	if strings.ContainsAny(s, "\r\n") {
		return "", errors.New("nntp: bad command")
	}
	if _, err := io.WriteString(n.c, s+"\r\n"); err != nil {
		return "", err
	}
	return n.line(want)
}

// Refusal is an answer of the news server that is not the one hoped for ("430 no such article").
type Refusal struct{ Line string }

func (r *Refusal) Error() string { return "the news server says: " + r.Line }

// Exists asks for a list of articles whether they are there. An answer that is neither yes nor "no such article" is an error.
func (n *Conn) Exists(id string) (bool, error) {
	_, err := n.cmd("STAT <"+strings.TrimSpace(id)+">", "223")
	var r *Refusal
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &r) && (strings.HasPrefix(r.Line, "430") || strings.HasPrefix(r.Line, "423") || strings.HasPrefix(r.Line, "451")): // 451: removed on request
		return false, nil
	}
	return false, err
}

type Part struct {
	Name        string
	Size, Begin int64 // of the whole posted file; offset of this part
	Data        []byte
}

var reKV = regexp.MustCompile(`(size|begin)=(\d+)`)

const maxArticle = 16 << 20 // an ordinary one holds 0.7 MB

// Body fetches and decodes one yEnc article.
func (n *Conn) Body(id string) (*Part, error) {
	if _, err := n.cmd("BODY <"+strings.TrimSpace(id)+">", "222"); err != nil {
		return nil, err
	}
	n.Bodies++
	p, in := &Part{}, false
	for {
		l, err := n.r.ReadBytes('\n')
		n.Wire += int64(len(l))
		if err != nil {
			return nil, err
		}
		l = bytes.TrimRight(l, "\r\n")
		if len(l) == 1 && l[0] == '.' {
			return p, nil
		}
		if bytes.HasPrefix(l, []byte("..")) {
			l = l[1:]
		}
		switch {
		case bytes.HasPrefix(l, []byte("=ybegin ")):
			in = true
			for _, m := range reKV.FindAllStringSubmatch(string(l), -1) {
				if m[1] == "size" {
					p.Size, _ = strconv.ParseInt(m[2], 10, 64)
				}
			}
			if i := bytes.Index(l, []byte("name=")); i > 0 {
				p.Name = string(l[i+5:])
			}
		case bytes.HasPrefix(l, []byte("=ypart ")):
			for _, m := range reKV.FindAllStringSubmatch(string(l), -1) {
				if m[1] == "begin" {
					p.Begin, _ = strconv.ParseInt(m[2], 10, 64)
					p.Begin--
				}
			}
		case bytes.HasPrefix(l, []byte("=yend")):
			in = false
		case in:
			if len(p.Data) > maxArticle {
				return nil, errors.New("yenc: article too long")
			}
			for i := 0; i < len(l); i++ {
				b := l[i]
				if b == '=' && i+1 < len(l) {
					i++
					b = l[i] - 64
				}
				p.Data = append(p.Data, b-42)
			}
		}
	}
}

// Inner is where the video starts inside the first volume.
type Inner struct {
	Kind      string // raw, rar4, rar5, 7z
	Name      string
	Offset    int64 // first byte of the video in this volume
	InVolume  int64 // bytes of the video in this volume (0 = unknown)
	Unpacked  int64
	Stored    bool
	Encrypted bool
	First     bool // the video starts in this volume
}

var ebml = []byte{0x1a, 0x45, 0xdf, 0xa3}

func Locate(b []byte) (Inner, error) {
	switch {
	case filmStart(b):
		return Inner{Kind: "raw", Stored: true, First: true}, nil
	case bytes.HasPrefix(b, []byte("Rar!\x1a\x07\x01\x00")):
		return rar5(b)
	case bytes.HasPrefix(b, []byte("Rar!\x1a\x07\x00")):
		return rar4(b)
	case bytes.HasPrefix(b, []byte("7z\xbc\xaf\x27\x1c")):
		// the directory is at the END of a 7z; with the "copy" method the first file simply starts at byte 32
		in := Inner{Kind: "7z", Offset: 32, First: true}
		in.Stored = len(b) > 40 && filmStart(b[32:])
		if !in.Stored {
			return in, errors.New("7z: compressed, encrypted, or not a video first")
		}
		return in, nil
	}
	return Inner{}, errors.New("not a start: obfuscated order, or unknown format")
}

func rar4(b []byte) (Inner, error) {
	in, p := Inner{Kind: "rar4"}, int64(7)
	for p+7 <= int64(len(b)) {
		typ, fl, hs := b[p+2], binary.LittleEndian.Uint16(b[p+3:]), int64(binary.LittleEndian.Uint16(b[p+5:]))
		if hs < 7 || p+hs > int64(len(b)) {
			return in, errors.New("rar4: damaged header")
		}
		switch typ {
		case 0x73:
			if fl&0x80 != 0 {
				in.Encrypted = true
				return in, errors.New("rar4: encrypted headers")
			}
		case 0x74:
			if hs < 32 {
				return in, errors.New("rar4: short file header")
			}
			pack, unp := int64(binary.LittleEndian.Uint32(b[p+7:])), int64(binary.LittleEndian.Uint32(b[p+11:]))
			nl, np := int64(binary.LittleEndian.Uint16(b[p+26:])), p+32
			if fl&0x100 != 0 {
				if hs < 40 {
					return in, errors.New("rar4: short file header")
				}
				pack |= int64(binary.LittleEndian.Uint32(b[p+32:])) << 32
				unp |= int64(binary.LittleEndian.Uint32(b[p+36:])) << 32
				np += 8
			}
			if pack < 0 || pack > 1<<50 {
				return in, errors.New("rar4: damaged size")
			}
			if np+nl > p+hs {
				return in, errors.New("rar4: damaged name")
			}
			name := string(b[np : np+nl])
			if i := strings.IndexByte(name, 0); fl&0x200 != 0 && i >= 0 { // the plain name, a zero, then the same in Unicode
				name = name[:i]
			}
			if isVideo(name) || (b[p+25] == 0x30 && fl&5 == 0 && unp > bigFile && p+hs < int64(len(b)) && filmStart(b[p+hs:])) {
				in.Name, in.Offset, in.InVolume, in.Unpacked = name, p+hs, pack, unp
				in.Stored, in.Encrypted = b[p+25] == 0x30, fl&4 != 0
				in.First = fl&1 == 0 // bit 0: it goes on from the volume before
				return in, nil
			}
			if unp > bigFile && notAFilm(name) {
				return in, &NotUsable{name}
			}
			p += hs + pack
			continue
		}
		p += hs
		if fl&0x8000 != 0 && typ != 0x74 && typ != 0x73 && p-hs+11 <= int64(len(b)) {
			p += int64(binary.LittleEndian.Uint32(b[p-hs+7:]))
		}
	}
	return in, errors.New("rar4: no video in the bytes read")
}

func rar5(b []byte) (Inner, error) {
	in, p := Inner{Kind: "rar5"}, int64(8)
	for p+7 <= int64(len(b)) {
		r := &vr{b: b, p: p + 4}
		hs := int64(r.v())
		end := r.p + hs
		if r.bad || hs <= 0 || hs > 2<<20 || end > int64(len(b)) {
			return in, errors.New("rar5: damaged or incomplete header")
		}
		typ, fl := r.v(), r.v()
		var extra, data uint64
		if fl&1 != 0 {
			extra = r.v()
		}
		if fl&2 != 0 {
			data = r.v()
		}
		switch typ {
		case 4:
			in.Encrypted = true
			return in, errors.New("rar5: encrypted headers")
		case 2:
			ff := r.v()
			unp := r.v()
			r.v()
			if ff&2 != 0 {
				r.p += 4
			}
			if ff&4 != 0 {
				r.p += 4
			}
			comp := r.v()
			r.v()
			nl := int64(r.v())
			if r.bad || nl < 0 || nl > end-r.p {
				return in, errors.New("rar5: damaged name")
			}
			name := string(b[r.p : r.p+nl])
			plain := (comp>>7)&7 == 0 && fl&8 == 0 && int64(unp) > bigFile && end < int64(len(b)) && filmStart(b[end:])
			if !isVideo(name) && !plain && int64(unp) > bigFile && notAFilm(name) {
				return in, &NotUsable{name}
			}
			if isVideo(name) || plain {
				in.First = fl&8 == 0 // it goes on from the volume before
				in.Name, in.Offset, in.InVolume, in.Unpacked = name, end, int64(data), int64(unp)
				in.Stored = (comp>>7)&7 == 0
				for e := (&vr{b: b, p: end - int64(extra)}); extra > 0 && e.p < end && !e.bad; { // extra record type 1 = encryption
					sz := int64(e.v())
					next := e.p + sz
					if e.v() == 1 {
						in.Encrypted = true
					}
					if sz <= 0 {
						break
					}
					e.p = next
				}
				return in, nil
			}
		}
		if data > 1<<50 {
			return in, errors.New("rar5: damaged size")
		}
		p = end + int64(data)
	}
	return in, errors.New("rar5: no video in the bytes read")
}

type vr struct {
	b   []byte
	p   int64
	bad bool
}

func (r *vr) v() (x uint64) {
	for s := uint(0); s < 64; s += 7 {
		if r.p < 0 || r.p >= int64(len(r.b)) {
			r.bad = true
			return 0
		}
		c := r.b[r.p]
		r.p++
		x |= uint64(c&0x7f) << s
		if c < 0x80 {
			return x
		}
	}
	r.bad = true
	return 0
}

func isVideo(n string) bool {
	n = strings.ToLower(n)
	if strings.Contains(n, "sample") {
		return false
	}
	switch path.Ext(n) {
	case ".mkv", ".mp4", ".m4v", ".m2ts", ".ts", ".avi":
		return true
	}
	return false
}

// bigFile: what weighs more is the film itself, not something that comes with it.
const bigFile = 300 << 20

// filmStart recognises the first bytes of a video, whatever its name says: Matroska, MP4, AVI, transport stream.
func filmStart(b []byte) bool {
	if bytes.HasPrefix(b, ebml) || (len(b) > 8 && string(b[4:8]) == "ftyp") || (len(b) > 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "AVI ") {
		return true
	}
	for _, at := range [][2]int{{0, 188}, {4, 192}} { // .ts, .m2ts
		if len(b) > at[0]+3*at[1] && b[at[0]] == 0x47 && b[at[0]+at[1]] == 0x47 && b[at[0]+2*at[1]] == 0x47 && b[at[0]+3*at[1]] == 0x47 {
			return true
		}
	}
	return false
}

// SaysLength: the start of these files gives the length of the whole film; for the others, it could only be guessed.
func SaysLength(b []byte) bool {
	return bytes.HasPrefix(b, ebml) || (len(b) > 8 && string(b[4:8]) == "ftyp")
}

// NotUsable: the big file of the post is no film that can be opened (the image of a disc, a program...).
type NotUsable struct{ Name string }

func (e *NotUsable) Error() string { return "it holds " + e.Name + ", which is not a film file" }

func notAFilm(name string) bool {
	switch path.Ext(strings.ToLower(name)) {
	case ".iso", ".img", ".vob", ".bin", ".nrg", ".mdf", ".wmv", ".exe", ".rm", ".rmvb", ".divx":
		return true
	}
	return false
}

var reRepair = regexp.MustCompile(`(?i)\.par2|\.nfo|\.sfv|\.srr|\.srt|\.jpg|\.png|sample`)

// the names that announce the first volume of a set are tried first
var reFirst = regexp.MustCompile(`(?i)part0*1\.rar|\.7z\.0*1\b|\.r00\b|\.mkv"|\.mkv\b|\.mp4\b`)
var reRar = regexp.MustCompile(`(?i)\.rar\b`)
var rePart = regexp.MustCompile(`(?i)\.part\d+\.rar`)

func likely(f File) int {
	switch {
	case reFirst.MatchString(f.Subject) && !strings.Contains(strings.ToLower(f.Subject), ".r00"):
		return 0
	case reRar.MatchString(f.Subject) && !rePart.MatchString(f.Subject): // film.rar, film.r00, film.r01...
		return 0
	}
	return 1
}

// MaxTry is how many files are opened to find the first volume: at most 70 MB, where the whole post weighs 5 to 80 GB.
const MaxTry = 100

// Head returns at least `want` bytes from the start of the video (or what the first volume holds), and what was found.
// Obfuscated posts: subjects say nothing, so the first article of up to maxTry large files is read until one is the first volume.
func Head(n *Conn, z *NZB, want int64, maxTry int) (Inner, []byte, error) {
	var last error = errors.New("no usable file in the NZB")
	tried := 0
	files := append([]File(nil), z.Files...)
	sort.SliceStable(files, func(i, j int) bool { return likely(files[i]) < likely(files[j]) })
	// the volumes all have the same number of articles; the repair files, when their names say nothing, do not
	common, times := 0, map[int]int{}
	for _, f := range files {
		if k := len(f.Segments); k > 1 && !reRepair.MatchString(f.Subject) {
			if times[k]++; times[k] > times[common] {
				common = k
			}
		}
	}
	if times[common] > 2 {
		sort.SliceStable(files, func(i, j int) bool {
			a, b := likely(files[i]), likely(files[j])
			return a < b || (a == b && len(files[i].Segments) == common && len(files[j].Segments) != common)
		})
	}
	size := func(f File) (n int64) {
		for _, s := range f.Segments {
			n += s.Bytes
		}
		return
	}
	var largest int64
	for _, f := range files {
		if !reRepair.MatchString(f.Subject) {
			largest = max(largest, size(f))
		}
	}
	for _, f := range files {
		if reRepair.MatchString(f.Subject) || len(f.Segments) < 2 {
			continue
		}
		if tried++; tried > maxTry {
			break
		}
		p, err := n.Body(f.Segments[0].ID)
		if err != nil {
			if r := (*Refusal)(nil); !errors.As(err, &r) || !strings.HasPrefix(r.Line, "4") {
				return Inner{}, nil, err // the connection is lost or refused: no use going on
			}
			last = err
			continue
		}
		in, err := Locate(p.Data)
		if err != nil {
			last = err
			if no := (*NotUsable)(nil); in.Encrypted || errors.As(err, &no) {
				return in, nil, err
			}
			continue
		}
		if in.Kind == "raw" && size(f) < largest/4 { // a trailer or an extra
			continue
		}
		if !in.First && in.Stored && !in.Encrypted {
			last = errors.New("the first volume was not found")
			continue
		}
		if !in.Stored || in.Encrypted {
			return in, nil, fmt.Errorf("%s: compressed or encrypted", in.Kind)
		}
		buf := append([]byte(nil), p.Data...)
		for _, s := range f.Segments[1:] {
			if int64(len(buf)) >= in.Offset+want {
				break
			}
			q, err := n.Body(s.ID)
			if err != nil {
				return in, nil, err
			}
			if q.Begin != int64(len(buf)) {
				return in, nil, errors.New("yenc: hole between two parts")
			}
			buf = append(buf, q.Data...)
		}
		if in.Offset > int64(len(buf)) {
			return in, nil, errors.New("the post ends before the film starts")
		}
		out := buf[in.Offset:]
		if in.InVolume > 0 && int64(len(out)) > in.InVolume {
			out = out[:in.InVolume]
		}
		return in, out, nil
	}
	return Inner{}, nil, last
}

// Holes says how much of a post is missing, from a few articles picked all along it. repair is the share of repair data
// posted with it (what can be missing without harm).
func Holes(n *Conn, z *NZB, sample int) (missing, repair float64, err error) {
	var ids []string
	var film, par int64
	for _, f := range z.Files {
		isPar := strings.Contains(strings.ToLower(f.Subject), ".par2")
		for _, s := range f.Segments {
			if isPar {
				par += s.Bytes
				continue
			}
			film += s.Bytes
			ids = append(ids, s.ID)
		}
	}
	if len(ids) < sample || film == 0 {
		return 0, 0, errors.New("too few articles to tell")
	}
	gone := 0
	for i := 0; i < sample; i++ {
		ok, e := n.Exists(ids[(2*i+1)*len(ids)/(2*sample)])
		if e != nil {
			return 0, 0, e
		}
		if !ok {
			gone++
		}
	}
	return float64(gone) / float64(sample), float64(par) / float64(film), nil
}
