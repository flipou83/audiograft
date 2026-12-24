package media

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// PktHash is one packet of a stream as ffmpeg's framemd5 lists it (no decoding). A film has up to eleven million of them:
// only what is compared is kept, in 16 bytes.
type PktHash struct {
	Hash  uint64 // the first half of the MD5
	Size  uint32
	Delay int32 // pts - dts
}

// Packets is the list of the packets of one stream.
type Packets struct {
	List     []PktHash
	DTS, PTS int64 // time stamps of the first one
}

// PacketHashes lists the packets of one stream with a hash of each one.
func PacketHashes(path, kind string, ordinal int) (*Packets, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, Exe("ffmpeg"), "-v", "error", "-nostdin", "-i", path, "-map", fmt.Sprintf("0:%s:%d", kind, ordinal),
		"-c", "copy", "-f", "framemd5", "-")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMedia, err)
	}
	res := &Packets{}
	sc := bufio.NewScanner(pipe) // read as it comes: the whole text would take gigabytes
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 || line[0] == '#' {
			continue
		}
		f := bytes.Split(line, []byte(","))
		if len(f) < 6 {
			continue
		}
		num := func(b []byte) (int64, error) { return strconv.ParseInt(string(bytes.TrimSpace(b)), 10, 64) }
		dts, e1 := num(f[1])
		pts, e2 := num(f[2])
		size, e3 := num(f[4])
		h := bytes.TrimSpace(f[5])
		if e1 != nil || e2 != nil || e3 != nil || len(h) < 16 {
			continue
		}
		sum, e := strconv.ParseUint(string(h[:16]), 16, 64)
		if e != nil {
			continue
		}
		if len(res.List) == 0 {
			res.DTS, res.PTS = dts, pts
		}
		res.List = append(res.List, PktHash{sum, uint32(size), int32(pts - dts)})
	}
	_ = cmd.Wait()
	if len(res.List) == 0 {
		return nil, fmt.Errorf("%w: packet list failed: %.200s", ErrMedia, strings.TrimSpace(stderr.String()))
	}
	return res, nil
}

// ComparePackets says in a few lines how two lists of packets differ: how many are not the same, where the first one is,
// whether only the order changed, whether the sizes or only the contents differ, and whether the time stamps moved.
func ComparePackets(pa, pb *Packets) string {
	a, b := pa.List, pb.List
	var sb strings.Builder
	fmt.Fprintf(&sb, "packets: %d before, %d after", len(a), len(b))
	n := min(len(a), len(b))
	diff, sizeDiff, first, last := 0, 0, -1, -1
	for i := 0; i < n; i++ {
		if a[i].Hash != b[i].Hash {
			diff++
			if first < 0 {
				first = i
			}
			last = i
			if a[i].Size != b[i].Size {
				sizeDiff++
			}
		}
	}
	if diff == 0 && len(a) == len(b) {
		sb.WriteString("; every packet is identical (hash by hash)")
	} else {
		fmt.Fprintf(&sb, "; %d packets differ", diff)
		if diff > 0 {
			fmt.Fprintf(&sb, " (first #%d, last #%d, %d of them with another size, %d only in content)", first, last, sizeDiff, diff-sizeDiff)
			fmt.Fprintf(&sb, "; first difference: before size %d, after size %d", a[first].Size, b[first].Size)
		}
		if diff > 0 && len(a) == len(b) {
			// the same packets in another order have the same sum (of their hashes, of the squares of their hashes)
			var s1, s2, q1, q2 uint64
			for i := range a {
				s1, q1 = s1+a[i].Hash, q1+a[i].Hash*a[i].Hash
				s2, q2 = s2+b[i].Hash, q2+b[i].Hash*b[i].Hash
			}
			if s1 == s2 && q1 == q2 {
				sb.WriteString("; the SAME packets in another ORDER")
			}
		}
	}
	if len(a) > 0 && len(b) > 0 {
		fmt.Fprintf(&sb, "; first time stamp (dts/pts) before %d/%d, after %d/%d", pa.DTS, pa.PTS, pb.DTS, pb.PTS)
	}
	// packets that lost their time stamps or whose order of display changed
	shifted := 0
	for i := 0; i < n; i++ {
		if a[i].Delay != b[i].Delay {
			shifted++
		}
	}
	if shifted > 0 {
		fmt.Fprintf(&sb, "; %d packets with another display delay (pts-dts)", shifted)
	}
	return sb.String()
}

