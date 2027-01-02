package media

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

// nalReader cuts an Annex-B video stream into its NAL units (the pieces between two start codes).
type nalReader struct {
	r     *bufio.Reader
	zeros int
	buf   []byte
	begun bool
	seen  func(int) // told the size of each unit as it is read
}

func (n *nalReader) next() ([]byte, error) {
	for {
		c, err := n.r.ReadByte()
		if err != nil {
			if errors.Is(err, io.EOF) && n.begun {
				n.begun = false
				if out := bytes.TrimRight(n.buf, "\x00"); len(out) > 0 {
					return out, nil
				}
			}
			return nil, err
		}
		if c == 1 && n.zeros >= 2 { // start code: what was gathered is one whole unit
			out := bytes.TrimRight(n.buf, "\x00")
			was := n.begun
			n.begun, n.zeros = true, 0
			if was && len(out) > 0 {
				cp := append([]byte(nil), out...)
				n.buf = n.buf[:0]
				if n.seen != nil {
					n.seen(len(cp))
				}
				return cp, nil
			}
			n.buf = n.buf[:0]
			continue
		}
		if c == 0 {
			n.zeros++
		} else {
			n.zeros = 0
		}
		n.buf = append(n.buf, c)
	}
}

// nalKind: "param" (decoder settings), "sei" (side information), "filler" (no picture content) or "" (picture data,
// Dolby Vision data and everything else, which must never differ).
func nalKind(codec string, u []byte) string {
	if len(u) == 0 {
		return "filler"
	}
	if codec == "hevc" {
		switch (u[0] >> 1) & 0x3f {
		case 32, 33, 34:
			return "param"
		case 39, 40:
			return "sei"
		case 35, 38:
			return "filler"
		}
		return ""
	}
	switch u[0] & 0x1f {
	case 7, 8:
		return "param"
	case 6:
		return "sei"
	case 9, 12:
		return "filler"
	}
	return ""
}

// compareNALs tells whether b carries every unit of a, unchanged and in the same order. The only differences allowed
// are headers written again (identical to ones already met) and filler. This is what mkvmerge does when it repeats the
// decoder settings before key pictures: the file grows, the pictures do not change.
func compareNALs(codec string, a, b *nalReader) (bool, int, error) {
	seenA, seenB := map[[32]byte]bool{}, map[[32]byte]bool{}
	n := 0
	x, ea := a.next()
	y, eb := b.next()
	for {
		if ea != nil && !errors.Is(ea, io.EOF) {
			return false, n, ea
		}
		if eb != nil && !errors.Is(eb, io.EOF) {
			return false, n, eb
		}
		if ea != nil && eb != nil {
			return n > 0, n, nil
		}
		if ea == nil && eb == nil && bytes.Equal(x, y) {
			if nalKind(codec, x) != "" {
				h := sha256.Sum256(x)
				seenA[h], seenB[h] = true, true
			}
			n++
			x, ea = a.next()
			y, eb = b.next()
			continue
		}
		if eb == nil { // something more in the new file: only a repeated header or filler
			if k := nalKind(codec, y); k == "filler" || (k != "" && seenA[sha256.Sum256(y)]) {
				seenB[sha256.Sum256(y)] = true
				y, eb = b.next()
				continue
			}
		}
		if ea == nil { // something less: only filler or decoder settings already written (never side information: HDR10+ lives there)
			if k := nalKind(codec, x); k == "filler" || (k == "param" && seenB[sha256.Sum256(x)]) {
				seenA[sha256.Sum256(x)] = true
				x, ea = a.next()
				continue
			}
		}
		return false, n, nil
	}
}

// SameVideoData reads the H.264 or HEVC video of two files unit by unit, without decoding, and tells whether every
// piece of picture data of the first is in the second, bit for bit. ok is false for other codecs.
func SameVideoData(codec, pathA, pathB string, cb Progress) (same bool, units int, ok bool, err error) {
	codec = strings.ToLower(codec)
	switch codec {
	case "hevc", "h265":
		codec = "hevc"
	case "h264", "avc":
		codec = "h264"
	default:
		return false, 0, false, nil
	}
	var b SameBack
	w := Work{Name: "proof", Do: "same", In: []string{pathA, pathB}, Args: SameArgs{codec, pathA, pathB}, Reply: &b, Cores: 2, Big: true, Same: true, Tell: toTold(cb)}
	if e := share(w, func() { b.Same, b.Units, b.OK, err = sameHere(codec, pathA, pathB, cb) }); e != nil {
		return false, 0, true, e
	}
	return b.Same, b.Units, b.OK, err
}

func sameHere(codec, pathA, pathB string, cb Progress) (same bool, units int, ok bool, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Hour)
	defer cancel()
	open := func(path string) (*exec.Cmd, *nalReader, error) {
		cmd := exec.CommandContext(ctx, Exe("ffmpeg"), "-v", "error", "-nostdin", "-i", path, "-map", "0:v:0", "-c", "copy",
			"-bsf:v", codec+"_mp4toannexb", "-f", codec, "-")
		out, e := cmd.StdoutPipe()
		if e != nil {
			return nil, nil, e
		}
		if e := cmd.Start(); e != nil {
			return nil, nil, e
		}
		return cmd, &nalReader{r: bufio.NewReaderSize(out, 1<<20)}, nil
	}
	stop := func(cmd *exec.Cmd, finished bool) error {
		if !finished {
			_ = cmd.Process.Kill()
		}
		return cmd.Wait()
	}
	var size float64
	if fi, e := os.Stat(pathA); e == nil {
		size = float64(fi.Size())
	}
	ca, ra, e := open(pathA)
	if e != nil {
		return false, 0, true, fmt.Errorf("%w: %v", ErrMedia, e)
	}
	cb2, rb, e := open(pathB)
	if e != nil {
		_ = stop(ca, false)
		return false, 0, true, fmt.Errorf("%w: %v", ErrMedia, e)
	}
	finished := false
	defer func() { // "Cancel" panics out of the callback: the two readings must not stay behind
		if !finished {
			_ = stop(ca, false)
			_ = stop(cb2, false)
		}
	}()
	if cb != nil && size > 0 {
		read, told := 0, 0
		ra.seen = func(n int) { // the video is nearly all of the file: bytes read against the file size
			if read += n; read-told > 32<<20 {
				told = read
				cb(min(0.99, float64(read)/size))
			}
		}
	}
	same, units, err = compareNALs(codec, ra, rb)
	finished = true
	e1 := stop(ca, same)
	e2 := stop(cb2, same)
	DropCache(pathA)
	DropCache(pathB)
	if same && (e1 != nil || e2 != nil) { // a reading that stopped half way proves nothing
		return false, units, true, fmt.Errorf("%w: the video could not be read to the end (%v %v)", ErrMedia, e1, e2)
	}
	return same, units, true, err
}
