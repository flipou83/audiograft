package media

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Digest is what ONE reading of a whole file tells about its picture and all its sound tracks: the MD5 of their data
// (nothing is decoded) and their real size. The big files used to be read once per track.
type Digest struct {
	Video  string        // MD5 of the picture
	Audio  []string      // MD5 of each sound track, in their order
	Bytes  map[int]int64 // stream index -> bytes; empty when ffmpeg did not say it
	Frames int           // packets of the picture, 0 = unknown
}

type digestKey struct {
	path  string
	size  int64
	mtime int64
}

// The digests of the last files read. A download is read when it is measured, then again after the assembly to prove
// that its tracks were not altered: the second time the answer is already here. A file that changed is read again.
var digests = struct {
	sync.Mutex
	m    map[digestKey]*Digest
	line []digestKey
}{m: map[digestKey]*Digest{}}

func keyOf(path string) (digestKey, bool) {
	fi, err := os.Stat(path)
	if err != nil {
		return digestKey{}, false
	}
	return digestKey{path, fi.Size(), fi.ModTime().UnixNano()}, true
}

var (
	hashLine  = regexp.MustCompile(`(?m)^(\d+),[a-z],MD5=([0-9a-f]{32})`)
	inputLine = regexp.MustCompile(`Input stream #0:(\d+) \((\w+)\): (\d+) packets read \((\d+) bytes\)`)
)

// Digests reads the file once (or not at all, if it was read before and did not change since).
func Digests(path string, mi *Info, cb Progress) (*Digest, error) {
	k, ok := keyOf(path)
	if ok {
		digests.Lock()
		d := digests.m[k]
		digests.Unlock()
		if d != nil && len(d.Audio) == len(mi.Audio) && (mi.Video == nil) == (d.Video == "") {
			return d, nil
		}
	}
	var d *Digest
	var err error
	w := Work{Name: "proof", Do: "proof", In: []string{path}, Args: ProofArgs{path, mi}, Reply: &d, Cores: 1, Big: true, Same: true, Tell: toTold(cb)}
	if e := share(w, func() { d, err = digestsHere(path, mi, cb) }); e != nil {
		err = e
	}
	if err != nil {
		Forget(path)
		return nil, err
	}
	if again, same := keyOf(path); ok && same && again == k { // (not kept for a file that is still being written)
		digests.Lock()
		digests.line = append(digests.line, k)
		digests.m[k] = d
		for len(digests.line) > 600 {
			delete(digests.m, digests.line[0])
			digests.line = digests.line[1:]
		}
		digests.Unlock()
	}
	return d, nil
}

func digestsHere(path string, mi *Info, cb Progress) (*Digest, error) {
	args := []string{"-v", "level+verbose", "-nostdin", "-i", path}
	n := len(mi.Audio)
	if mi.Video != nil {
		args = append(args, "-map", fmt.Sprintf("0:%d", mi.Video.Index))
		n++
	}
	if n == 0 {
		return nil, fmt.Errorf("%w: neither picture nor sound in the file", ErrMedia)
	}
	for _, t := range mi.Audio {
		args = append(args, "-map", fmt.Sprintf("0:%d", t.Index))
	}
	out, stderr := runProgress(3*time.Hour, mi.Duration, cb, append(args, "-c", "copy", "-f", "streamhash", "-hash", "md5", "-")...)
	DropCache(path)
	if readTrouble(complaints(stderr)) {
		return nil, fmt.Errorf("%w: the file could not be read to the end (disk or network error)", ErrMedia)
	}
	found := hashLine.FindAllStringSubmatch(out, -1)
	if len(found) != n {
		tail := strings.TrimSpace(stderr)
		return nil, fmt.Errorf("%w: hash failed: %s", ErrMedia, tail[max(0, len(tail)-200):])
	}
	sums := make([]string, n)
	for _, m := range found {
		if i, _ := strconv.Atoi(m[1]); i < n {
			sums[i] = m[2]
		}
	}
	d := &Digest{Audio: sums, Bytes: map[int]int64{}}
	if mi.Video != nil {
		d.Video, d.Audio = sums[0], sums[1:]
	}
	for _, m := range inputLine.FindAllStringSubmatch(stderr, -1) {
		i, _ := strconv.Atoi(m[1])
		d.Bytes[i], _ = strconv.ParseInt(m[4], 10, 64)
		if mi.Video != nil && i == mi.Video.Index {
			d.Frames, _ = strconv.Atoi(m[3])
		}
	}
	return d, nil
}

// complaints leaves out what ffmpeg marks as information: it holds the name, the title and the notes of the film.
func complaints(text string) string {
	var l []string
	for _, x := range strings.Split(text, "\n") {
		told := strings.Contains(x, "[info]") || strings.Contains(x, "[verbose]")
		if !told || strings.Contains(x, "[error]") || strings.Contains(x, "[fatal]") { // (an error can follow the counter, on its line)
			l = append(l, x)
		}
	}
	return strings.Join(l, "\n")
}

// Forget drops what is known of a file: the next question reads it again.
func Forget(path string) {
	digests.Lock()
	defer digests.Unlock()
	for k := range digests.m {
		if k.path == path {
			delete(digests.m, k)
		}
	}
}

// sizesOf gives the real bytes of each stream, from the one reading that also gives the digests.
func sizesOf(path string, mi *Info) map[int]int64 {
	d, err := Digests(path, mi, nil)
	if err == nil && len(d.Bytes) > 0 {
		return d.Bytes
	}
	return ExactSizes(path) // another ffmpeg says it in other words: the former way
}
