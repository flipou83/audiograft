package clients

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Deluge talks to the web page of Deluge (version 2; "deluge-web", port 8112): it only asks for a password.
type Deluge struct {
	torrentBase
	base, pw string
}

// delugeDoor is one login to a Deluge.
type delugeDoor struct {
	mu   sync.Mutex
	c    *http.Client
	open bool
	no   error // a refused password is remembered for a moment
	noAt time.Time
}

var (
	delugeMu    sync.Mutex
	delugeDoors = map[[2]string]*delugeDoor{}
)

// NewDeluge trims the address.
func NewDeluge(u, password string) *Deluge {
	d := &Deluge{base: address(u, "/json"), pw: password}
	d.torrentBase = torrentBase{"Deluge", d.All, d.Files}
	return d
}

func (d *Deluge) Kind() string    { return "deluge" }
func (d *Deluge) Address() string { return d.base }

func (d *Deluge) door() *delugeDoor {
	delugeMu.Lock()
	defer delugeMu.Unlock()
	k := [2]string{d.base, d.pw}
	if delugeDoors[k] == nil {
		c := withCookies()
		c.Timeout = 60 * time.Second
		delugeDoors[k] = &delugeDoor{c: c}
	}
	return delugeDoors[k]
}

// send is one question; code is the number of Deluge's error (1 = not logged in).
func (d *Deluge) send(c *http.Client, method string, params []any, out any) (code int, err error) {
	if params == nil {
		params = []any{}
	}
	body, _ := json.Marshal(map[string]any{"id": 1, "method": method, "params": params})
	r, err := http.NewRequest("POST", d.base+"/json", bytes.NewReader(body))
	if err != nil {
		return 0, d.err("the address '%s' is not valid: check it in Settings", d.base)
	}
	r.Header.Set("Content-Type", "application/json")
	resp, err := c.Do(r)
	if err != nil {
		return 0, away(d.err("not reachable at %s: %v", d.base, cause(err)))
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
	if err != nil {
		return 0, away(d.err("%v", err))
	}
	if resp.StatusCode != http.StatusOK {
		return 0, away(d.err("HTTP %d at %s: check the address, the one of its web page (port 8112)", resp.StatusCode, d.base))
	}
	var a struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
			Code    int    `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(b, &a) != nil {
		return 0, d.err("the answer is not the one expected")
	}
	if a.Error != nil {
		return a.Error.Code, d.err("%s", trunc(a.Error.Message, 200))
	}
	if out == nil || len(a.Result) == 0 {
		return 0, nil
	}
	if err := json.Unmarshal(a.Result, out); err != nil {
		return 0, d.err("the answer is not the one expected")
	}
	return 0, nil
}

// enter logs in, and has the web page connected to the daemon.
func (d *Deluge) enter(o *delugeDoor) error {
	if o.no != nil && time.Since(o.noAt) < refusedPause {
		return o.no
	}
	o.no = nil
	in := false
	if _, err := d.send(o.c, "auth.login", []any{d.pw}, &in); err != nil {
		return err
	}
	if !in {
		o.no, o.noAt = away(d.err("the password of its web page is refused")), time.Now()
		return o.no
	}
	on := false
	if _, err := d.send(o.c, "web.connected", nil, &on); err != nil {
		return err
	}
	if !on { // the web page is open, but it does not know which daemon to talk to
		var hosts [][]any
		if _, err := d.send(o.c, "web.get_hosts", nil, &hosts); err != nil {
			return err
		}
		if len(hosts) == 0 {
			return away(d.err("its web page is not connected to any daemon: open it and choose one"))
		}
		if _, err := d.send(o.c, "web.connect", []any{hosts[0][0]}, nil); err != nil {
			return away(err)
		}
		for range 20 {
			if _, _ = d.send(o.c, "web.connected", nil, &on); on {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if !on {
			return away(d.err("its web page cannot reach the daemon"))
		}
	}
	o.open = true
	return nil
}

func (d *Deluge) ask(out any, method string, params ...any) error {
	o := d.door()
	for try := 0; ; try++ {
		o.mu.Lock()
		var err error
		if !o.open {
			err = d.enter(o)
		}
		o.mu.Unlock()
		if err != nil {
			return err
		}
		code, err := d.send(o.c, method, params, out)
		// 1: the login has expired. 2: the method is not known, which is what the page says while it is cut from the daemon
		if (code == 1 || code == 2) && try == 0 {
			o.mu.Lock()
			o.open = false
			o.mu.Unlock()
			continue
		}
		return err
	}
}

// Version is the version of the daemon.
func (d *Deluge) Version() (v string, err error) {
	if err = d.ask(&v, "daemon.get_version"); err != nil { // (Deluge 1 said it otherwise)
		if e := d.ask(&v, "daemon.info"); e == nil {
			return v, nil
		}
	}
	return v, err
}

// Settings are the settings of the daemon.
func (d *Deluge) Settings() (m map[string]any, err error) {
	return m, d.ask(&m, "core.get_config")
}

// Troubles are the torrents that stopped on an error.
func (d *Deluge) Troubles() ([]Trouble, error) {
	l, err := d.raw(nil, "name", "state", "message")
	var out []Trouble
	for _, x := range l {
		if x.State == "Error" {
			out = append(out, Trouble{time.Now(), x.Name + ": " + x.Message})
		}
	}
	return out, err
}

// Connected: nobody known in the shared directory of addresses (DHT), nobody connected and nothing received.
func (d *Deluge) Connected() bool {
	var s map[string]any
	if d.ask(&s, "core.get_session_status", []string{"dht_nodes", "num_peers", "payload_download_rate", "has_incoming_connections"}) != nil {
		return true
	}
	if toFloat(s["dht_nodes"]) > 0 || toFloat(s["num_peers"]) > 0 || toFloat(s["payload_download_rate"]) > 0 || s["has_incoming_connections"] == true {
		return true
	}
	var dht bool
	return d.ask(&dht, "core.get_config_value", "dht") != nil || !dht
}

// Slowed: it has no alternative limits.
func (d *Deluge) Slowed() bool { return false }

// Speed is what it receives now, in MB/s.
func (d *Deluge) Speed() (float64, error) {
	var s map[string]any
	err := d.ask(&s, "core.get_session_status", []string{"payload_download_rate"})
	return toFloat(s["payload_download_rate"]) / 1e6, err
}

// FreeGB is the free space (GB) of its usual folder.
func (d *Deluge) FreeGB() *float64 {
	var b float64
	if d.ask(&b, "core.get_free_space") != nil || b < 0 {
		return nil
	}
	b /= 1073741824
	return &b
}

// DefaultSavePath is the folder it saves to by default.
func (d *Deluge) DefaultSavePath() (s string, err error) {
	return s, d.ask(&s, "core.get_config_value", "download_location")
}

var reLabel = regexp.MustCompile(`[^a-z0-9_-]+`)

func delugeLabel(s string) string {
	return strings.Trim(reLabel.ReplaceAllString(strings.ToLower(s), "-"), "-")
}

// labels says whether its "Label" plugin is on; asked to, it switches it on (it comes with Deluge).
func (d *Deluge) labels(on bool) bool {
	var l []string
	if d.ask(&l, "core.get_enabled_plugins") != nil {
		return false
	}
	if slices.Contains(l, "Label") {
		return true
	}
	if !on || d.ask(nil, "core.enable_plugin", "Label") != nil {
		return false
	}
	for range 20 { // its methods come a moment later
		if d.ask(nil, "label.get_labels") == nil {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}

// Categories are its labels.
func (d *Deluge) Categories() (l []string, err error) {
	if !d.labels(false) {
		return nil, nil
	}
	return l, d.ask(&l, "label.get_labels")
}

// Add gives it a torrent.
func (d *Deluge) Add(link, category, tag, savePath string) error {
	file, other, err := d.fetched(link)
	if err != nil {
		return err
	}
	return d.add(file, other, category, tag, savePath)
}

// AddFile gives it a .torrent file.
func (d *Deluge) AddFile(torrent []byte, category, tag, savePath string) error {
	return d.add(torrent, "", category, tag, savePath)
}

func (d *Deluge) add(file []byte, link, category, tag, savePath string) error {
	opt := map[string]any{"add_paused": false, "sequential_download": true, "prioritize_first_last_pieces": true}
	if savePath != "" {
		opt["download_location"] = savePath
	}
	h := ""
	var err error
	switch {
	case file != nil:
		err = d.ask(&h, "core.add_torrent_file", "audiograft.torrent", base64.StdEncoding.EncodeToString(file), opt)
	case strings.HasPrefix(strings.ToLower(link), "magnet:"):
		err = d.ask(&h, "core.add_torrent_magnet", link, opt)
	default:
		err = d.ask(&h, "core.add_torrent_url", link, opt)
	}
	if err != nil {
		return err
	}
	if h == "" {
		return d.err("it refused the torrent (it may already have it)")
	}
	h = strings.ToLower(h)
	tagged.Store(tag, h)
	if name := delugeLabel(category); name != "" && d.labels(true) {
		_ = d.ask(nil, "label.add", name) // (an error when it exists)
		_ = d.ask(nil, "label.set_torrent", h, name)
	}
	return nil
}

// Export: it does not give its .torrent files.
func (d *Deluge) Export(string) ([]byte, error) { return nil, ErrNoFiles }

type delugeTorrent struct {
	Hash     string  `json:"hash"`
	Name     string  `json:"name"`
	State    string  `json:"state"`
	Message  string  `json:"message"`
	Added    float64 `json:"time_added"`
	DoneAt   float64 `json:"completed_time"`
	Progress float64 `json:"progress"`
	Dir      string  `json:"save_path"`
	Moved    string  `json:"download_location"`
	Label    string  `json:"label"`
	Wanted   int64   `json:"total_wanted"`
	Done     int64   `json:"total_done"`
	Got      int64   `json:"all_time_download"`
	Rate     float64 `json:"download_payload_rate"`
	Seeds    int     `json:"num_seeds"`
	Swarm    int     `json:"total_seeds"`
	Copies   float64 `json:"distributed_copies"`
	Tracker  string  `json:"tracker_host"`
	Meta     *bool   `json:"has_metadata"`
	Finished bool    `json:"is_finished"`
	Files    []struct {
		Index int    `json:"index"`
		Path  string `json:"path"`
		Size  int64  `json:"size"`
	} `json:"files"`
	FileDone []float64 `json:"file_progress"`
	FilePrio []int     `json:"file_priorities"`
}

var delugeFields = []string{"hash", "name", "state", "message", "time_added", "completed_time", "progress", "save_path", "download_location", "label", "total_wanted", "total_done",
	"all_time_download", "download_payload_rate", "num_seeds", "total_seeds", "distributed_copies", "tracker_host", "has_metadata", "is_finished"}

func (d *Deluge) raw(filter map[string]any, fields ...string) (map[string]delugeTorrent, error) {
	if filter == nil {
		filter = map[string]any{}
	}
	var m map[string]delugeTorrent
	return m, d.ask(&m, "core.get_torrents_status", filter, fields)
}

func (x delugeTorrent) torrent() Torrent {
	t := Torrent{Hash: strings.ToLower(x.Hash), Name: x.Name, AddedOn: x.Added, Progress: x.Progress / 100, SavePath: or1(x.Moved, x.Dir), Category: x.Label, Size: x.Wanted,
		Downloaded: max(x.Got, x.Done), CompletionOn: x.DoneAt, ContentPath: path.Join(or1(x.Dir, x.Moved), x.Name), Tracker: x.Tracker, Seeds: x.Seeds, Swarm: max(0, x.Swarm), Available: x.Copies}
	up := func(down, up string) string {
		if x.Finished {
			return up
		}
		return down
	}
	switch x.State {
	case "Error":
		t.State = "error"
	case "Paused":
		t.State = up("stoppedDL", "stoppedUP")
	case "Queued":
		t.State = up("queuedDL", "queuedUP")
	case "Checking":
		t.State = up("checkingDL", "checkingUP")
	case "Moving":
		t.State = "moving"
	case "Allocating":
		t.State = "allocating"
	case "Seeding":
		t.State = "uploading"
	default:
		switch {
		case x.Meta != nil && !*x.Meta:
			t.State = "metaDL"
		case x.Rate > 0:
			t.State = "downloading"
		default:
			t.State = "stalledDL"
		}
	}
	return t
}

func or1(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// All lists every torrent.
func (d *Deluge) All() ([]Torrent, error) {
	m, err := d.raw(nil, delugeFields...)
	out := make([]Torrent, 0, len(m))
	for _, x := range m {
		out = append(out, x.torrent())
	}
	return out, err
}

// Torrents lists those that carry a label.
func (d *Deluge) Torrents(category string) ([]Torrent, error) {
	l, err := d.All()
	return ofCategory(l, delugeLabel(category)), err
}

// One is a torrent by its number.
func (d *Deluge) One(h string) (*Torrent, error) {
	if h == "" {
		return nil, nil
	}
	m, err := d.raw(map[string]any{"id": []string{strings.ToLower(h)}}, delugeFields...)
	for _, x := range m {
		t := x.torrent()
		return &t, nil
	}
	return nil, err
}

// Files are the files of a torrent.
func (d *Deluge) Files(h string) ([]File, error) {
	m, err := d.raw(map[string]any{"id": []string{strings.ToLower(h)}}, "files", "file_progress", "file_priorities")
	if err != nil {
		return nil, err
	}
	for _, x := range m {
		var out []File
		for i, f := range x.Files {
			y := File{Index: f.Index, Name: f.Path, Size: f.Size, Priority: 1}
			if i < len(x.FileDone) {
				y.Progress = x.FileDone[i]
			}
			if i < len(x.FilePrio) {
				y.Priority = x.FilePrio[i]
			}
			out = append(out, y)
		}
		return out, nil
	}
	return nil, d.err("it no longer has this torrent")
}

// OnlyFile keeps one file of the torrent.
func (d *Deluge) OnlyFile(h string, files []File, keep int) error {
	prio := make([]int, len(files))
	for i, f := range files {
		if f.Index == keep {
			prio[i] = 7
		}
	}
	return d.ask(nil, "core.set_torrent_options", []string{strings.ToLower(h)}, map[string]any{"file_priorities": prio})
}

// Pause stops torrents.
func (d *Deluge) Pause(hashes []string) error {
	for _, h := range someHashes(hashes) {
		if err := d.ask(nil, "core.pause_torrent", strings.ToLower(h)); err != nil {
			return err
		}
	}
	return nil
}

// Resume starts one again.
func (d *Deluge) Resume(h string) error {
	if h == "" {
		return nil
	}
	return d.ask(nil, "core.resume_torrent", strings.ToLower(h))
}

// Recheck compares what was received with what the torrent announces.
func (d *Deluge) Recheck(h string) error {
	if h == "" {
		return nil
	}
	return d.ask(nil, "core.force_recheck", []string{strings.ToLower(h)})
}

// Delete removes a torrent, and its files when asked.
func (d *Deluge) Delete(h string, files bool) error {
	if h == "" {
		return nil
	}
	if t, err := d.One(h); err == nil && t == nil { // it is gone already: that is an error for Deluge
		return nil
	}
	return d.ask(nil, "core.remove_torrent", strings.ToLower(h), files)
}
