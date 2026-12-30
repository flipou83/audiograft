package web

// Watch by Claude: every few hours Audiograft writes its journal (what failed and why, the latest warnings, the queue) to
// a PRIVATE GitHub repository that the owner chose, so that problems can be read and fixed while nobody is at home.
//
// What protects the owner:
//   - nothing is sent unless it was switched on, and nothing is ever sent to a repository that is public;
//   - passwords, API keys and the GitHub key itself are blanked in the text before it leaves;
//   - nothing comes back: the only thing read from the repository is whether a file named STOP exists (sending then
//     pauses, which is how it can be switched off from outside). Nothing in the repository changes a setting or is run.

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/engine"
)

var githubAPI = "https://api.github.com" // replaced in tests

const (
	watchFile  = "journal.txt"
	watchLimit = 300 * 1024 // the newest part is kept when the journal is longer
	kvWatch    = "watch_status"
)

var (
	watchMu   sync.Mutex // one sending at a time
	watchRepo = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
)

type watchStatus struct {
	Sent    float64 `json:"sent"`  // last time the journal left (seconds since 1970)
	Tried   float64 `json:"tried"` // last attempt, good or not
	Message string  `json:"message"`
	OK      bool    `json:"ok"`
}

// repoName accepts "owner/name" or the address of the repository.
func repoName(s string) string {
	s = strings.TrimSpace(s)
	for _, p := range []string{"https://github.com/", "http://github.com/", "github.com/"} {
		s = strings.TrimPrefix(s, p)
	}
	return strings.TrimSuffix(strings.Trim(s, "/"), ".git")
}

// github makes one call. The key only travels in the header and never appears in an error.
func github(token, method, path string, body any) (int, []byte, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, githubAPI+path, rd)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "audiograft")
	resp, err := (&http.Client{Timeout: 40 * time.Second}).Do(req)
	if err != nil {
		return 0, nil, errors.New("GitHub cannot be reached")
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	return resp.StatusCode, b, nil
}

// publish writes the journal in the repository. It returns a sentence for the owner.
func publish(repo, token string, text func() string) (string, error) {
	repo = repoName(repo)
	if !watchRepo.MatchString(repo) || strings.Contains(repo, "..") {
		return "", errors.New("write the repository as owner/name (for example flipou83/audiograft-journal)")
	}
	if token = strings.TrimSpace(token); token == "" {
		return "", errors.New("the GitHub key is missing")
	}
	code, b, err := github(token, "GET", "/repos/"+repo, nil)
	if err != nil {
		return "", err
	}
	switch {
	case code == 401:
		return "", errors.New("GitHub refuses the key (expired or mistyped): make a new one")
	case code == 404 || code == 403:
		return "", errors.New("the key cannot see this repository: give it access to it, with Contents in read and write")
	case code != 200:
		return "", fmt.Errorf("GitHub answered HTTP %d", code)
	}
	var info struct {
		Private bool `json:"private"`
	}
	if json.Unmarshal(b, &info) != nil || !info.Private {
		return "", errors.New("this repository is PUBLIC: nothing was sent. Make it private first")
	}
	switch code, _, err = github(token, "GET", "/repos/"+repo+"/contents/STOP", nil); {
	case err != nil:
		return "", err
	case code == 200:
		return "Paused: a file named STOP is in the repository (delete it to resume)", nil
	case code != 404: // when in doubt whether sending was stopped, do not send
		return "", fmt.Errorf("GitHub answered HTTP %d", code)
	}
	if err := putFile(repo, token, watchFile, text()); err != nil {
		return "", err
	}
	return "Journal sent to " + repo, nil
}

// putFile writes one file of the repository, which was just seen to be private.
func putFile(repo, token, name, text string) error {
	body := map[string]any{"message": "journal " + time.Now().Format("2006-01-02 15:04"),
		"content": base64.StdEncoding.EncodeToString([]byte(text))}
	code, b, err := github(token, "GET", "/repos/"+repo+"/contents/"+name, nil)
	if err != nil {
		return err
	}
	if code == 200 {
		var old struct {
			SHA string `json:"sha"`
		}
		_ = json.Unmarshal(b, &old)
		body["sha"] = old.SHA
	}
	code, _, err = github(token, "PUT", "/repos/"+repo+"/contents/"+name, body)
	if err != nil {
		return err
	}
	if code == 403 || code == 404 {
		return errors.New("the key may read the repository but not write in it: set Contents to read and write")
	}
	if code != 200 && code != 201 {
		return fmt.Errorf("GitHub answered HTTP %d", code)
	}
	return nil
}

