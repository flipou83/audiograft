package clients

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ErrSab is anything that went wrong talking to SABnzbd.
var ErrSab = errors.New("SABnzbd")

// SAB is a minimal SABnzbd API client (Usenet).
type SAB struct {
	Base, Key string
	Timeout   time.Duration
	Every     time.Duration // pause between two looks in FindByName (2 s; shortened by tests)
}

// NewSAB trims the address.
func NewSAB(u, key string) *SAB {
	return &SAB{Base: strings.TrimRight(u, "/"), Key: key, Timeout: 60 * time.Second, Every: 2 * time.Second}
}

func (s *SAB) get(params map[string]string) (map[string]any, error) {
	q := url.Values{}
	for k, v := range params {
		q.Set(k, v)
	}
	q.Set("apikey", s.Key)
	q.Set("output", "json")
	c := *shared(s.Base)
	c.Timeout = s.Timeout
	resp, err := c.Get(s.Base + "/api?" + q.Encode())
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // the full address holds the API key: only the cause is kept
		}
		return nil, away(fmt.Errorf("%w: %v", ErrSab, Redact(err.Error())))
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return nil, sabStatus(resp.StatusCode, b)
	}
	var j any
	if err := json.Unmarshal(b, &j); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSab, err)
	}
	m, _ := j.(map[string]any)
	if m == nil {
		return map[string]any{}, nil
	}
	if e := m["error"]; truthy(e) {
		err := fmt.Errorf("%w: %v", ErrSab, e)
		if keyRefused(fmt.Sprint(e)) {
			err = away(err)
		}
		return nil, err
	}
	return m, nil
}

// sabStatus is the error of an answer that is not 200. SABnzbd says 403 when it refuses the key or the name it is called
// by: that says nothing about the release.
func sabStatus(code int, body []byte) error {
	why := http.StatusText(code)
	if code == http.StatusForbidden && len(body) > 0 {
		why += ": " + trunc(string(body), 120)
	}
	err := fmt.Errorf("%w: %d %s", ErrSab, code, why)
	if awayStatus(code) || code == http.StatusForbidden {
		err = away(err)
	}
	return err
}

func sub(m map[string]any, k string) map[string]any {
	x, _ := m[k].(map[string]any)
	if x == nil {
		return map[string]any{}
	}
	return x
}

func slots(m map[string]any) []map[string]any {
	var out []map[string]any
	l, _ := m["slots"].([]any)
	for _, s := range l {
		if x, ok := s.(map[string]any); ok {
			out = append(out, x)
		}
	}
	return out
}

func str(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

// Version is SABnzbd's version string (connection test).
func (s *SAB) Version() (string, error) {
	j, err := s.get(map[string]string{"mode": "version"})
	if err != nil {
		return "", err
	}
	if v := str(j["version"]); v != "" {
		return v, nil
	}
	return "?", nil
}

// AddURL gives SABnzbd an NZB link in Audiograft's own category and returns the job id.
func (s *SAB) AddURL(link, category, name string) (string, error) {
	j, err := s.get(map[string]string{"mode": "addurl", "name": link, "cat": category, "nzbname": trunc(name, 120)})
	if err != nil {
		return "", err
	}
	ids, _ := j["nzo_ids"].([]any)
	if !truthy(j["status"]) || len(ids) == 0 {
		return "", fmt.Errorf("%w refused the NZB", ErrSab)
	}
	return str(ids[0]), nil
}

// ErrRefused: SABnzbd answered, and said no.
var ErrRefused = errors.New("refused")

// AddNZB gives SABnzbd an NZB already fetched (asking the indexer for it again would count twice in its daily limit).
func (s *SAB) AddNZB(nzb []byte, category, name string) (string, error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	for k, v := range map[string]string{"mode": "addfile", "cat": category, "nzbname": trunc(name, 120), "apikey": s.Key, "output": "json"} {
		_ = w.WriteField(k, v)
	}
	p, err := w.CreateFormFile("name", "film.nzb")
	if err != nil {
		return "", err
	}
	_, _ = p.Write(nzb)
	_ = w.Close()
	c := *shared(s.Base)
	c.Timeout = s.Timeout
	resp, err := c.Post(s.Base+"/api", w.FormDataContentType(), &body)
	if err != nil {
		return "", away(fmt.Errorf("%w: %v", ErrSab, Redact(err.Error())))
	}
	defer resp.Body.Close()
	var j struct {
		Status bool     `json:"status"`
		IDs    []string `json:"nzo_ids"`
	}
	txt, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", away(fmt.Errorf("%w: %v", ErrSab, Redact(err.Error())))
	}
	if err := sabStatus(resp.StatusCode, txt); errors.Is(err, ErrAway) {
		return "", err
	}
	if json.Unmarshal(txt, &j) != nil || !j.Status || len(j.IDs) == 0 {
		return "", fmt.Errorf("%w: %w the NZB", ErrSab, ErrRefused)
	}
	return j.IDs[0], nil
}

