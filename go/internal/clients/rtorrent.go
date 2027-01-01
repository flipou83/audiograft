package clients

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
)

// RTorrent talks to rTorrent: through a web server (http://IP/RPC2, or the plugin "httprpc" of ruTorrent), or straight to
// its own port (scgi://IP:5000).
type RTorrent struct {
	torrentBase
	base, user, pw string
	// Erase deletes what a torrent has left on the disk: rTorrent never deletes a file by itself.
	Erase func(path string) error
}

// NewRTorrent completes the address: without a page, /RPC2 is asked.
func NewRTorrent(u, user, password string) *RTorrent {
	u = address(u)
	if p, err := url.Parse(u); err == nil && p.Scheme != "scgi" && p.Path == "" && u != "" {
		u += "/RPC2"
	}
	r := &RTorrent{base: u, user: strings.TrimSpace(user), pw: password}
	r.torrentBase = torrentBase{"rTorrent", r.All, r.Files}
	return r
}

func (r *RTorrent) Kind() string    { return "rtorrent" }
func (r *RTorrent) Address() string { return r.base }

type xmlValue struct {
	Str   *string `xml:"string"`
	I4    *string `xml:"i4"`
	I8    *string `xml:"i8"`
	Int   *string `xml:"int"`
	Array *struct {
		Values []xmlValue `xml:"data>value"`
	} `xml:"array"`
	Struct *struct {
		Members []struct {
			Name  string   `xml:"name"`
			Value xmlValue `xml:"value"`
		} `xml:"member"`
	} `xml:"struct"`
	Text string `xml:",chardata"`
}

func (v xmlValue) any() any {
	switch {
	case v.Str != nil:
		return *v.Str
	case v.I4 != nil, v.I8 != nil, v.Int != nil:
		for _, s := range []*string{v.I4, v.I8, v.Int} {
			if s != nil {
				n, _ := strconv.ParseInt(strings.TrimSpace(*s), 10, 64)
				return float64(n)
			}
		}
	case v.Array != nil:
		out := []any{}
		for _, x := range v.Array.Values {
			out = append(out, x.any())
		}
		return out
	case v.Struct != nil:
		out := map[string]any{}
		for _, m := range v.Struct.Members {
			out[m.Name] = m.Value.any()
		}
		return out
	}
	return v.Text
}

func (r *RTorrent) ask(method string, params ...any) (any, error) {
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0"?><methodCall><methodName>` + method + `</methodName><params>`)
	for _, p := range params {
		b.WriteString("<param><value>")
		switch x := p.(type) {
		case []byte:
			b.WriteString("<base64>" + base64.StdEncoding.EncodeToString(x) + "</base64>")
		case int:
			fmt.Fprintf(&b, "<i4>%d</i4>", x)
		default:
			b.WriteString("<string>")
			_ = xml.EscapeText(&b, []byte(fmt.Sprint(x)))
			b.WriteString("</string>")
		}
		b.WriteString("</value></param>")
	}
	b.WriteString("</params></methodCall>")
	ans, err := r.send(b.Bytes())
	if err != nil {
		return nil, err
	}
	var a struct {
		Value *xmlValue `xml:"params>param>value"`
		Fault *xmlValue `xml:"fault>value"`
	}
	if err := xml.Unmarshal(ans, &a); err != nil {
		return nil, r.err("the answer is not the one expected at %s", r.base)
	}
	if a.Fault != nil {
		m, _ := a.Fault.any().(map[string]any)
		return nil, r.err("%s (%s)", str(m["faultString"]), method)
	}
	if a.Value == nil {
		return nil, r.err("the answer is not the one expected at %s", r.base)
	}
	return a.Value.any(), nil
}

