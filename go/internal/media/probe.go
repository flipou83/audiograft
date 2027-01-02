package media

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/flipou83/audiograft/internal/langs"
)

// ToolDir is a folder searched first for ffprobe, ffmpeg, mkvmerge, mediainfo (the downloaded copies).
var ToolDir string

// Exe finds a tool: the downloaded copy first, then the PATH.
func Exe(name string) string {
	if ToolDir != "" {
		p := filepath.Join(ToolDir, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	return name
}

// ErrMedia means a file could not be read.
var ErrMedia = errors.New("media")

func run(timeout time.Duration, name string, args ...string) (string, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, Exe(name), args...)
	var so, se strings.Builder
	cmd.Stdout, cmd.Stderr = &so, &se
	err := cmd.Run()
	return so.String(), se.String(), err
}

// DV is the Dolby Vision description of a video stream.
type DV struct {
	Profile *int `json:"profile"`
	Level   *int `json:"level"`
	RPU     *int `json:"rpu"`
	EL      *int `json:"el"`
	BL      *int `json:"bl"`
	Compat  *int `json:"compat"`
}

func init() {
	// Every tool started by the program inherits this. Without a UTF-8 setting (a bare container has none) mkvmerge cuts
	// a path at its first accent: it reads nothing, or writes a whole film under the cut name.
	_ = os.Setenv("LC_ALL", "C.UTF-8")
}

// Video describes a video stream: codec, resolution, HDR kind and bitrate.
type Video struct {
	Index     int    `json:"index"`
	Codec     string `json:"codec"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	Res       string `json:"res"`
	PixFmt    string `json:"pix_fmt"`
	Transfer  string `json:"transfer"`
	Primaries string `json:"primaries"`
	Space     string `json:"space"`
	DV        *DV    `json:"dv"`
	DVFrames  bool   `json:"dv_frames"`
	HDR10Plus bool   `json:"hdr10plus"`
	HDR       string `json:"hdr"`
	FPS       string `json:"fps"`
	Kbps      int    `json:"kbps"`
	Exact     bool   `json:"exact"`
	Edition   string `json:"edition,omitempty"`
	Source    string `json:"source,omitempty"`
}

// Info is what was read from one file.
type Info struct {
	Path      string       `json:"path"`
	Duration  float64      `json:"duration"`
	Size      int64        `json:"size"`
	Audio     []AudioTrack `json:"audio"`
	Video     *Video       `json:"video"`
	NSub      int          `json:"n_sub"`
	NAttach   int          `json:"n_attach"`
	NCover    int          `json:"n_cover"` // pictures stuck to the film (posters)
	NChapters int          `json:"n_chapters"`
	Container string       `json:"container"`
	Approx    bool         `json:"-"` // the file could not be read: only an announced length is known
	ModTime   float64      `json:"-"` // date of the file when it was read (seconds since 1970)
}

type ffStream struct {
	Index         int               `json:"index"`
	CodecName     string            `json:"codec_name"`
	CodecType     string            `json:"codec_type"`
	Profile       string            `json:"profile"`
	Channels      int               `json:"channels"`
	BitRate       string            `json:"bit_rate"`
	Width         int               `json:"width"`
	Height        int               `json:"height"`
	PixFmt        string            `json:"pix_fmt"`
	ColorTransfer string            `json:"color_transfer"`
	ColorPrimary  string            `json:"color_primaries"`
	ColorSpace    string            `json:"color_space"`
	AvgFrameRate  string            `json:"avg_frame_rate"`
	Duration      string            `json:"duration"`
	Tags          map[string]string `json:"tags"`
	Disposition   map[string]int    `json:"disposition"`
	SideData      []map[string]any  `json:"side_data_list"`
}

type ffProbe struct {
	Streams  []ffStream `json:"streams"`
	Chapters []any      `json:"chapters"`
	Format   struct {
		Duration   string `json:"duration"`
		Start      string `json:"start_time"`
		Size       string `json:"size"`
		FormatName string `json:"format_name"`
	} `json:"format"`
}

// Options of Probe.
type Options struct {
	MediaInfo  bool // ask mediainfo for the commercial names (Atmos, DTS:X)
	ScanFrames bool // look at the first frames for Dolby Vision / HDR10+
	Exact      bool // measure the real bytes of each stream
}

// DefaultOptions are what a normal inventory uses.
var DefaultOptions = Options{MediaInfo: true, ScanFrames: true}

// Probe reads a file with ffprobe (and MediaInfo for Atmos/DTS:X).
func Probe(path string, o Options) (*Info, error) {
	mtime := 0.0
	if fi, err := os.Stat(path); err == nil { // before reading: a file replaced meanwhile must look changed
		mtime = float64(fi.ModTime().UnixNano()) / 1e9
	}
	out, stderr, err := run(180*time.Second, "ffprobe", "-v", "error", "-print_format", "json", "-show_format",
		"-show_streams", "-show_chapters", path)
	if err != nil || strings.TrimSpace(out) == "" {
		return nil, fmt.Errorf("%w: ffprobe failed: %.200s", ErrMedia, strings.TrimSpace(stderr))
	}
	var j ffProbe
	if err := json.Unmarshal([]byte(out), &j); err != nil {
		return nil, fmt.Errorf("%w: ffprobe answer unreadable: %v", ErrMedia, err)
	}
	var mi []map[string]any
	if o.MediaInfo {
		mi = mediainfoAudio(path)
	}
	info := &Info{Path: path, ModTime: mtime, NChapters: len(j.Chapters), Container: j.Format.FormatName, Audio: []AudioTrack{}}
	info.Duration = j.filmLength(path)
	info.Size, _ = strconv.ParseInt(j.Format.Size, 10, 64)
	ordinal := 0
	for _, s := range j.Streams {
		switch s.CodecType {
		case "audio":
			tags := map[string]string{}
			for k, v := range s.Tags {
				tags[strings.ToLower(k)] = v
			}
			var extra map[string]any
			if ordinal < len(mi) {
				extra = mi[ordinal]
			}
			comm := strings.ToLower(str(extra["Format_Commercial_IfAny"]))
			addf := strings.ToLower(str(extra["Format_AdditionalFeatures"]))
			atmos := strings.Contains(comm, "atmos") || strings.Contains(addf, "joc") || strings.Contains(strings.ToLower(s.Profile), "atmos")
			dtsX := strings.Contains(addf, "xll x") || strings.Contains(comm, "dts:x")
			cls := AudioClass(s.CodecName, s.Profile, atmos, dtsX)
			br := atoi(s.BitRate)
			if br == 0 {
				br = atoi(tags["bps"])
			}
			noCore := false
			if cls == "dtshd_ma" || cls == "dts_x" {
				noCore = !dtsHasCore(path, s.Index)
			}
			info.Audio = append(info.Audio, AudioTrack{NoCore: noCore, Ordinal: ordinal, Index: s.Index, Codec: s.CodecName, Cls: cls,
				Channels: s.Channels, Lang: langs.Norm(tags["language"]), Title: tags["title"],
				Comment: s.Disposition["comment"] != 0, Default: s.Disposition["default"] != 0, Bitrate: br, Confirmed: true, Features: FeaturesOf(cls)})
			ordinal++
		case "video":
			if s.Disposition["attached_pic"] != 0 || (info.Video != nil && (s.CodecName == "mjpeg" || s.CodecName == "png")) {
				info.NCover++
			}
			if s.Disposition["attached_pic"] == 0 && info.Video == nil {
				v := videoOf(s, path, o.ScanFrames)
				info.Video = &v
			}
		case "subtitle":
			info.NSub++
		case "attachment":
			info.NAttach++
		}
	}
	if info.Video != nil && info.Duration > 0 {
		var audioBps int
		for _, t := range info.Audio {
			if t.Bitrate != 0 {
				audioBps += t.Bitrate
			} else {
				audioBps += GuessBps(t.Cls)
			}
		}
		var total float64
		if info.Size > 0 {
			total = float64(info.Size) * 8 / info.Duration
		}
		k := int((total - float64(audioBps)) / 1000)
		if k < 0 {
			k = 0
		}
		info.Video.Kbps = k
	}
	if o.Exact && info.Duration > 0 {
		sizes := sizesOf(path, info)
		for i := range info.Audio {
			if s := sizes[info.Audio[i].Index]; s != 0 {
				info.Audio[i].Bitrate = int(float64(s) * 8 / info.Duration)
			}
		}
		if info.Video != nil && sizes[info.Video.Index] != 0 {
			info.Video.Kbps = int(float64(sizes[info.Video.Index]) * 8 / info.Duration / 1000)
			info.Video.Exact = true
		}
	}
	DropCache(path)
	return info, nil
}

// filmLength is how long the picture and the sound last. The container announces the end of its longest track: a subtitle
// that comes or stays long after the film made it look cut short.
func (j *ffProbe) filmLength(path string) float64 {
	all, _ := strconv.ParseFloat(j.Format.Duration, 64)
	start, _ := strconv.ParseFloat(j.Format.Start, 64)
	// is there a picture or a sound after that time?
	after := func(from float64) bool {
		out, _, err := run(10*time.Minute, "ffprobe", "-v", "error", "-show_entries", "packet=codec_type,pts_time", "-read_intervals",
			strconv.FormatFloat(from, 'f', 3, 64)+"%", "-of", "csv=p=0", path)
		for _, l := range strings.Split(out, "\n") {
			kind, ts, _ := strings.Cut(strings.TrimSpace(l), ",")
			if t, e := strconv.ParseFloat(strings.Trim(ts, ","), 64); (kind == "video" || kind == "audio") && e == nil && t > from {
				return true
			}
		}
		return err != nil
	}
	early := 0.0
	if start > 1 && strings.Contains(j.Format.FormatName, "matroska") && all > start && !after(all+2) {
		early = start // ffmpeg writes the time of the end there, mkvmerge the length
	}
	film := 0.0
	for _, s := range j.Streams {
		if (s.CodecType != "video" && s.CodecType != "audio") || s.Disposition["attached_pic"] != 0 {
			continue
		}
		d, _ := strconv.ParseFloat(s.Duration, 64)
		for k, v := range s.Tags {
			var h, m int
			var sec float64
			if n, _ := fmt.Sscanf(v, "%d:%d:%f", &h, &m, &sec); d == 0 && n == 3 && strings.HasPrefix(strings.ToUpper(k), "DURATION") {
				d = float64(h*3600+m*60) + sec
			}
		}
		if d <= 0 {
			return all - early // one that does not say it: the container is believed
		}
		film = max(film, d)
	}
	if film == 0 || all-film < 5 {
		return all - early
	}
	if after(film - early + start + 2) { // (these lengths can be left from another file)
		return all - early
	}
	return film - early
}

// startOf is the time of the first thing in the file: a recording rarely begins at zero.
func startOf(path string) float64 {
	out, _, _ := run(180*time.Second, "ffprobe", "-v", "error", "-show_entries", "format=start_time", "-of", "csv=p=0", path)
	v, _ := strconv.ParseFloat(strings.Trim(out, ", \r\n"), 64)
	return max(0, v)
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func atoi(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return n
}

func mediainfoAudio(path string) []map[string]any {
	out, _, err := run(120*time.Second, "mediainfo", "--Output=JSON", path)
	if err != nil {
		return nil
	}
	var j struct {
		Media struct {
			Track []map[string]any `json:"track"`
		} `json:"media"`
	}
	if json.Unmarshal([]byte(out), &j) != nil {
		return nil
	}
	var audio []map[string]any
	for _, t := range j.Media.Track {
		if t["@type"] == "Audio" {
			audio = append(audio, t)
		}
	}
	return audio
}

// GuessBps is the typical bitrate of an audio class, used when the file does not say.
func GuessBps(cls string) int {
	m := map[string]int{"truehd": 3_500_000, "truehd_atmos": 4_500_000, "dtshd_ma": 4_000_000, "dts_x": 4_500_000,
		"ddp": 768_000, "ddp_atmos": 768_000, "ac3": 448_000, "dts": 768_000, "flac": 2_500_000, "aac": 192_000, "opus": 128_000}
	if v, ok := m[cls]; ok {
		return v
	}
	return 256_000
}

var vcodec = map[string]string{"av1": "av1", "hevc": "hevc", "h264": "h264", "vp9": "vp9", "mpeg2video": "mpeg2", "vc1": "vc1"}

func intp(v any) *int {
	switch x := v.(type) {
	case float64:
		n := int(x)
		return &n
	}
	return nil
}

func videoOf(s ffStream, path string, scan bool) Video {
	var dv *DV
	for _, sd := range s.SideData {
		t := strings.ToLower(str(sd["side_data_type"]))
		if strings.Contains(t, "dovi") || strings.Contains(t, "dolby vision") {
			dv = &DV{Profile: intp(sd["dv_profile"]), Level: intp(sd["dv_level"]), RPU: intp(sd["rpu_present_flag"]),
				EL: intp(sd["el_present_flag"]), BL: intp(sd["bl_present_flag"]), Compat: intp(sd["dv_bl_signal_compatibility_id"])}
		}
	}
	frameDV, hdr10plus := false, false
	if scan {
		var out string
		for range 2 { // (a server at its limit: without these frames a Dolby Vision or HDR10+ film would pass for another one)
			var err error
			if out, _, err = run(180*time.Second, "ffprobe", "-v", "error", "-select_streams", "v:0", "-read_intervals", "%+#3",
				"-show_frames", "-show_entries", "frame=side_data_list", "-print_format", "json", path); err == nil {
				break
			}
		}
		txt := strings.ToLower(out)
		hdr10plus = strings.Contains(txt, "2094-40") || strings.Contains(txt, "hdr10+")
		frameDV = strings.Contains(txt, "dolby vision rpu") || strings.Contains(txt, "dolby vision metadata")
	}
	hdr := "sdr"
	switch {
	case dv != nil || frameDV:
		hdr = "dv"
		if hdr10plus {
			hdr = "dv_hdr10plus"
		}
	case hdr10plus:
		hdr = "hdr10plus"
	case s.ColorTransfer == "smpte2084":
		hdr = "hdr10"
	case s.ColorTransfer == "arib-std-b67":
		hdr = "hlg"
	}
	codec := s.CodecName
	if c, ok := vcodec[codec]; ok {
		codec = c
	}
	return Video{Index: s.Index, Codec: codec, Width: s.Width, Height: s.Height, Res: ResolutionClass(s.Width, s.Height),
		PixFmt: s.PixFmt, Transfer: s.ColorTransfer, Primaries: s.ColorPrimary, Space: s.ColorSpace, DV: dv,
		DVFrames: frameDV, HDR10Plus: hdr10plus, HDR: hdr, FPS: s.AvgFrameRate}
}

// ExactSizes sums the bytes of every stream from packet sizes: one fast pass, nothing is decoded.
func ExactSizes(path string) map[int]int64 {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour) // a dead network share must not block for ever
	defer cancel()
	cmd := exec.CommandContext(ctx, Exe("ffprobe"), "-v", "error", "-show_entries", "packet=stream_index,size", "-of", "csv=p=0", path)
	pipe, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return map[int]int64{}
	}
	totals := map[int]int64{}
	sc := bufio.NewScanner(pipe)
	for sc.Scan() {
		a, b, ok := strings.Cut(strings.TrimSpace(sc.Text()), ",")
		if !ok {
			continue
		}
		i, e1 := strconv.Atoi(a)
		n, e2 := strconv.ParseInt(b, 10, 64)
		if e1 == nil && e2 == nil {
			totals[i] += n
		}
	}
	if cmd.Wait() != nil {
		return map[int]int64{} // a count that stopped half way would give false bit rates: better none (they are estimated)
	}
	return totals
}

// VideoEnd is the time (seconds) of the last picture really present in the file. The announced length proves nothing: a
// file cut short still announces the whole film. dur is that announced length; only the end of the file is read. Counted
// from the beginning of the film, whatever time the file gives it.
func VideoEnd(path string, dur float64) (float64, error) {
	start := startOf(path)
	last := func(interval string) (float64, bool) {
		args := []string{"-v", "error", "-select_streams", "v:0", "-show_entries", "packet=pts_time,dts_time", "-of", "csv=p=0"}
		if interval != "" {
			args = append(args, "-read_intervals", interval)
		}
		out, _, _ := run(30*time.Minute, "ffprobe", append(args, path)...)
		end, ok := 0.0, false
		for _, line := range strings.Split(out, "\n") {
			for _, f := range strings.Split(strings.TrimSpace(line), ",") {
				if v, e := strconv.ParseFloat(strings.TrimSpace(f), 64); e == nil && (!ok || v > end) {
					end, ok = v, true
				}
			}
		}
		return end, ok
	}
	if dur > 90 {
		if end, ok := last(strconv.FormatFloat(start+dur-60, 'f', 3, 64) + "%"); ok {
			return end - start, nil
		}
	}
	if end, ok := last(""); ok { // nothing near the announced end: read it all to know where it stops
		return end - start, nil
	}
	return 0, fmt.Errorf("%w: no picture found in the file", ErrMedia)
}

var md5Rx = regexp.MustCompile(`MD5=([0-9a-f]{32})`)

// StreamMD5 is the MD5 of the raw packets of one stream (no decoding): the tests' proof that nothing changed.
func StreamMD5(path, kind string, ordinal int, timeout time.Duration) (string, error) {
	if timeout <= 0 {
		timeout = time.Hour
	}
	out, stderr := runProgress(timeout, 0, nil, "-v", "error", "-nostdin", "-i", path, "-map", fmt.Sprintf("0:%s:%d", kind, ordinal),
		"-c", "copy", "-f", "md5", "-")
	DropCache(path) // the whole film was read: do not keep it in memory
	m := md5Rx.FindStringSubmatch(out)
	if m == nil {
		return "", fmt.Errorf("%w: hash failed: %.200s", ErrMedia, strings.TrimSpace(stderr))
	}
	return m[1], nil
}

// CutPackets says how many of the first packets of one audio stream mkvmerge leaves out when the track is moved by
// shiftMs (negative = earlier) after its time stamps are stretched by scale: a packet whose new time stamp would be
// below zero is not written. A track moved later (or not at all) loses nothing.
func CutPackets(path string, ordinal, shiftMs int, scale *[2]int) (int, error) {
	if shiftMs >= 0 {
		return 0, nil
	}
	ratio := 1.0
	if scale != nil && scale[1] != 0 && scale[0] != 0 {
		ratio = float64(scale[0]) / float64(scale[1])
	}
	secs := int(math.Ceil(float64(-shiftMs)/1000/math.Min(ratio, 1))) + 4
	out, _, err := run(10*time.Minute, "ffprobe", "-v", "error", "-select_streams", fmt.Sprintf("a:%d", ordinal), "-show_entries",
		"packet=pts_time,dts_time", "-read_intervals", fmt.Sprintf("%%+%d", secs), "-of", "csv=p=0", path)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrMedia, err)
	}
	n := 0
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		ts, ok := 0.0, false
		for _, f := range strings.Split(strings.TrimSpace(line), ",") {
			if v, e := strconv.ParseFloat(strings.TrimSpace(f), 64); e == nil {
				ts, ok = v, true
				break
			}
		}
		if !ok {
			continue
		}
		if math.Round(ts*1000)*ratio+float64(shiftMs) >= 0 {
			return n, nil
		}
		n++
	}
	return 0, fmt.Errorf("%w: no packet found after the cut", ErrMedia)
}

// CutCandidates are the numbers of packets that may be missing at the start of a track moved earlier. mkvmerge leaves
// out the packets that would start before zero and, for TrueHD, also those up to the next "major sync" (a packet that
// can be decoded on its own, one every 128 in films): both places are tried, one packet either side.
func CutCandidates(path string, ordinal, shiftMs int, scale *[2]int) ([]int, error) {
	k, err := CutPackets(path, ordinal, shiftMs, scale)
	if err != nil {
		return nil, err
	}
	var out []int
	seen := map[int]bool{}
	add := func(x int) {
		if x >= 0 && !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	add(k)
	add(k - 1)
	add(k + 1)
	if shiftMs >= 0 {
		return out, nil
	}
	secs := int(math.Ceil(float64(-shiftMs)/1000)) + 8
	txt, _, err := run(10*time.Minute, "ffprobe", "-v", "error", "-select_streams", fmt.Sprintf("a:%d", ordinal), "-show_entries",
		"packet=flags", "-read_intervals", fmt.Sprintf("%%+%d", secs), "-of", "csv=p=0", path)
	if err != nil {
		return out, nil
	}
	var keys []int
	for i, line := range strings.Split(strings.TrimSpace(txt), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "K") {
			keys = append(keys, i)
		}
	}
	for _, from := range []int{k - 1, k, k + 1} {
		for _, key := range keys {
			if key >= from {
				add(key)
				break
			}
		}
	}
	return out, nil
}

// StreamMD5Skips is StreamMD5 of one audio stream for several numbers of packets left out at the start, all from one
// reading of the file. skips[i] = 0 hashes the whole stream.
func StreamMD5Skips(path string, ordinal int, skips []int, timeout time.Duration, dur float64, cb Progress) ([]string, error) {
	asks := make([]CutAsk, len(skips))
	for i, k := range skips {
		asks[i] = CutAsk{ordinal, k}
	}
	return StreamMD5Cuts(path, asks, timeout, dur, cb)
}

// CutAsk is one audio stream without its first packets.
type CutAsk struct{ Ordinal, Skip int }

// StreamMD5Cuts hashes several audio streams, each without its first packets, in one reading of the file.
func StreamMD5Cuts(path string, asks []CutAsk, timeout time.Duration, dur float64, cb Progress) ([]string, error) {
	if timeout <= 0 {
		timeout = time.Hour
	}
	var out []string
	var err error
	w := Work{Name: "proof", Do: "cuts", In: []string{path}, Args: CutArgs{path, asks, timeout.Seconds(), dur}, Reply: &out, Cores: 1, Big: true, Same: true, Tell: toTold(cb)}
	if e := share(w, func() { out, err = cutsHere(path, asks, timeout, dur, cb) }); e != nil {
		return nil, e
	}
	return out, err
}

func cutsHere(path string, asks []CutAsk, timeout time.Duration, dur float64, cb Progress) ([]string, error) {
	dir, err := os.MkdirTemp("", "ag-md5-")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMedia, err)
	}
	defer os.RemoveAll(dir)
	args := []string{"-v", "error", "-nostdin", "-i", path}
	for i, a := range asks {
		args = append(args, "-map", fmt.Sprintf("0:a:%d", a.Ordinal), "-c", "copy")
		if a.Skip > 0 {
			args = append(args, "-bsf:a", fmt.Sprintf(`noise=drop=lt(n\,%d)`, a.Skip)) // drops the first packets
		}
		args = append(args, "-f", "md5", filepath.Join(dir, fmt.Sprintf("%d.md5", i)))
	}
	_, stderr := runProgress(timeout, dur, cb, args...)
	DropCache(path)
	if readTrouble(stderr) {
		return nil, fmt.Errorf("%w: the file could not be read to the end (disk or network error)", ErrMedia)
	}
	out := make([]string, len(asks))
	for i := range asks {
		b, _ := os.ReadFile(filepath.Join(dir, fmt.Sprintf("%d.md5", i)))
		m := md5Rx.FindStringSubmatch(string(b))
		if m == nil {
			return nil, fmt.Errorf("%w: hash failed: %.200s", ErrMedia, strings.TrimSpace(stderr))
		}
		out[i] = m[1]
	}
	return out, nil
}

// dtsHasCore tells whether a DTS-HD track still carries its DTS core. A packet that starts with the core's sync word
// (7FFE8001) has it; one that starts with the extension's own sync word (64582025) is lossless only. When the file
// cannot be read, the answer is "yes": nothing is added on a doubt.
func dtsHasCore(path string, stream int) bool {
	out, _, err := run(60*time.Second, "ffprobe", "-v", "error", "-select_streams", strconv.Itoa(stream), "-show_packets",
		"-read_intervals", "%+#1", "-show_data", "-print_format", "json", path)
	if err != nil {
		return true
	}
	return coreFromPacketDump(out)
}

// coreFromPacketDump reads the first bytes of the first packet from ffprobe's JSON (-show_data hex dump).
func coreFromPacketDump(js string) bool {
	var j struct {
		Packets []struct {
			Data string `json:"data"`
		} `json:"packets"`
	}
	if json.Unmarshal([]byte(js), &j) != nil || len(j.Packets) == 0 {
		return true
	}
	var hex strings.Builder
	for _, line := range strings.Split(j.Packets[0].Data, "\n") {
		if i := strings.Index(line, ":"); i >= 0 {
			line = line[i+1:]
		}
		for _, f := range strings.Fields(line) {
			if len(f) == 4 || len(f) == 2 {
				hex.WriteString(strings.ToLower(f))
			} else {
				break // the text part of the dump
			}
		}
		if hex.Len() >= 8 {
			break
		}
	}
	h := hex.String()
	if len(h) < 8 {
		return true
	}
	return h[:8] != "64582025"
}

// PacketCount is the number of packets of the first video stream (read without decoding).
func PacketCount(path string) (int, error) {
	out, _, err := run(30*time.Minute, "ffprobe", "-v", "error", "-select_streams", "v:0", "-count_packets", "-show_entries",
		"stream=nb_read_packets", "-of", "csv=p=0", path)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrMedia, err)
	}
	n, e := strconv.Atoi(strings.TrimSpace(out))
	if e != nil {
		return 0, fmt.Errorf("%w: packet count unreadable", ErrMedia)
	}
	return n, nil
}

// PictureFrames are the MD5 of each DECODED picture of `dur` seconds of the first video stream, starting at `start`.
func PictureFrames(path string, start, dur float64) ([]string, error) {
	out, stderr, _ := run(30*time.Minute, "ffmpeg", "-v", "error", "-nostdin", "-ss", strconv.FormatFloat(start, 'f', 3, 64), "-i", path,
		"-t", strconv.FormatFloat(dur, 'f', 3, 64), "-map", "0:v:0", "-an", "-sn", "-f", "framemd5", "-")
	var res []string
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(strings.TrimSpace(line), ",")
		if len(f) >= 6 && !strings.HasPrefix(f[0], "#") {
			res = append(res, strings.TrimSpace(f[5]))
		}
	}
	if len(res) == 0 {
		return nil, fmt.Errorf("%w: picture hash failed: %.200s", ErrMedia, strings.TrimSpace(stderr))
	}
	return res, nil
}

// SamePictureRun tells whether two short stretches show the same pictures. Time stamps rounded differently by two
// containers make a stretch start or end a picture or two sooner: up to `slack` pictures at the edges are ignored,
// every picture in between must be identical.
func SamePictureRun(a, b []string, slack int) bool {
	if len(a) == 0 || len(b) == 0 || len(a)-len(b) > slack || len(b)-len(a) > slack {
		return false
	}
	for off := -slack; off <= slack; off++ { // b[i] is matched with a[i+off]
		lo, hi := max(0, -off), min(len(b), len(a)-off)
		if hi-lo < min(len(a), len(b))-slack || hi <= lo {
			continue
		}
		same := true
		for i := lo; i < hi && same; i++ {
			same = a[i+off] == b[i]
		}
		if same {
			return true
		}
	}
	return false
}
