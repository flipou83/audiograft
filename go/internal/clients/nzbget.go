package clients

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ErrNzbget is anything that went wrong talking to NZBGet.
var ErrNzbget = errors.New("NZBGet")

// NZBGet is a client of NZBGet (version 16 or later).
type NZBGet struct {
	base, user, pw string
	every          time.Duration
	// Erase deletes what a finished download has left on the disk: NZBGet forgets it, and leaves its files.
	Erase func(path string) error
}

// NewNZBGet trims the address.
func NewNZBGet(u, user, password string) *NZBGet {
	return &NZBGet{base: address(u, "/jsonrpc", "/xmlrpc", "/index.html"), user: strings.TrimSpace(user), pw: password, every: 2 * time.Second}
}

func (n *NZBGet) Kind() string    { return "nzbget" }
func (n *NZBGet) Address() string { return n.base }

func (n *NZBGet) err(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrNzbget}, a...)...)
}

func (n *NZBGet) ask(out any, method string, params ...any) error {
	if params == nil {
		params = []any{}
	}
	body, _ := json.Marshal(map[string]any{"version": "1.1", "id": 1, "method": method, "params": params})
	r, err := http.NewRequest("POST", n.base+"/jsonrpc", bytes.NewReader(body))
	if err != nil {
		return n.err("the address '%s' is not valid: check it in Settings", n.base)
	}
	r.Header.Set("Content-Type", "application/json")
	r.SetBasicAuth(n.user, n.pw)
	c := *shared(n.base)
	c.Timeout = 60 * time.Second
	resp, err := c.Do(r)
	if err != nil {
		return away(n.err("not reachable at %s: %v", n.base, cause(err)))
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
	if err != nil {
		return away(n.err("%v", err))
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return away(n.err("the user name or the password is refused"))
	case resp.StatusCode != http.StatusOK:
		return away(n.err("HTTP %d at %s: check the address (http://IP:port)", resp.StatusCode, n.base))
	}
	var a struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(b, &a) != nil {
		return n.err("the answer is not the one expected")
	}
	if a.Error != nil {
		return n.err("%s", a.Error.Message)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(a.Result, out); err != nil {
		return n.err("the answer is not the one expected")
	}
	return nil
}

// Version is its version.
func (n *NZBGet) Version() (v string, err error) { return v, n.ask(&v, "version") }

// Settings are its settings.
func (n *NZBGet) Settings() (map[string]any, error) {
	var l []struct{ Name, Value string }
	if err := n.ask(&l, "config"); err != nil {
		return nil, err
	}
	out := map[string]any{}
	for _, x := range l {
		out[x.Name] = x.Value
	}
	return out, nil
}

// Troubles are the warnings and the errors of its journal.
func (n *NZBGet) Troubles() (out []Trouble, err error) {
	var l []struct {
		Kind, Text string
		Time       int64
	}
	if err := n.ask(&l, "log", 0, 1000); err != nil {
		return nil, err
	}
	for _, x := range l {
		if x.Kind == "WARNING" || x.Kind == "ERROR" {
			out = append(out, Trouble{time.Unix(x.Time, 0), x.Text})
		}
	}
	return out, nil
}

type nzbgetStatus struct {
	Rate     float64 `json:"DownloadRate"`
	FreeMB   float64 `json:"FreeDiskSpaceMB"`
	LeftMB   float64 `json:"RemainingSizeMB"`
	Paused   bool    `json:"DownloadPaused"`
	StandBy  bool    `json:"ServerStandBy"`
	Settling bool    `json:"QuotaReached"`
}

func (n *NZBGet) state() (s nzbgetStatus, err error) { return s, n.ask(&s, "status") }

// Speed is what it receives now, in MB/s.
func (n *NZBGet) Speed() (float64, error) {
	s, err := n.state()
	return s.Rate / 1e6, err
}

// Downloading says whether it is receiving data right now (more than 1 MB per second).
func (n *NZBGet) Downloading() bool {
	s, err := n.state()
	return err == nil && !s.StandBy && s.Rate > 1<<20
}

// FreeGB is the free space (GB) of its folder, without what its queue still has to write.
func (n *NZBGet) FreeGB() (*float64, error) {
	s, err := n.state()
	if err != nil {
		return nil, err
	}
	if s.FreeMB <= 0 { // its folder does not exist yet: it does not know
		return nil, nil
	}
	v := (s.FreeMB - s.LeftMB) / 1024
	return &v, nil
}

// Full says whether a job failed because there is no room left.
func (n *NZBGet) Full(failure string) (float64, bool) {
	s, err := n.state()
	return s.FreeMB / 1024, err == nil && (s.FreeMB > 0 && s.FreeMB/1024 < 2 || strings.Contains(strings.ToUpper(failure), "SPACE"))
}

// folder writes a setting whose value names another one ("${MainDir}/dst").
func folder(set map[string]any, name string) string {
	v := str(set[name])
	for range 5 {
		i := strings.Index(v, "${")
		j := strings.Index(v[max(0, i):], "}")
		if i < 0 || j < 0 {
			break
		}
		v = v[:i] + str(set[v[i+2:i+j]]) + v[i+j+1:]
	}
	return v
}

// Folders are its folders of unfinished and of finished downloads.
func (n *NZBGet) Folders() (string, string, error) {
	s, err := n.Settings()
	if err != nil {
		return "", "", err
	}
	return or1(folder(s, "InterDir"), folder(s, "DestDir")), folder(s, "DestDir"), nil
}

// Categories are the names of its categories.
func (n *NZBGet) Categories() (out []string, err error) {
	s, err := n.Settings()
	for i := 1; i < 200; i++ {
		v := str(s["Category"+strconv.Itoa(i)+".Name"])
		if v == "" {
			break
		}
		out = append(out, v)
	}
	return out, err
}

// StartsAgain: it waits for room by itself, and goes on once there is some.
func (n *NZBGet) StartsAgain() (bool, error) { return true, nil }

// RefusedTypes: it deletes types of files from a download, and never stops one for them.
func (n *NZBGet) RefusedTypes() ([]string, error) { return nil, nil }

// NewsServers are the news servers it uses.
func (n *NZBGet) NewsServers() (out []NewsServer, err error) {
	s, err := n.Settings()
	for i := 1; i < 100; i++ {
		k := "Server" + strconv.Itoa(i) + "."
		if s[k+"Host"] == nil {
			break
		}
		if str(s[k+"Host"]) == "" || str(s[k+"Active"]) == "no" {
			continue
		}
		p, _ := strconv.Atoi(str(s[k+"Port"]))
		out = append(out, NewsServer{Host: str(s[k+"Host"]), User: str(s[k+"Username"]), Port: p, SSL: str(s[k+"Encryption"]) == "yes"})
	}
	return out, err
}

func (n *NZBGet) add(content, category, name string) (string, error) {
	id := 0
	if name = strings.ReplaceAll(trunc(name, 120), "/", " "); !strings.HasSuffix(strings.ToLower(name), ".nzb") {
		name += ".nzb"
	}
	// (FORCE: its own guard against doubles would put aside a version that Audiograft asks for again on purpose)
	if err := n.ask(&id, "append", name, content, category, 0, false, false, "", 0, "FORCE", []any{}); err != nil {
		return "", err
	}
	if id <= 0 {
		return "", n.err("%w the NZB", ErrRefused)
	}
	return strconv.Itoa(id), nil
}

// AddURL gives it an NZB link.
func (n *NZBGet) AddURL(link, category, name string) (string, error) {
	return n.add(link, category, name)
}

// AddNZB gives it an NZB already fetched.
func (n *NZBGet) AddNZB(nzb []byte, category, name string) (string, error) {
	return n.add(base64.StdEncoding.EncodeToString(nzb), category, name)
}

type nzbgetJob struct {
	ID       int     `json:"NZBID"`
	Name     string  `json:"NZBName"`
	Kind     string  `json:"Kind"`
	Status   string  `json:"Status"`
	Category string  `json:"Category"`
	DestDir  string  `json:"DestDir"`
	FinalDir string  `json:"FinalDir"`
	SizeMB   float64 `json:"FileSizeMB"`
	LeftMB   float64 `json:"RemainingSizeMB"`
	PausedMB float64 `json:"PausedSizeMB"`
	GotMB    float64 `json:"DownloadedSizeMB"`
	Active   int     `json:"ActiveDownloads"`
	Info     string  `json:"PostInfoText"`
	Stage    float64 `json:"PostStageProgress"`
	At       float64 `json:"HistoryTime"`
	FailMB   float64 `json:"FailedArticles"`
	Health   float64 `json:"Health"`
}

func (n *NZBGet) queue() (l []nzbgetJob, err error) { return l, n.ask(&l, "listgroups", 0) }
func (n *NZBGet) past() (l []nzbgetJob, err error)  { return l, n.ask(&l, "history", false) }

// Status reads the state of a job.
func (n *NZBGet) Status(id string) (JobStatus, error) {
	q, err := n.queue()
	if err != nil {
		return JobStatus{}, err
	}
	busy := false
	for _, x := range q {
		if strconv.Itoa(x.ID) != id {
			busy = busy || x.Status == "DOWNLOADING"
			continue
		}
		s := JobStatus{Name: x.Name, Msg: strings.ToLower(x.Status)}
		if x.SizeMB > 0 {
			s.Progress = min(1, max(0, (x.SizeMB-x.LeftMB)/x.SizeMB))
		}
		switch x.Status {
		case "QUEUED":
			s.State, s.Behind = "queued", busy
		case "PAUSED":
			s.State, s.Held = "queued", true
		case "DOWNLOADING":
			s.State = "downloading"
		case "FETCHING":
			s.State = "fetching"
		default: // it checks, repairs, unpacks, moves
			s.State, s.Progress = "post", 1
			s.Action = x.Info
			if x.Stage > 0 {
				s.Action = fmt.Sprintf("%s %.0f%%", x.Info, x.Stage/10)
			}
		}
		if x.Kind == "URL" {
			s.State = "fetching"
		}
		return s, nil
	}
	h, err := n.past()
	if err != nil {
		return JobStatus{}, err
	}
	for _, x := range h {
		if strconv.Itoa(x.ID) != id {
			continue
		}
		dir := or1(x.FinalDir, x.DestDir)
		switch {
		case strings.HasPrefix(x.Status, "SUCCESS"), x.Status == "WARNING/SCRIPT", x.Status == "WARNING/REPAIRABLE" && x.Health >= 1000:
			return JobStatus{State: "completed", Progress: 1, Path: &dir, Name: x.Name}, nil
		}
		return JobStatus{State: "failed", Progress: 1, Msg: strings.ToLower(x.Status), Name: x.Name}, nil
	}
	return JobStatus{State: "gone", Msg: "not found in NZBGet"}, nil
}

// FindByName finds the NZB Prowlarr just sent: first in the queue, then among the finished ones.
func (n *NZBGet) FindByName(same func(string) bool, since float64, timeout time.Duration) (string, error) {
	for end := time.Now().Add(timeout); time.Now().Before(end); time.Sleep(n.every) {
		q, err := n.queue()
		if err != nil {
			return "", err
		}
		for _, x := range q {
			if same(x.Name) {
				return strconv.Itoa(x.ID), nil
			}
		}
		h, err := n.past()
		if err != nil {
			return "", err
		}
		for _, x := range h {
			if same(x.Name) && x.At >= since-15 {
				return strconv.Itoa(x.ID), nil
			}
		}
	}
	return "", n.err("the NZB sent by Prowlarr did not show up (is it the same NZBGet?)")
}

// FetchProblem is the latest warning about a job whose NZB could not be fetched.
func (n *NZBGet) FetchProblem(name string) string {
	l, err := n.Troubles()
	key := strings.ToLower(trunc(name, 25))
	if err != nil || key == "" {
		return ""
	}
	for _, x := range slices.Backward(l) {
		if strings.Contains(strings.ToLower(x.Text), key) {
			return trunc(x.Text, 200)
		}
	}
	return ""
}

// AllJobs lists every job; the finished ones may be asked for one category only.
func (n *NZBGet) AllJobs(only string) ([]Job, error) {
	q, err := n.queue()
	if err != nil {
		return nil, err
	}
	h, err := n.past()
	if err != nil {
		return nil, err
	}
	var out []Job
	for _, x := range q {
		out = append(out, Job{ID: strconv.Itoa(x.ID), Name: x.Name, Where: "queue", Cat: x.Category})
	}
	for _, x := range h {
		if only != "" && !strings.EqualFold(x.Category, only) {
			continue
		}
		j := Job{ID: strconv.Itoa(x.ID), Name: x.Name, Where: "history", Cat: x.Category, Done: &x.At}
		if d := or1(x.FinalDir, x.DestDir); d != "" {
			j.Path = &d
		}
		out = append(out, j)
	}
	return out, nil
}

// Jobs lists every job of a category.
func (n *NZBGet) Jobs(category string) ([]Job, error) {
	l, err := n.AllJobs(category)
	return slices.DeleteFunc(l, func(j Job) bool { return !strings.EqualFold(j.Cat, category) }), err
}

func (n *NZBGet) edit(command, param, id string) error {
	i, err := strconv.Atoi(id)
	if err != nil {
		return nil // not one of its jobs
	}
	return n.ask(nil, "editqueue", command, param, []int{i})
}

// SetPriority moves a job ahead (the numbers are those of SABnzbd).
func (n *NZBGet) SetPriority(id string, prio int) error {
	p := map[int]string{2: "900", 1: "50", 0: "0", -1: "-50"}[prio]
	return n.edit("GroupSetPriority", or1(p, "0"), id)
}

// Pause stops its downloads.
func (n *NZBGet) Pause() error { return n.ask(nil, "pausedownload") }

// Resume starts them again.
func (n *NZBGet) Resume() error { return n.ask(nil, "resumedownload") }

// ResumeJob starts one paused job again.
func (n *NZBGet) ResumeJob(id string) error { return n.edit("GroupResume", "", id) }

// Delete removes a job and its files, whether queued or finished (those of a finished one through Erase).
func (n *NZBGet) Delete(id string) error {
	s, err := n.Status(id)
	if err != nil {
		return err
	}
	if s.State == "gone" {
		return nil
	}
	if s.State != "completed" && s.State != "failed" {
		return n.edit("GroupFinalDelete", "", id)
	}
	dir := n.ownFolder(id)
	if err := n.edit("HistoryFinalDelete", "", id); err != nil || dir == "" || n.Erase == nil {
		return err
	}
	return n.Erase(dir)
}

// ownFolder is the folder a finished job has for itself alone ("" = none: never the one of all the downloads, nor the one of
// a category).
func (n *NZBGet) ownFolder(id string) string {
	h, err := n.past()
	if err != nil {
		return ""
	}
	set, err := n.Settings()
	if err != nil {
		return ""
	}
	shared := []string{folder(set, "DestDir"), folder(set, "InterDir"), folder(set, "MainDir")}
	cats, _ := n.Categories()
	for i, c := range cats {
		shared = append(shared, path.Join(shared[0], c), folder(set, "Category"+strconv.Itoa(i+1)+".DestDir"))
	}
	for _, x := range h {
		if strconv.Itoa(x.ID) != id {
			continue
		}
		dir := path.Clean(or1(x.FinalDir, x.DestDir))
		for _, s := range append(shared, path.Join(shared[0], x.Category)) {
			if s = path.Clean(s); dir == s || strings.HasPrefix(s+"/", dir+"/") {
				return ""
			}
		}
		if len(dir) < 2 || dir[0] != '/' {
			return ""
		}
		return dir
	}
	return ""
}