// NewsServer is one news server of SABnzbd (never its password: SABnzbd does not give it).
type NewsServer struct {
	Host, User string
	Port       int
	SSL        bool
}

// Speed is what SABnzbd receives now, in MB/s.
func (s *SAB) Speed() (float64, error) {
	j, err := s.get(map[string]string{"mode": "queue", "limit": "1"})
	if err != nil {
		return 0, err
	}
	return toFloat(sub(j, "queue")["kbpersec"]) * 1024 / 1e6, nil
}

// NewsServers are the news servers SABnzbd uses.
func (s *SAB) NewsServers() ([]NewsServer, error) {
	j, err := s.get(map[string]string{"mode": "get_config", "section": "servers"})
	if err != nil {
		return nil, err
	}
	var out []NewsServer
	l, _ := sub(j, "config")["servers"].([]any)
	for _, x := range l {
		m, _ := x.(map[string]any)
		if m == nil || str(m["host"]) == "" || !truthy(m["enable"]) {
			continue
		}
		out = append(out, NewsServer{Host: str(m["host"]), User: str(m["username"]), Port: int(toFloat(m["port"])), SSL: truthy(m["ssl"])})
	}
	return out, nil
}

// RefusedTypes are the types of files (".avi", ".exe") for which SABnzbd stops a download, as set by its owner.
func (s *SAB) RefusedTypes() ([]string, error) {
	j, err := s.get(map[string]string{"mode": "get_config", "section": "misc"})
	if err != nil {
		return nil, err
	}
	m := sub(sub(j, "config"), "misc")
	if m == nil || toFloat(m["action_on_unwanted_extensions"]) == 0 || toFloat(m["unwanted_extensions_mode"]) != 0 {
		return nil, nil // it does nothing about them, or the list is the one of the types it accepts
	}
	var out []string
	add := func(t string) {
		if t = strings.ToLower(strings.TrimSpace(t)); t != "" {
			out = append(out, "."+strings.TrimPrefix(t, "."))
		}
	}
	switch l := m["unwanted_extensions"].(type) {
	case []any:
		for _, x := range l {
			add(str(x))
		}
	case string:
		for _, x := range strings.Split(l, ",") {
			add(x)
		}
	}
	return out, nil
}

// StartsAgain says whether SABnzbd starts again by itself after it paused because its drive was full (not its own habit).
func (s *SAB) StartsAgain() (bool, error) {
	j, err := s.get(map[string]string{"mode": "get_config", "section": "misc"})
	if err != nil {
		return false, err
	}
	m := sub(sub(j, "config"), "misc")
	v, known := m["fulldisk_autoresume"]
	return !known || truthy(v), nil // (an old version does not have it: nothing to advise)
}

// SetPriority moves a queued NZB ahead (1 = high, 2 = force, 0 = normal, -1 = low): it is how the next versions of a film
// are fetched before other films, instead of waiting behind everything queued meanwhile.
func (s *SAB) SetPriority(nzo string, prio int) error {
	_, err := s.get(map[string]string{"mode": "queue", "name": "priority", "value": nzo, "value2": strconv.Itoa(prio)})
	return err
}

// FindByName finds the NZB Prowlarr just sent: first in the queue, then in the history.
func (s *SAB) FindByName(same func(string) bool, since float64, timeout time.Duration) (string, error) {
	end := time.Now().Add(timeout)
	for time.Now().Before(end) {
		q, err := s.get(map[string]string{"mode": "queue"})
		if err != nil {
			return "", err
		}
		for _, sl := range slots(sub(q, "queue")) {
			if same(str(sl["filename"])) {
				return str(sl["nzo_id"]), nil
			}
		}
		h, err := s.get(map[string]string{"mode": "history", "limit": "20"})
		if err != nil {
			return "", err
		}
		for _, sl := range slots(sub(h, "history")) {
			if same(str(sl["name"])) && toFloat(sl["completed"]) >= since-15 {
				return str(sl["nzo_id"]), nil
			}
		}
		time.Sleep(s.Every)
	}
	return "", fmt.Errorf("%w: the NZB sent by Prowlarr did not show up in SABnzbd (is it the same SABnzbd?)", ErrSab)
}

