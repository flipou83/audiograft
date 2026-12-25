package mux

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"time"

	"github.com/flipou83/audiograft/internal/media"
)

// One sound track taken out of its film and read packet by packet, so that it can be put back together in another order.
// mkvmerge first copies the track alone in the plainest Matroska file there is (one packet per block, no compression): only
// that kind of file is read here.

const (
	idSegment      = 0x18538067
	idInfo         = 0x1549A966
	idTracks       = 0x1654AE6B
	idTrackEntry   = 0xAE
	idDefaultDur   = 0x23E383
	idCodec        = 0x86
	idCluster      = 0x1F43B675
	idTimestamp    = 0xE7
	idSimpleBlock  = 0xA3
	idBlockGroup   = 0xA0
	idBlock        = 0xA1
	idTimeScale    = 0x2AD7B1
	idMuxingApp    = 0x4D80
	idWritingApp   = 0x5741
	unknownElement = 1<<56 - 1
)

// packet is one packet of sound: where its bytes are in the file, and when it is heard.
type packet struct {
	at    int64
	size  int
	time  float64 // seconds
	start bool    // a decoder can begin here
}

// soundTrack is a track read by readTrack.
type soundTrack struct {
	path    string
	codec   string
	dur     float64 // seconds of one packet
	packets []packet
	header  []byte // the EBML header
	tracks  []byte // the description of the track, as mkvmerge wrote it
}

var errPackets = errors.New("the packets of this sound could not be read")

// plainTrack copies one track (mkvmerge's number) alone in a file that readTrack understands.
func plainTrack(ctx context.Context, src string, id int, out string) error {
	n := strconv.Itoa(id)
	b, err := exec.CommandContext(ctx, media.Exe("mkvmerge"), "-q", "-o", out, "--disable-lacing", "--no-video", "--no-subtitles", "--no-chapters", "--no-attachments",
		"--no-buttons", "--no-global-tags", "--no-track-tags", "--audio-tracks", n, "--compression", n+":none", src).CombinedOutput()
	if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1 { // only warnings
		err = nil
	}
	if err != nil {
		return fmt.Errorf("%w: %s", ErrMux, trunc(string(b), 200))
	}
	return nil
}

type ebml struct {
	r   *bufio.Reader
	pos int64
}

func (e *ebml) num(keepMarker bool) (uint64, error) {
	b, err := e.r.ReadByte()
	if err != nil {
		return 0, err
	}
	e.pos++
	n, mask := 1, byte(0x80)
	for ; n <= 8 && b&mask == 0; n++ {
		mask >>= 1
	}
	if n > 8 {
		return 0, errPackets
	}
	v := uint64(b)
	if !keepMarker {
		v &^= uint64(mask)
	}
	for i := 1; i < n; i++ {
		if b, err = e.r.ReadByte(); err != nil {
			return 0, err
		}
		e.pos++
		v = v<<8 | uint64(b)
	}
	return v, nil
}

func (e *ebml) head() (id, size uint64, err error) {
	if id, err = e.num(true); err != nil {
		return 0, 0, err
	}
	if size, err = e.num(false); err != nil {
		return 0, 0, errPackets
	}
	return id, size, nil
}

func (e *ebml) take(n uint64) ([]byte, error) {
	if n > 64<<20 {
		return nil, errPackets
	}
	b := make([]byte, n)
	k, err := io.ReadFull(e.r, b)
	e.pos += int64(k)
	return b, err
}

func (e *ebml) skip(n uint64) error {
	k, err := io.CopyN(io.Discard, e.r, int64(n))
	e.pos += k
	return err
}

func uintOf(b []byte) (v uint64) {
	for _, x := range b {
		v = v<<8 | uint64(x)
	}
	return v
}

// inside calls f for each element of an element already in memory.
func inside(b []byte, f func(id uint64, body []byte)) {
	e := &ebml{r: bufio.NewReader(&byteReader{b: b})}
	for {
		id, size, err := e.head()
		if err != nil || uint64(e.pos)+size > uint64(len(b)) {
			return
		}
		body, _ := e.take(size)
		f(id, body)
	}
}

type byteReader struct{ b []byte }

func (r *byteReader) Read(p []byte) (int, error) {
	if len(r.b) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.b)
	r.b = r.b[n:]
	return n, nil
}