// sendInventory sends how the other programs are set, only when something changed since the last time.
func (s *Server) sendInventory(repo, token string) {
	defer func() {
		if r := recover(); r != nil {
			s.Engine.Log("watch", fmt.Sprintf("The settings of the programs could not be listed: %v", r), "warning")
		}
	}()
	cfg := s.Cfg.Get()
	text := s.Engine.InventoryText(func(x string) string { return scrub(x, cfg, token) })
	if len(text) > 2*watchLimit {
		text = text[:2*watchLimit] + "\n[cut]\n"
	}
	text = strings.ToValidUTF8(text, "?")
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
	var was string
	if s.Engine.DB.KVGet("watch_inventory", &was) && was == sum {
		return
	}
	if err := putFile(repoName(repo), token, "settings.txt", text); err == nil {
		s.Engine.DB.KVSet("watch_inventory", sum)
	}
}

var (
	urlLogin = regexp.MustCompile(`(://)[^/\s:@]+:[^/\s@]+@`)
	longKey  = regexp.MustCompile(`\b(ghp_|github_pat_)[A-Za-z0-9_]+`)
)

// scrub blanks everything that opens a door: the passwords and keys of the settings, and anything that looks like one.
func scrub(text string, cfg config.Map, extra ...string) string {
	secrets := append([]string(nil), extra...)
	secrets = append(secrets, config.AllSecrets(cfg)...)
	for _, s := range secrets {
		if s = strings.TrimSpace(s); len(s) >= 4 && s != config.Mask {
			inJSON, _ := json.Marshal(s)
			for _, form := range []string{s, url.QueryEscape(s), url.PathEscape(s), strings.Trim(string(inJSON), `"`)} {
				text = strings.ReplaceAll(text, form, "***")
			}
		}
	}
	text = urlLogin.ReplaceAllString(text, "${1}***@")
	return clients.Redact(longKey.ReplaceAllString(text, "***"))
}

// journalGap: two looks at the machine are needed to say how busy it is.
var journalGap = 3 * time.Second