// JobStatus is the state of one job.
type JobStatus struct {
	State    string  `json:"state"` // queued|fetching|downloading|post|completed|failed|gone
	Name     string  `json:"name,omitempty"`
	Progress float64 `json:"progress"`
	Path     *string `json:"path"`
	Msg      string  `json:"msg"`
	Held     bool    `json:"held,omitempty"`   // this job alone is paused, the queue runs
	Locked   string  `json:"locked,omitempty"` // SABnzbd stopped this job halfway by itself, and why ("ENCRYPTED", in its own language)
	Behind   bool    `json:"behind,omitempty"` // SABnzbd is busy with a job placed before it: nothing can arrive for this one
	Action   string  `json:"action,omitempty"` // what SABnzbd says it is doing after the download ("Unpacking 3/12 ... 45%")
}

// Status reads the state of a job.
func (s *SAB) Status(nzo string) (JobStatus, error) {
	q, err := s.get(map[string]string{"mode": "queue"})
	if err != nil {
		return JobStatus{}, err
	}
	queue := sub(q, "queue")
	ahead := false
	for _, sl := range slots(queue) {
		if str(sl["nzo_id"]) == nzo {
			st := strings.ToLower(str(sl["status"]))
			state := "queued"
			// SABnzbd calls every job of its queue "downloading", also the ones that wait for those before them
			behind := st == "downloading" && (str(queue["status"]) == "Paused" || ahead && toFloat(queue["kbpersec"]) > 0)
			if st == "downloading" && !(behind && toFloat(sl["mbleft"]) >= toFloat(sl["mb"])) {
				state = "downloading"
			}
			// SABnzbd has not got the NZB yet: it is still fetching it from the link (and waits when the site says "later")
			if st == "fetching" || st == "grabbing" || (toFloat(sl["mb"]) == 0 && toFloat(sl["percentage"]) == 0 && st != "paused") {
				state = "fetching"
			}
			held, locked := st == "paused" && queue["paused"] == false, ""
			if l, _ := sl["labels"].([]any); held && len(l) > 0 && toFloat(sl["mbleft"]) < toFloat(sl["mb"]) {
				locked = str(l[0])
			}
			return JobStatus{State: state, Progress: toFloat(sl["percentage"]) / 100, Msg: st, Name: str(sl["filename"]),
				Held: held, Locked: locked, Behind: behind}, nil
		}
		ahead = ahead || str(sl["status"]) == "Downloading"
	}
	for _, ask := range []map[string]string{{"mode": "history", "nzo_ids": nzo}, {"mode": "history", "nzo_ids": nzo, "archive": "1"}} { // (an emptied history goes to the archive)
		h, err := s.get(ask)
		if err != nil {
			return JobStatus{}, err
		}
		for _, sl := range slots(sub(h, "history")) {
			if str(sl["nzo_id"]) != nzo {
				continue
			}
			st := strings.ToLower(str(sl["status"]))
			switch st {
			case "completed":
				var p *string
				if v, ok := sl["storage"].(string); ok {
					p = &v
				}
				return JobStatus{State: "completed", Progress: 1, Path: p}, nil
			case "failed":
				msg := str(sl["fail_message"])
				if msg == "" {
					msg = "failed"
				}
				return JobStatus{State: "failed", Progress: 1, Msg: msg}, nil
			}
			return JobStatus{State: "post", Progress: 1, Msg: st, Action: str(sl["action_line"])}, nil
		}
	}
	return JobStatus{State: "gone", Msg: "not found in SABnzbd"}, nil
}

// Downloading says whether SABnzbd is receiving data right now (more than 1 MB per second).
func (s *SAB) Downloading() bool {
	q, err := s.get(map[string]string{"mode": "queue", "limit": "1"})
	if err != nil {
		return false
	}
	queue := sub(q, "queue")
	return str(queue["status"]) == "Downloading" && toFloat(queue["kbpersec"]) > 1024
}

// Pause stops the whole SABnzbd queue (what is already downloaded is kept; the partly downloaded files stay where they are).
func (s *SAB) Pause() error {
	_, err := s.get(map[string]string{"mode": "pause"})
	return err
}

// Resume starts the SABnzbd queue again where it stopped.
func (s *SAB) Resume() error {
	_, err := s.get(map[string]string{"mode": "resume"})
	return err
}

// ResumeJob starts one paused job again.
func (s *SAB) ResumeJob(nzo string) error {
	_, err := s.get(map[string]string{"mode": "queue", "name": "resume", "value": nzo})
	return err
}

// Delete removes a job and its files, whether queued or finished. SABnzbd answers "ok" for an id it does not know, so
// an error is raised only when SABnzbd could not be reached at all.
func (s *SAB) Delete(nzo string) error {
	var errs []error
	for _, mode := range []string{"queue", "history"} {
		if _, err := s.get(map[string]string{"mode": mode, "name": "delete", "value": nzo, "del_files": "1"}); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) == 2 {
		return errs[0]
	}
	return nil
}

// Job is one job of Audiograft's own category.
type Job struct {
	ID    string   `json:"id"`
	Name  string   `json:"name"`
	Where string   `json:"where"`
	Done  *float64 `json:"done"`
	Path  *string  `json:"path"`
	Cat   string   `json:"cat"`
}