// readTrack lists the packets of a file made by plainTrack.
func readTrack(path string) (*soundTrack, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	e := &ebml{r: bufio.NewReaderSize(f, 1<<20)}
	id, size, err := e.head()
	if err != nil || id != 0x1A45DFA3 {
		return nil, errPackets
	}
	body, err := e.take(size)
	if err != nil {
		return nil, errPackets
	}
	t := &soundTrack{path: path, header: element(id, body)}
	if id, _, err = e.head(); err != nil || id != idSegment {
		return nil, errPackets
	}
	scale, cluster := 1e6, 0.0
	block := func(at int64, size uint64) error { // the head of a block: track number, time, flags
		start := e.pos
		if _, err := e.num(false); err != nil {
			return err
		}
		h, err := e.take(3)
		if err != nil || h[2]&0x06 != 0 { // laced: not a file made by plainTrack
			return errPackets
		}
		used := uint64(e.pos - start)
		first, err := e.r.Peek(int(min(12, size-used)))
		if err != nil {
			return err
		}
		p := packet{at: e.pos, size: int(size - used), time: (cluster + float64(int16(binary.BigEndian.Uint16(h)))) * scale / 1e9, start: true}
		if t.codec == "A_TRUEHD" || t.codec == "A_MLP" { // only a "major sync" says how to read what follows
			p.start = len(first) >= 8 && binary.BigEndian.Uint32(first[4:])&^1 == 0xF8726FBA
		}
		t.packets = append(t.packets, p)
		return e.skip(size - used)
	}
	for {
		id, size, err := e.head()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch id {
		case idCluster: // its elements are read as if they were one level up
		case idInfo, idTracks, idTimestamp:
			if body, err = e.take(size); err != nil {
				return nil, errPackets
			}
			switch id {
			case idTimestamp:
				cluster = float64(uintOf(body))
			case idInfo:
				inside(body, func(id uint64, b []byte) {
					if id == idTimeScale {
						scale = float64(uintOf(b))
					}
				})
			case idTracks:
				t.tracks = element(id, body)
				inside(body, func(id uint64, b []byte) {
					if id == idTrackEntry {
						inside(b, func(id uint64, b []byte) {
							switch id {
							case idDefaultDur:
								t.dur = float64(uintOf(b)) / 1e9
							case idCodec:
								t.codec = string(b)
							}
						})
					}
				})
			}
		case idSimpleBlock:
			if err := block(e.pos, size); err != nil {
				return nil, errPackets
			}
		case idBlockGroup:
			end := e.pos + int64(size)
			for e.pos < end {
				id, size, err := e.head()
				if err != nil {
					return nil, errPackets
				}
				if id == idBlock {
					err = block(e.pos, size)
				} else {
					err = e.skip(size)
				}
				if err != nil {
					return nil, errPackets
				}
			}
		default:
			if size == unknownElement {
				return nil, errPackets
			}
			if err := e.skip(size); err != nil {
				return nil, errPackets
			}
		}
	}
	if len(t.packets) < 2 {
		return nil, errPackets
	}
	if t.dur == 0 { // not written: every packet must last the same
		t.dur = (t.packets[len(t.packets)-1].time - t.packets[0].time) / float64(len(t.packets)-1)
	}
	for i := 1; i < len(t.packets); i++ {
		if d := t.packets[i].time - t.packets[i-1].time - t.dur; d > 0.0021 || d < -0.0021 {
			return nil, fmt.Errorf("%w: its packets do not follow each other (at %.1f s)", errPackets, t.packets[i].time)
		}
	}
	return t, nil
}

func element(id uint64, body []byte) []byte {
	var out []byte
	for s := 56; s >= 0; s -= 8 {
		if b := byte(id >> s); b != 0 || len(out) > 0 {
			out = append(out, b)
		}
	}
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], uint64(len(body))|1<<56)
	return append(append(out, n[:]...), body...)
}

func number(id, v uint64) []byte {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], v)
	return element(id, b[:])
}

// write makes a file with the packets given (positions in t.packets), one after the other, the first one at the time start.
func (t *soundTrack) write(out string, order []int, start float64) (failed error) {
	in, err := os.Open(t.path)
	if err != nil {
		return err
	}
	defer in.Close()
	f, err := os.Create(out)
	if err != nil {
		return err
	}
	defer func() {
		if e := f.Close(); failed == nil {
			failed = e
		}
		if failed != nil {
			_ = os.Remove(out)
		}
	}()
	w := bufio.NewWriterSize(f, 1<<20)
	info := append(append(number(idTimeScale, 1e6), element(idMuxingApp, []byte("Audiograft"))...), element(idWritingApp, []byte("Audiograft"))...)
	for _, b := range [][]byte{t.header, {0x18, 0x53, 0x80, 0x67, 0x01, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}, element(idInfo, info), t.tracks} {
		if _, err := w.Write(b); err != nil {
			return err
		}
	}
	var cluster []byte
	var base int64 = -1
	flush := func() error {
		if len(cluster) == 0 {
			return nil
		}
		_, err := w.Write(element(idCluster, append(number(idTimestamp, uint64(base)), cluster...)))
		cluster = nil
		return err
	}
	for n, i := range order {
		p := t.packets[i]
		ms := int64((start+float64(n)*t.dur)*1000 + 0.5)
		if base < 0 || ms-base > 1000 {
			if err := flush(); err != nil {
				return err
			}
			base = ms
		}
		b := make([]byte, 4+p.size)
		b[0] = 0x81 // the only track there is
		binary.BigEndian.PutUint16(b[1:], uint16(ms-base))
		if p.start {
			b[3] = 0x80
		}
		if _, err := in.ReadAt(b[4:], p.at); err != nil {
			return err
		}
		cluster = append(cluster, element(idSimpleBlock, b)...)
	}
	if err := flush(); err != nil {
		return err
	}
	return w.Flush()
}

const plainLimit = 2 * time.Hour