// journal is the text that is sent, the most useful first (the end is what gets cut when it is too long). since: the last
// time it left; what follows covers everything that happened after.
func (s *Server) journal(since float64, extra ...string) string {
	e := s.Engine
	from := time.Unix(int64(max(since, engine.Now()-3*86400)), 0)
	cfg := s.Cfg.Get()
	clean := func(text string) string { return scrub(text, cfg, extra...) }
	var b strings.Builder
	part := func(text func() string) { // one part that breaks must not take the others, nor the program, with it
		defer func() {
			if r := recover(); r != nil {
				fmt.Fprintf(&b, "[a part of the journal could not be written: %v]\n", r)
			}
		}()
		b.WriteString(text())
	}
	fmt.Fprintf(&b, "AUDIOGRAFT JOURNAL %s\nversion %s (%s)\n\n", time.Now().Format("2006-01-02 15:04 MST"), Release, Version)
	if e.Worker != nil {
		st := e.Worker.Status()
		wait, _ := st["torrent_wait"].([]string)
		fmt.Fprintf(&b, "paused: %v · running: %v · waiting for a torrent: %d · prepared: %v · next: %v\n", st["paused"], st["running"], len(wait), st["ready"], st["next_total"])
	}
	e.Server()
	time.Sleep(journalGap)
	sv := e.Server()
	fmt.Fprintf(&b, "server: cpu %s · disks %s · gpu %s · memory %.1f of %.1f GB · download drive %+v · check %+v · steps %v · blocks %v\n", pctText(sv.CPU), pctText(sv.IOWait), pctText(sv.GPU),
		sv.MemUsed, sv.MemTotal, or(sv.Disk, engine.DiskState{}), sv.Check, sv.Steps, sv.Blocks)
	part(e.TimesText)
	part(func() string { return e.ProgramsText(from, clean) })
	part(func() string { return e.Indexers().Text() })
	part(func() string { return e.DownloadsText(7) })
	part(e.PointsText)
	part(e.NewsText)
	part(e.TidyText)
	part(e.QueueText)
	part(e.SeekText)
	part(e.OrphanText)
	part(e.IndexerCareText)
	part(e.HarmonyText)
	part(e.CompareText)
	part(e.AtlasText)
	part(e.RescueText)
	part(e.LighterText)
	part(e.TruePictureText)
	part(e.SubsText)
	fmt.Fprintf(&b, "BUILT FILES REPLACED BY RADARR/SONARR: %d in 7 days, %d in all\n", e.DB.Undone(engine.Now()-7*86400), e.DB.Undone(0))
	part(func() string { return e.AgainText(7) })
	part(func() string { return e.Diagnose().Text(Version) })
	part(func() string { return e.TroublesText(from, clean) })
	logs := e.DB.Logs("", 0, 3000)
	var bad []engine.LogLine
	for _, l := range logs {
		if l.Level == "warning" || l.Level == "warn" || l.Level == "error" {
			bad = append(bad, l)
		}
	}
	write := func(title string, list []engine.LogLine, n int) {
		fmt.Fprintf(&b, "\n%s:\n", title)
		for _, l := range list[max(0, len(list)-n):] {
			fmt.Fprintf(&b, "%s [%s] %s %.400s\n", time.Unix(int64(l.TS), 0).Format("01-02 15:04:05"), l.Level, l.Key,
				clean(strings.ReplaceAll(l.Msg, "\n", " "))) // before the cut: half a key would not be recognised
		}
	}
	write("LATEST WARNINGS AND ERRORS", bad, 120)
	part(func() string { return "\n" + e.Architect().Text() })
	write("LATEST LINES OF THE LOG", logs, 200)
	out := clean(b.String())
	if len(out) > watchLimit {
		out = out[:watchLimit] + "\n[cut]\n"
	}
	return strings.ToValidUTF8(out, "?")
}

// sendWatch sends the journal once and remembers how it went.
func (s *Server) sendWatch(repo, token string) watchStatus {
	watchMu.Lock()
	defer watchMu.Unlock()
	var st watchStatus
	s.Engine.DB.KVGet(kvWatch, &st)
	st.Tried = engine.Now()
	msg, err := publish(repo, token, func() string { return s.journal(st.Sent, token) })
	st.OK, st.Message = err == nil, msg
	if err != nil {
		st.Message = err.Error()
	} else if strings.HasPrefix(msg, "Journal sent") {
		st.Sent = st.Tried
		s.Engine.MarkTimes()
		s.sendInventory(repo, token)
	}
	s.Engine.DB.KVSet(kvWatch, st)
	return st
}

// watchDue says whether it is time to send again: every N hours, and sooner (one hour) after a failure.
func watchDue(st watchStatus, hours, now float64) bool {
	wait := max(1, hours) * 3600
	if !st.OK {
		wait = min(wait, 3600)
	}
	return now-st.Tried >= wait
}

// StartWatch sends the journal by itself while the setting is on.
func (s *Server) StartWatch() {
	if s.Engine == nil {
		return
	}
	go func() {
		time.Sleep(2 * time.Minute) // let the start-up finish first
		for {
			cfg := s.Cfg.Get()
			if config.Bool(cfg, "surveillance.enabled") {
				var st watchStatus
				s.Engine.DB.KVGet(kvWatch, &st)
				if watchDue(st, config.Float(cfg, "surveillance.every_hours"), engine.Now()) {
					if got := s.sendWatch(config.Str(cfg, "surveillance.repo"), config.Str(cfg, "surveillance.token")); !got.OK {
						s.Engine.Log("watch", "The journal could not be sent: "+got.Message, "warning")
					} else {
						s.Engine.Log("watch", got.Message)
					}
				}
			}
			time.Sleep(5 * time.Minute)
		}
	}()
}

func or[T any](p *T, none T) T {
	if p == nil {
		return none
	}
	return *p
}

func pctText(p *float64) string {
	if p == nil {
		return "?"
	}
	return fmt.Sprintf("%.0f %%", *p)
}