// Jobs lists every job of the category: still in the queue, or finished.
func (s *SAB) Jobs(category string) ([]Job, error) {
	l, err := s.AllJobs(category)
	return slices.DeleteFunc(l, func(j Job) bool { return j.Cat != category }), err
}

// Categories are the names of its categories (each may have a folder of its own).
func (s *SAB) Categories() ([]string, error) {
	j, err := s.get(map[string]string{"mode": "get_cats"})
	if err != nil {
		return nil, err
	}
	var out []string
	l, _ := j["categories"].([]any)
	for _, x := range l {
		out = append(out, str(x))
	}
	return out, nil
}

// AllJobs lists every job, whatever its category; the history may be asked for one of them only.
func (s *SAB) AllJobs(only string) ([]Job, error) {
	var out []Job
	q, err := s.get(map[string]string{"mode": "queue"})
	if err != nil {
		return nil, err
	}
	for _, sl := range slots(sub(q, "queue")) {
		out = append(out, Job{ID: str(sl["nzo_id"]), Name: str(sl["filename"]), Where: "queue", Cat: str(sl["cat"])})
	}
	ask := map[string]string{"mode": "history", "limit": "1000"}
	if only != "" {
		ask["category"] = only
	}
	h, err := s.get(ask)
	if err != nil {
		return nil, err
	}
	for _, sl := range slots(sub(h, "history")) {
		j := Job{ID: str(sl["nzo_id"]), Name: str(sl["name"]), Where: "history", Cat: str(sl["category"])}
		st := str(sl["status"]) // while it repairs and unpacks, SABnzbd writes "completed: now"
		if d := toFloat(sl["completed"]); d != 0 && (st == "Completed" || st == "Failed") {
			j.Done = &d
		}
		if v, ok := sl["storage"].(string); ok {
			j.Path = &v
		}
		out = append(out, j)
	}
	return out, nil
}

// Folders are SABnzbd's own download and finished folders as it sees them.
func (s *SAB) Folders() (string, string, error) {
	j, err := s.get(map[string]string{"mode": "get_config", "section": "misc"})
	if err != nil {
		return "", "", err
	}
	m := sub(sub(j, "config"), "misc")
	return str(m["download_dir"]), str(m["complete_dir"]), nil
}

// FreeGB is the smallest free space (GB) of SABnzbd's folders, or nil, without what its queue still has to write.
func (s *SAB) FreeGB() (*float64, error) {
	j, err := s.get(map[string]string{"mode": "queue"})
	if err != nil {
		return nil, err
	}
	q := sub(j, "queue")
	left := 0.0 // MB
	for _, sl := range slots(q) {
		left += toFloat(sl["mbleft"])
	}
	left = max(left, toFloat(q["mbleft"])) / 1024
	free := freeOf(q)
	if free != nil {
		*free -= left
	}
	return free, nil
}

// freeOf is the smallest free space (GB) written in an answer about the queue.
func freeOf(q map[string]any) *float64 {
	var best *float64
	for _, k := range []string{"diskspace1", "diskspace2"} {
		var f float64
		switch x := q[k].(type) {
		case float64:
			f = x
		case string:
			v, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
			if err != nil {
				continue
			}
			f = v
		default:
			continue
		}
		if best == nil || f < *best {
			best = &f
		}
	}
	return best
}

var reFull = regexp.MustCompile(`(?i)disk is full|no space left|write error|espace disque insuffisant`)

// Full says whether a job failed because SABnzbd has no room left on one of its drives: unpacking says so, moving the
// finished film says nothing.
func (s *SAB) Full(failure string) (free float64, full bool) {
	j, err := s.get(map[string]string{"mode": "queue", "limit": "1"})
	if err != nil {
		return 0, false
	}
	if f := freeOf(sub(j, "queue")); f != nil {
		return *f, *f < 2 || reFull.MatchString(failure)
	}
	return 0, false
}

// FetchProblem returns the latest SABnzbd warning that talks about a job (why its NZB could not be fetched), or "".
func (s *SAB) FetchProblem(name string) string {
	j, err := s.get(map[string]string{"mode": "warnings"})
	if err != nil || name == "" {
		return ""
	}
	key := strings.ToLower(trunc(name, 25))
	list, _ := j["warnings"].([]any)
	for i := len(list) - 1; i >= 0; i-- {
		txt := ""
		switch v := list[i].(type) {
		case string:
			txt = v
		case map[string]any:
			txt = str(v["text"])
		}
		if strings.Contains(strings.ToLower(txt), key) || strings.Contains(strings.ToLower(txt), "retry") {
			return trunc(txt, 200)
		}
	}
	return ""
}