func (r *RTorrent) send(body []byte) ([]byte, error) {
	if strings.HasPrefix(r.base, "scgi://") {
		return r.scgi(body)
	}
	q, err := http.NewRequest("POST", r.base, bytes.NewReader(body))
	if err != nil {
		return nil, r.err("the address '%s' is not valid: check it in Settings", r.base)
	}
	q.Header.Set("Content-Type", "text/xml")
	if r.user != "" || r.pw != "" {
		q.SetBasicAuth(r.user, r.pw)
	}
	c := *shared(r.base)
	c.Timeout = 60 * time.Second
	resp, err := c.Do(q)
	if err != nil {
		return nil, away(r.err("not reachable at %s: %v", r.base, cause(err)))
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
	if err != nil {
		return nil, away(r.err("%v", err))
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return nil, away(r.err("the user name or the password is refused"))
	case resp.StatusCode != http.StatusOK:
		return nil, away(r.err("HTTP %d at %s: check the address (http://IP/RPC2, or scgi://IP:port)", resp.StatusCode, r.base))
	}
	return b, nil
}

// scgi asks rTorrent without a web server in between.
func (r *RTorrent) scgi(body []byte) ([]byte, error) {
	u, err := url.Parse(r.base)
	if err != nil || u.Host == "" {
		return nil, r.err("the address '%s' is not valid: check it in Settings", r.base)
	}
	c, err := net.DialTimeout("tcp4", u.Host, connectTimeout)
	if err != nil {
		return nil, away(r.err("not reachable at %s: %v", r.base, err))
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(60 * time.Second))
	head := "CONTENT_LENGTH\x00" + strconv.Itoa(len(body)) + "\x00SCGI\x001\x00REQUEST_METHOD\x00POST\x00REQUEST_URI\x00/RPC2\x00"
	if _, err := fmt.Fprintf(c, "%d:%s,%s", len(head), head, body); err != nil {
		return nil, away(r.err("%v", err))
	}
	in := bufio.NewReader(c)
	h, err := textproto.NewReader(in).ReadMIMEHeader()
	if err != nil {
		return nil, away(r.err("%v", err))
	}
	b, err := io.ReadAll(io.LimitReader(in, 256<<20))
	if n, _ := strconv.Atoi(h.Get("Content-Length")); err != nil || n > len(b) {
		return nil, away(r.err("its answer was cut"))
	}
	return b, nil
}

func (r *RTorrent) text(method string, params ...any) (string, error) {
	v, err := r.ask(method, append([]any{""}, params...)...)
	return str(v), err
}

// Version is its version.
func (r *RTorrent) Version() (string, error) { return r.text("system.client_version") }

// Settings are the few that matter here.
func (r *RTorrent) Settings() (map[string]any, error) {
	out := map[string]any{}
	for _, k := range []string{"directory.default", "throttle.global_down.max_rate", "throttle.global_up.max_rate", "throttle.max_downloads.global", "network.port_range", "dht.mode", "pieces.hash.on_completion"} {
		if v, err := r.ask(k, ""); err == nil {
			out[k] = v
		} else if len(out) == 0 {
			return nil, err
		}
	}
	return out, nil
}

// Troubles: its torrents that stopped with a message.
func (r *RTorrent) Troubles() ([]Trouble, error) {
	l, err := r.list("d.name=", "d.message=", "d.hashing_failed=")
	var out []Trouble
	for _, x := range l {
		if len(x) > 2 && str(x[1]) != "" && toFloat(x[2]) != 0 {
			out = append(out, Trouble{time.Now(), str(x[0]) + ": " + str(x[1])})
		}
	}
	return out, err
}

// Connected: it never says whether it is cut from the Internet.
func (r *RTorrent) Connected() bool { return true }

// Slowed: it has no alternative limits.
func (r *RTorrent) Slowed() bool { return false }

// Speed is what it receives now, in MB/s.
func (r *RTorrent) Speed() (float64, error) {
	v, err := r.ask("throttle.global_down.rate", "")
	return toFloat(v) / 1e6, err
}

// DefaultSavePath is the folder it saves to by default.
func (r *RTorrent) DefaultSavePath() (string, error) { return r.text("directory.default") }

// FreeGB is the free space (GB) where its torrents are, nil while it has none.
func (r *RTorrent) FreeGB() *float64 {
	l, err := r.list("d.free_diskspace=")
	if err != nil || len(l) == 0 || len(l[0]) == 0 {
		return nil
	}
	v := toFloat(l[0][0]) / 1073741824
	return &v
}

// Categories are the labels in use (those of ruTorrent, which writes them in the same place).
func (r *RTorrent) Categories() (out []string, err error) {
	l, err := r.All()
	seen := map[string]bool{"": true}
	for _, t := range l {
		if !seen[t.Category] {
			seen[t.Category] = true
			out = append(out, t.Category)
		}
	}
	return out, err
}

// Add gives it a torrent.
func (r *RTorrent) Add(link, category, tag, savePath string) error {
	file, other, err := r.fetched(link)
	if err != nil {
		return err
	}
	if file == nil && MagnetHash(other) == "" {
		return r.err("this link cannot be read")
	}
	return r.add(file, other, category, tag, savePath)
}

// AddFile gives it a .torrent file.
func (r *RTorrent) AddFile(torrent []byte, category, tag, savePath string) error {
	return r.add(torrent, "", category, tag, savePath)
}

// quoted writes a value inside a command of rTorrent.
func quoted(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

func (r *RTorrent) add(file []byte, link, category, tag, savePath string) error {
	h := MagnetHash(link)
	if file != nil {
		h = TorrentHash(file)
	}
	if h == "" {
		return r.err("it is not a valid torrent")
	}
	if t, err := r.One(h); err != nil {
		return err
	} else if t != nil {
		return r.err("it refused the torrent (it already has it)")
	}
	params := []any{"", link}
	method := "load.start"
	if file != nil {
		params[1], method = file, "load.raw_start"
	}
	params = append(params, "d.custom1.set="+quoted(url.PathEscape(category)), "d.custom.set=addtime,"+strconv.FormatInt(time.Now().Unix(), 10))
	if savePath != "" {
		params = append(params, "d.directory.set="+quoted(savePath))
	}
	if _, err := r.ask(method, params...); err != nil {
		return err
	}
	for range 100 { // it says nothing when it refuses one
		if t, err := r.One(h); err == nil && t != nil {
			tagged.Store(tag, h)
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return r.err("it refused the torrent")
}

// Export: it does not give its .torrent files.
func (r *RTorrent) Export(string) ([]byte, error) { return nil, ErrNoFiles }

func (r *RTorrent) list(fields ...string) (out [][]any, err error) {
	p := []any{"", "main"}
	for _, f := range fields {
		p = append(p, f)
	}
	v, err := r.ask("d.multicall2", p...)
	if err != nil {
		return nil, err
	}
	l, _ := v.([]any)
	for _, x := range l {
		row, _ := x.([]any)
		out = append(out, row)
	}
	return out, nil
}

// All lists every torrent.
func (r *RTorrent) All() ([]Torrent, error) {
	l, err := r.list("d.hash=", "d.name=", "d.custom=addtime", "d.timestamp.started=", "d.timestamp.finished=", "d.size_bytes=", "d.completed_bytes=", "d.left_bytes=",
		"d.complete=", "d.is_active=", "d.is_open=", "d.state=", "d.hashing=", "d.message=", "d.is_multi_file=", "d.directory=", "d.base_path=", "d.custom1=", "d.down.rate=",
		"d.peers_complete=", "d.is_meta=", "d.hashing_failed=", "d.down.total=", "d.base_filename=")
	if err != nil {
		return nil, err
	}
	out := make([]Torrent, 0, len(l))
	for _, x := range l {
		if len(x) < 24 {
			return nil, r.err("the answer is not the one expected")
		}
		n := func(i int) float64 { return toFloat(x[i]) }
		t := Torrent{Hash: strings.ToLower(str(x[0])), Name: str(x[1]), AddedOn: n(2), CompletionOn: n(4), Size: int64(n(5)), Downloaded: int64(max(n(6), n(22))), ContentPath: str(x[16]),
			SavePath: str(x[15]), Seeds: int(n(19)), Available: -1}
		if t.AddedOn == 0 {
			t.AddedOn = n(3)
		}
		if t.Category, err = url.PathUnescape(str(x[17])); err != nil {
			t.Category = str(x[17])
		}
		if n(14) == 1 { // several files: its folder is the one of the torrent
			t.SavePath = path.Dir(t.SavePath)
		}
		if t.ContentPath == "" {
			t.ContentPath = path.Join(t.SavePath, or1(str(x[23]), t.Name))
		}
		if t.Size > 0 {
			t.Progress = n(6) / n(5)
		}
		if n(20) == 1 {
			t.Progress = 0
		}
		done := n(8) == 1 && n(20) == 0
		msg := strings.ToLower(str(x[13]))
		switch {
		case n(21) == 1 || n(11) == 1 && n(9) == 0 && n(12) == 0 && !done && msg != "" || strings.Contains(msg, "no space") || strings.Contains(msg, "storage error") || strings.Contains(msg, "download registered as completed"):
			t.State = "error"
		case n(12) != 0 && done:
			t.State = "checkingUP"
		case n(12) != 0:
			t.State = "checkingDL"
		case n(11) == 0 || n(9) == 0:
			t.State = map[bool]string{false: "stoppedDL", true: "stoppedUP"}[done]
		case n(20) == 1:
			t.State = "metaDL"
		case done:
			t.State = "uploading"
		case n(18) > 0:
			t.State = "downloading"
		default:
			t.State = "stalledDL"
		}
		out = append(out, t)
	}
	return out, nil
}

// One is a torrent by its number. Its progress is the one of the files that are wanted, as in the other programs.
func (r *RTorrent) One(h string) (*Torrent, error) {
	t, err := r.torrentBase.One(h)
	if err != nil || t == nil || t.State == "metaDL" {
		return t, err
	}
	l, err := r.filesOf(t)
	if err != nil {
		return t, nil
	}
	want, got := 0.0, 0.0
	for _, f := range l {
		if f.Priority > 0 {
			want, got = want+float64(f.Size), got+float64(f.Size)*f.Progress
		}
	}
	if want > 0 {
		t.Size, t.Progress = int64(want), min(1, got/want)
	}
	return t, nil
}

// Torrents lists those that carry a label.
func (r *RTorrent) Torrents(category string) ([]Torrent, error) {
	l, err := r.All()
	return ofCategory(l, category), err
}

// Files are the files of a torrent; the names begin with its folder, as in qBittorrent.
func (r *RTorrent) Files(h string) ([]File, error) {
	t, err := r.torrentBase.One(h)
	if err != nil {
		return nil, err
	}
	if t == nil {
		return nil, r.err("it no longer has this torrent")
	}
	if t.State == "metaDL" {
		return nil, nil
	}
	return r.filesOf(t)
}

func (r *RTorrent) filesOf(t *Torrent) ([]File, error) {
	h := strings.ToUpper(t.Hash)
	v, err := r.ask("f.multicall", h, "", "f.path=", "f.size_bytes=", "f.completed_chunks=", "f.size_chunks=", "f.priority=")
	if err != nil {
		return nil, err
	}
	multi, _ := r.ask("d.is_multi_file", h)
	dir, _ := r.ask("d.directory", h)
	l, _ := v.([]any)
	var out []File
	for i, x := range l {
		f, _ := x.([]any)
		if len(f) < 5 {
			continue
		}
		y := File{Index: i, Name: str(f[0]), Size: int64(toFloat(f[1])), Progress: 1}
		if toFloat(multi) == 1 {
			y.Name = path.Join(path.Base(str(dir)), y.Name)
		}
		if n := toFloat(f[3]); n > 0 {
			y.Progress = toFloat(f[2]) / n
		}
		if p := toFloat(f[4]); p > 0 {
			y.Priority = map[bool]int{false: 1, true: 7}[p > 1]
		}
		out = append(out, y)
	}
	return out, nil
}

// OnlyFile keeps one file of the torrent.
func (r *RTorrent) OnlyFile(h string, files []File, keep int) error {
	h = strings.ToUpper(h)
	for _, f := range files {
		p := 0
		if f.Index == keep {
			p = 2
		}
		if _, err := r.ask("f.priority.set", h+":f"+strconv.Itoa(f.Index), p); err != nil {
			return err
		}
	}
	_, err := r.ask("d.update_priorities", h)
	return err
}

// Pause stops torrents.
func (r *RTorrent) Pause(hashes []string) error {
	for _, h := range someHashes(hashes) {
		for _, m := range []string{"d.stop", "d.close"} {
			if _, err := r.ask(m, strings.ToUpper(h)); err != nil {
				return err
			}
		}
	}
	return nil
}

// Resume starts one again.
func (r *RTorrent) Resume(h string) error {
	if h == "" {
		return nil
	}
	h = strings.ToUpper(h)
	if _, err := r.ask("d.open", h); err != nil {
		return err
	}
	_, err := r.ask("d.start", h)
	return err
}

// Recheck compares what was received with what the torrent announces.
func (r *RTorrent) Recheck(h string) error {
	if h == "" {
		return nil
	}
	_, err := r.ask("d.check_hash", strings.ToUpper(h))
	return err
}

// Delete removes a torrent, and its files when asked (through Erase).
func (r *RTorrent) Delete(h string, files bool) error {
	if h == "" {
		return nil
	}
	t, err := r.One(h)
	if err != nil || t == nil {
		return err
	}
	where := t.ContentPath
	if where == "" || path.Clean(where) == path.Clean(t.SavePath) || path.Dir(path.Clean(where)) != path.Clean(t.SavePath) {
		where = "" // never the folder of all the downloads
	}
	if _, err := r.ask("d.erase", strings.ToUpper(h)); err != nil {
		return err
	}
	if files && where != "" && r.Erase != nil {
		return r.Erase(where)
	}
	return nil
}
