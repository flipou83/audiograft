package clients

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"
)

// Transmission talks to transmission-daemon (version 3 or later: the labels it needs are not known before).
type Transmission struct {
	torrentBase
	base, user, pw string
}

var transmissionID sync.Map // address -> its session number

// NewTransmission accepts the address of its page as well as the one of its RPC.
func NewTransmission(u, user, password string) *Transmission {
	t := &Transmission{base: address(u, "/web", "/rpc", "/transmission"), user: strings.TrimSpace(user), pw: password}
	t.torrentBase = torrentBase{"Transmission", t.All, t.Files}
	return t
}

func (t *Transmission) Kind() string    { return "transmission" }
func (t *Transmission) Address() string { return t.base }

func (t *Transmission) ask(method string, args map[string]any, out any) error {
	body, _ := json.Marshal(map[string]any{"method": method, "arguments": args})
	c := *shared(t.base)
	c.Timeout = 60 * time.Second
	for try := 0; ; try++ {
		r, err := http.NewRequest("POST", t.base+"/transmission/rpc", bytes.NewReader(body))
		if err != nil {
			return t.err("the address '%s' is not valid: check it in Settings", t.base)
		}
		r.Header.Set("Content-Type", "application/json")
		if id, ok := transmissionID.Load(t.base); ok {
			r.Header.Set("X-Transmission-Session-Id", id.(string))
		}
		if t.user != "" || t.pw != "" {
			r.SetBasicAuth(t.user, t.pw)
		}
		resp, err := c.Do(r)
		if err != nil {
			return away(t.err("not reachable at %s: %v", t.base, cause(err)))
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
		resp.Body.Close()
		if err != nil {
			return away(t.err("%v", err))
		}
		switch {
		case resp.StatusCode == http.StatusConflict && try < 2: // it gives the number to use from now on
			transmissionID.Store(t.base, resp.Header.Get("X-Transmission-Session-Id"))
			continue
		case resp.StatusCode == http.StatusUnauthorized:
			return away(t.err("the user name or the password is refused"))
		case resp.StatusCode == http.StatusForbidden:
			return away(t.err("it refuses the address of Audiograft: add it to its white list (rpc-whitelist, or switch rpc-whitelist-enabled off)"))
		case resp.StatusCode == http.StatusMisdirectedRequest:
			return away(t.err("it refuses the name it is called by: use its IP address (or rpc-host-whitelist)"))
		case resp.StatusCode != http.StatusOK:
			return away(t.err("HTTP %d at %s: check the address (http://IP:port)", resp.StatusCode, t.base))
		}
		var a struct {
			Result string          `json:"result"`
			Args   json.RawMessage `json:"arguments"`
		}
		if json.Unmarshal(b, &a) != nil || a.Result == "" {
			return t.err("the answer is not the one expected")
		}
		if a.Result != "success" {
			return t.err("%s", a.Result)
		}
		if out == nil {
			return nil
		}
		return json.Unmarshal(a.Args, out)
	}
}

func cause(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// Settings are its settings.
func (t *Transmission) Settings() (m map[string]any, err error) {
	return m, t.ask("session-get", nil, &m)
}

// Version is its version.
func (t *Transmission) Version() (string, error) {
	m, err := t.Settings()
	if err == nil && toFloat(m["rpc-version"]) < 16 {
		err = t.err("version %s is too old: version 3 or later is needed", str(m["version"]))
	}
	return str(m["version"]), err
}

// Troubles are the torrents that stopped on an error (it has no journal to read).
func (t *Transmission) Troubles() ([]Trouble, error) {
	l, err := t.raw("name", "error", "errorString", "activityDate")
	var out []Trouble
	for _, x := range l {
		if x.Error == 3 {
			out = append(out, Trouble{time.Unix(x.Activity, 0), x.Name + ": " + x.ErrorString})
		}
	}
	return out, err
}

// Connected: it never says whether it is cut from the Internet.
func (t *Transmission) Connected() bool { return true }

// Slowed says whether its alternative limits are on.
func (t *Transmission) Slowed() bool {
	m, err := t.Settings()
	return err == nil && m["alt-speed-enabled"] == true
}

// Speed is what it receives now, in MB/s.
func (t *Transmission) Speed() (float64, error) {
	var m map[string]any
	err := t.ask("session-stats", nil, &m)
	return toFloat(m["downloadSpeed"]) / 1e6, err
}

// DefaultSavePath is the folder it saves to by default.
func (t *Transmission) DefaultSavePath() (string, error) {
	m, err := t.Settings()
	return str(m["download-dir"]), err
}

// FreeGB is the free space (GB) of that folder.
func (t *Transmission) FreeGB() *float64 {
	dir, err := t.DefaultSavePath()
	var m map[string]any
	if err != nil || t.ask("free-space", map[string]any{"path": dir}, &m) != nil || toFloat(m["size-bytes"]) < 0 || m["size-bytes"] == nil {
		return nil
	}
	v := toFloat(m["size-bytes"]) / 1073741824
	return &v
}

// Categories are the labels in use: it keeps no list of them.
func (t *Transmission) Categories() (out []string, err error) {
	l, err := t.raw("labels")
	seen := map[string]bool{}
	for _, x := range l {
		for _, n := range x.Labels {
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	return out, err
}

// Add gives it a torrent.
func (t *Transmission) Add(link, category, tag, savePath string) error {
	file, other, err := t.fetched(link)
	if err != nil {
		return err
	}
	return t.add(file, other, category, tag, savePath)
}

// AddFile gives it a .torrent file.
func (t *Transmission) AddFile(torrent []byte, category, tag, savePath string) error {
	return t.add(torrent, "", category, tag, savePath)
}

func (t *Transmission) add(file []byte, link, category, tag, savePath string) error {
	args := map[string]any{"paused": false}
	if file != nil {
		args["metainfo"] = base64.StdEncoding.EncodeToString(file)
	} else {
		args["filename"] = link
	}
	if savePath != "" {
		args["download-dir"] = savePath
	}
	var got struct {
		Added *struct {
			Hash string `json:"hashString"`
		} `json:"torrent-added"`
		Double *struct {
			Hash string `json:"hashString"`
		} `json:"torrent-duplicate"`
	}
	if err := t.ask("torrent-add", args, &got); err != nil {
		return err
	}
	if got.Double != nil || got.Added == nil || got.Added.Hash == "" {
		return t.err("it refused the torrent (it already has it)")
	}
	if category != "" { // (torrent-add only knows the labels since version 4)
		if err := t.ask("torrent-set", map[string]any{"ids": []string{got.Added.Hash}, "labels": []string{strings.ReplaceAll(category, ",", " ")}}, nil); err != nil {
			return err
		}
	}
	tagged.Store(tag, strings.ToLower(got.Added.Hash))
	return nil
}

// Export: it does not give its .torrent files.
func (t *Transmission) Export(string) ([]byte, error) { return nil, ErrNoFiles }

type transmissionTorrent struct {
	Hash        string   `json:"hashString"`
	Name        string   `json:"name"`
	Added       float64  `json:"addedDate"`
	Done        float64  `json:"percentDone"`
	Meta        float64  `json:"metadataPercentComplete"`
	Status      int      `json:"status"`
	Error       int      `json:"error"`
	ErrorString string   `json:"errorString"`
	Dir         string   `json:"downloadDir"`
	Labels      []string `json:"labels"`
	Wanted      int64    `json:"sizeWhenDone"`
	Got         int64    `json:"downloadedEver"`
	Have        int64    `json:"haveValid"`
	HaveMore    int64    `json:"haveUnchecked"`
	DoneAt      float64  `json:"doneDate"`
	Rate        float64  `json:"rateDownload"`
	Seeds       int      `json:"peersSendingToUs"`
	Desired     int64    `json:"desiredAvailable"`
	Left        int64    `json:"leftUntilDone"`
	Activity    int64    `json:"activityDate"`
	Trackers    []struct {
		Announce string `json:"announce"`
		Seeders  int    `json:"seederCount"`
	} `json:"trackerStats"`
}

var transmissionFields = []string{"hashString", "name", "addedDate", "percentDone", "metadataPercentComplete", "status", "error", "errorString", "downloadDir", "labels",
	"sizeWhenDone", "downloadedEver", "haveValid", "haveUnchecked", "doneDate", "rateDownload", "peersSendingToUs", "desiredAvailable", "leftUntilDone", "trackerStats"}

func (t *Transmission) raw(fields ...string) ([]transmissionTorrent, error) {
	var l struct {
		Torrents []transmissionTorrent `json:"torrents"`
	}
	return l.Torrents, t.ask("torrent-get", map[string]any{"fields": fields}, &l)
}

func (x transmissionTorrent) torrent(unfinished string) Torrent {
	t := Torrent{Hash: strings.ToLower(x.Hash), Name: x.Name, AddedOn: x.Added, Progress: x.Done, SavePath: x.Dir, Size: x.Wanted, Downloaded: max(x.Got, x.Have+x.HaveMore),
		CompletionOn: x.DoneAt, Seeds: x.Seeds, Available: -1, Category: strings.Join(x.Labels, ",")}
	dir := x.Dir
	if unfinished != "" && x.Left > 0 {
		dir = unfinished
	}
	t.ContentPath = path.Join(dir, x.Name)
	if len(x.Trackers) > 0 {
		t.Tracker = x.Trackers[0].Announce
	}
	for _, k := range x.Trackers {
		t.Swarm = max(t.Swarm, k.Seeders)
	}
	if x.Wanted > 0 && x.Meta >= 1 {
		t.Available = float64(x.Wanted-x.Left+x.Desired) / float64(x.Wanted)
	}
	whole := x.Meta >= 1 && x.Left == 0
	up := func(down, up string) string {
		if whole {
			return up
		}
		return down
	}
	switch {
	case x.Error == 3 && strings.Contains(strings.ToLower(x.ErrorString), "no data found"):
		t.State = "missingFiles"
	case x.Error == 3:
		t.State = "error"
	case x.Status == 0:
		t.State = up("stoppedDL", "stoppedUP")
	case x.Status == 1 || x.Status == 2:
		t.State = up("checkingDL", "checkingUP")
	case x.Status == 3:
		t.State = "queuedDL"
	case x.Status == 5:
		t.State = "queuedUP"
	case x.Status == 6:
		t.State = "uploading"
	case x.Meta < 1:
		t.State = "metaDL"
	case x.Rate > 0:
		t.State = "downloading"
	default:
		t.State = "stalledDL"
	}
	return t
}

// All lists every torrent.
func (t *Transmission) All() ([]Torrent, error) {
	l, err := t.raw(transmissionFields...)
	if err != nil {
		return nil, err
	}
	unfinished := ""
	if m, err := t.Settings(); err == nil && m["incomplete-dir-enabled"] == true {
		unfinished = str(m["incomplete-dir"])
	}
	out := make([]Torrent, 0, len(l))
	for _, x := range l {
		out = append(out, x.torrent(unfinished))
	}
	return out, nil
}

// Torrents lists those that carry a label.
func (t *Transmission) Torrents(category string) ([]Torrent, error) {
	l, err := t.All()
	return ofCategory(l, category), err
}

// Files are the files of a torrent.
func (t *Transmission) Files(h string) ([]File, error) {
	var l struct {
		Torrents []struct {
			Files []struct {
				Name string `json:"name"`
				Size int64  `json:"length"`
				Got  int64  `json:"bytesCompleted"`
			} `json:"files"`
			Stats []struct {
				Wanted   bool `json:"wanted"`
				Priority int  `json:"priority"`
			} `json:"fileStats"`
		} `json:"torrents"`
	}
	if err := t.ask("torrent-get", map[string]any{"ids": []string{h}, "fields": []string{"files", "fileStats"}}, &l); err != nil {
		return nil, err
	}
	if len(l.Torrents) == 0 {
		return nil, t.err("it no longer has this torrent")
	}
	var out []File
	for i, f := range l.Torrents[0].Files {
		x := File{Index: i, Name: f.Name, Size: f.Size, Progress: 1}
		if f.Size > 0 {
			x.Progress = float64(f.Got) / float64(f.Size)
		}
		if s := l.Torrents[0].Stats; i < len(s) && s[i].Wanted {
			x.Priority = 1
			if s[i].Priority > 0 {
				x.Priority = 7
			}
		}
		out = append(out, x)
	}
	return out, nil
}

// OnlyFile keeps one file of the torrent.
func (t *Transmission) OnlyFile(h string, files []File, keep int) error {
	args := map[string]any{"ids": []string{h}, "files-wanted": []int{keep}, "priority-high": []int{keep}}
	var others []int
	for _, f := range files {
		if f.Index != keep {
			others = append(others, f.Index)
		}
	}
	if len(others) > 0 { // (an empty list would mean "all of them")
		args["files-unwanted"] = others
	}
	return t.ask("torrent-set", args, nil)
}

func (t *Transmission) on(method string, hashes []string, more map[string]any) error {
	if hashes = someHashes(hashes); len(hashes) == 0 { // (no number would mean "all of them")
		return nil
	}
	args := map[string]any{"ids": hashes}
	for k, v := range more {
		args[k] = v
	}
	return t.ask(method, args, nil)
}

// Pause stops torrents.
func (t *Transmission) Pause(hashes []string) error { return t.on("torrent-stop", hashes, nil) }

// Resume starts one again.
func (t *Transmission) Resume(h string) error { return t.on("torrent-start", []string{h}, nil) }

// Recheck compares what was received with what the torrent announces.
func (t *Transmission) Recheck(h string) error { return t.on("torrent-verify", []string{h}, nil) }

// Delete removes a torrent, and its files when asked.
func (t *Transmission) Delete(h string, files bool) error {
	return t.on("torrent-remove", []string{h}, map[string]any{"delete-local-data": files})
}