// StreamFacts describes one stream and its container in one line: what ffprobe says of the codec and of the file.
func StreamFacts(path, kind string, ordinal int) string {
	out, stderr, err := run(10*time.Minute, "ffprobe", "-v", "error", "-select_streams", fmt.Sprintf("%s:%d", kind[:1], ordinal),
		"-show_streams", "-show_format", "-of", "json", path)
	if err != nil || strings.TrimSpace(out) == "" {
		return fmt.Sprintf("ffprobe cannot describe it (%v %.150s)", err, strings.TrimSpace(stderr))
	}
	var j struct {
		Streams []map[string]any `json:"streams"`
		Format  map[string]any   `json:"format"`
	}
	if json.Unmarshal([]byte(out), &j) != nil {
		return "ffprobe answer unreadable"
	}
	var parts []string
	if len(j.Streams) > 0 {
		s := j.Streams[0]
		for _, k := range []string{"codec_name", "profile", "level", "pix_fmt", "field_order", "r_frame_rate", "avg_frame_rate", "start_time",
			"bit_rate", "sample_rate", "channels", "channel_layout", "extradata_size", "has_b_frames", "color_range", "color_transfer"} {
			if v, ok := s[k]; ok {
				parts = append(parts, fmt.Sprintf("%s=%v", k, v))
			}
		}
		if tg, ok := s["tags"].(map[string]any); ok {
			for _, k := range []string{"language", "title", "BPS", "NUMBER_OF_FRAMES"} {
				if v, ok := tg[k]; ok {
					parts = append(parts, fmt.Sprintf("tag.%s=%v", k, v))
				}
			}
		}
	}
	for _, k := range []string{"format_name", "start_time", "duration", "size"} {
		if v, ok := j.Format[k]; ok {
			parts = append(parts, fmt.Sprintf("file.%s=%v", k, v))
		}
	}
	if tg, ok := j.Format["tags"].(map[string]any); ok {
		for _, k := range []string{"ENCODER", "encoder", "WRITING_APPLICATION", "MUXING_APPLICATION"} {
			if v, ok := tg[k]; ok {
				parts = append(parts, fmt.Sprintf("file.%s=%v", k, v))
			}
		}
	}
	return strings.Join(parts, " ")
}

// Unreadable runs several tests on a file that the tools cannot read, to tell why: missing, empty, cut short, not a
// video at all (an archive, an HTML page, a text file), damaged, or a format the tools do not know.
func Unreadable(path string) string {
	var sb strings.Builder
	fi, err := os.Stat(path)
	if err != nil {
		return "the file is not there any more (" + err.Error() + ")"
	}
	fmt.Fprintf(&sb, "size on disk: %d bytes, modified %s", fi.Size(), fi.ModTime().Format("2006-01-02 15:04"))
	if f, e := os.Open(path); e == nil {
		head := make([]byte, 16)
		n, _ := f.Read(head)
		fmt.Fprintf(&sb, "; first bytes: % x", head[:n])
		zeros := 0
		buf := make([]byte, 4096)
		if fi.Size() > 8192 {
			if m, _ := f.ReadAt(buf, fi.Size()-4096); m > 0 {
				for _, b := range buf[:m] {
					if b == 0 {
						zeros++
					}
				}
				fmt.Fprintf(&sb, "; the last 4 KB hold %d empty bytes (%d%%: a high figure means the end was never written)", zeros, zeros*100/m)
			}
		}
		_ = f.Close()
		switch {
		case n >= 4 && head[0] == 0x1A && head[1] == 0x45 && head[2] == 0xDF && head[3] == 0xA3:
			sb.WriteString("; it starts like a Matroska file")
		case n >= 8 && string(head[4:8]) == "ftyp":
			sb.WriteString("; it starts like an MP4 file")
		case n >= 4 && string(head[:4]) == "Rar!":
			sb.WriteString("; it is a RAR archive, not a video (not unpacked)")
		case n >= 2 && head[0] == 'P' && head[1] == 'K':
			sb.WriteString("; it is a ZIP archive, not a video")
		case n >= 1 && (head[0] == '<' || head[0] == '{'):
			sb.WriteString("; it is text (a web page or an error message), not a video")
		}
	}
	_, se, e := run(5*time.Minute, "ffprobe", "-v", "error", "-show_entries", "format=format_name,duration,size", "-of", "csv=p=0", path)
	if e != nil || strings.TrimSpace(se) != "" {
		fmt.Fprintf(&sb, "; ffprobe says: %.300s", strings.Join(strings.Fields(se), " "))
	} else {
		sb.WriteString("; ffprobe reads the container")
	}
	_, se, e = run(10*time.Minute, "ffmpeg", "-v", "error", "-nostdin", "-t", "30", "-i", path, "-map", "0:v:0", "-f", "null", "-")
	if e != nil || strings.TrimSpace(se) != "" {
		fmt.Fprintf(&sb, "; decoding the first 30 s says: %.300s", strings.Join(strings.Fields(se), " "))
	} else {
		sb.WriteString("; the first 30 s of picture decode fine")
	}
	so, se, e := run(5*time.Minute, "mkvmerge", "-J", path)
	fmt.Fprintf(&sb, "; mkvmerge -J: exit %v, %d bytes answered", e, len(so))
	if t := strings.TrimSpace(se); t != "" {
		fmt.Fprintf(&sb, ", %.200s", strings.Join(strings.Fields(t), " "))
	}
	if len(so) > 0 && !json.Valid([]byte(so)) {
		sb.WriteString(" (the answer is cut short: mkvmerge probably crashed on this file)")
	}
	return sb.String()
}
