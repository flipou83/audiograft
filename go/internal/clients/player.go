package clients

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

// ErrPlayer is wrapped by everything this client reports.
var ErrPlayer = errors.New("the media player")

// Player asks Jellyfin, Emby or Plex what is being watched. Nothing is changed there.
type Player struct{ Base, Key string }

// NewPlayer builds one.
func NewPlayer(u, key string) *Player { return &Player{strings.TrimRight(u, "/"), key} }

func (p *Player) get(what string, out any) error {
	r, err := http.NewRequest("GET", p.Base+what, nil)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrPlayer, err)
	}
	r.Header.Set("Accept", "application/json")
	r.Header.Set("Authorization", `MediaBrowser Client="Audiograft", Device="Audiograft", DeviceId="audiograft", Version="1", Token="`+strings.ReplaceAll(p.Key, `"`, "")+`"`)
	r.Header.Set("X-Emby-Token", p.Key)
	r.Header.Set("X-Plex-Token", p.Key)
	return ask(r, p.Base, ErrPlayer, out)
}

// ask sends a request and reads its JSON.
func ask(r *http.Request, base string, kind error, out any) error {
	c := *shared(base)
	c.Timeout = 20 * time.Second
	resp, err := c.Do(r)
	if err != nil {
		return away(fmt.Errorf("%w: %v", kind, err))
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if resp.StatusCode >= 400 {
		err := fmt.Errorf("%w: %d %s", kind, resp.StatusCode, http.StatusText(resp.StatusCode))
		if awayStatus(resp.StatusCode) {
			err = away(err)
		}
		return err
	}
	if out == nil {
		return nil
	}
	if json.Unmarshal(b, out) != nil {
		return fmt.Errorf("%w: the answer is not the one expected", kind)
	}
	return nil
}

// Version gives the name and the version (the key is checked).
func (p *Player) Version() (string, error) {
	var j struct{ ProductName, Version string }
	err := p.get("/System/Info", &j)
	if err == nil && j.Version != "" {
		return strings.TrimSpace(or(strings.TrimSuffix(j.ProductName, " Server"), "Emby") + " " + j.Version), nil
	}
	var x struct {
		MediaContainer struct{ Version string }
	}
	if e := p.get("/", &x); e == nil && x.MediaContainer.Version != "" {
		return "Plex " + x.MediaContainer.Version, nil
	}
	if err == nil {
		err = fmt.Errorf("%w: the answer is not the one expected", ErrPlayer)
	}
	return "", err
}

// PlayerKind is the program behind the answer of Version.
func PlayerKind(version string) string {
	for _, k := range []string{"Plex", "Jellyfin"} {
		if strings.HasPrefix(version, k) {
			return strings.ToLower(k)
		}
	}
	return "emby"
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

type plexItem struct {
	RatingKey, Title, GrandparentTitle string
	Year, ParentIndex, Index           int
	Media                              []struct{ Part []struct{ File string } }
}

type plexList struct {
	MediaContainer *struct{ Metadata []plexItem }
}

func (m plexItem) files() (out []string) {
	for _, y := range m.Media {
		for _, z := range y.Part {
			if z.File != "" {
				out = append(out, base(z.File))
			}
		}
	}
	return out
}

// Playing are the names of the files being watched, and the titles when the player does not say the file.
func (p *Player) Playing() (files, titles []string, err error) {
	var l []struct {
		NowPlayingItem *struct {
			Path, Name, SeriesName string
			ProductionYear         int
			ParentIndexNumber      int
			IndexNumber            int
			MediaSources           []struct{ Path string }
		}
	}
	if err = p.get("/Sessions", &l); err != nil {
		var x plexList
		if e := p.get("/status/sessions", &x); e != nil || x.MediaContainer == nil {
			return nil, nil, err
		}
		for _, m := range x.MediaContainer.Metadata {
			found := m.files()
			if len(found) == 0 { // converted on the way (a phone away from home): the session does not say the file, the library does
				var y plexList
				if p.get("/library/metadata/"+url.PathEscape(m.RatingKey), &y) == nil && y.MediaContainer != nil {
					for _, z := range y.MediaContainer.Metadata {
						found = append(found, z.files()...)
					}
				}
			}
			files = append(files, found...)
			switch {
			case len(found) > 0:
			case m.GrandparentTitle != "":
				titles = append(titles, fmt.Sprintf("%s S%02dE%02d", m.GrandparentTitle, m.ParentIndex, m.Index))
			case m.Title != "":
				titles = append(titles, fmt.Sprintf("%s (%d)", m.Title, m.Year))
			}
		}
		return files, titles, nil
	}
	for _, s := range l {
		i := s.NowPlayingItem
		if i == nil {
			continue
		}
		if i.Path != "" {
			files = append(files, base(i.Path))
		}
		for _, m := range i.MediaSources {
			files = append(files, base(m.Path))
		}
		if i.SeriesName != "" {
			titles = append(titles, fmt.Sprintf("%s S%02dE%02d", i.SeriesName, i.ParentIndexNumber, i.IndexNumber))
		} else if i.Name != "" {
			titles = append(titles, fmt.Sprintf("%s (%d)", i.Name, i.ProductionYear))
		}
	}
	return files, titles, nil
}

func base(p string) string { return path.Base(strings.ReplaceAll(p, `\`, "/")) }

// ErrSeerr is wrapped by everything this client reports.
var ErrSeerr = errors.New("Seerr")

// Seerr reads the problems people report in Jellyseerr, Overseerr or Seerr.
type Seerr struct{ Base, Key string }

// NewSeerr builds one.
func NewSeerr(u, key string) *Seerr { return &Seerr{strings.TrimRight(u, "/"), key} }

func (s *Seerr) do(method, what string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = strings.NewReader(string(b))
	}
	r, err := http.NewRequest(method, s.Base+"/api/v1/"+what, rd)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrSeerr, err)
	}
	r.Header.Set("X-Api-Key", s.Key)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	return ask(r, s.Base, ErrSeerr, out)
}

// Issue is a problem reported.
type Issue struct {
	ID      int `json:"id"`
	Type    int `json:"issueType"` // 1 picture, 2 sound, 3 subtitles, 4 something else
	Season  int `json:"problemSeason"`
	Episode int `json:"problemEpisode"`
	Media   struct {
		Kind string `json:"mediaType"`         // movie | tv
		ID   int    `json:"externalServiceId"` // its number in the Radarr/Sonarr that Seerr knows
		ID4K int    `json:"externalServiceId4k"`
		Tmdb int    `json:"tmdbId"`
		Tvdb int    `json:"tvdbId"`
	} `json:"media"`
}

// Version gives its version (the key is checked).
func (s *Seerr) Version() (string, error) {
	var j struct {
		Version string `json:"version"`
	}
	if err := s.do("GET", "status", nil, &j); err != nil {
		return "", err
	}
	_, err := s.Issues() // (the version is given to anybody)
	return j.Version, err
}

// Issues are the problems still open.
func (s *Seerr) Issues() ([]Issue, error) {
	var j struct {
		Results []Issue `json:"results"`
	}
	err := s.do("GET", "issue?"+url.Values{"take": {"100"}, "skip": {"0"}, "filter": {"open"}, "sort": {"added"}}.Encode(), nil, &j)
	return j.Results, err
}

// Say adds a comment to a problem.
func (s *Seerr) Say(id int, text string) error {
	return s.do("POST", fmt.Sprintf("issue/%d/comment", id), map[string]string{"message": text}, nil)
}

// Resolve closes a problem.
func (s *Seerr) Resolve(id int) error {
	return s.do("POST", fmt.Sprintf("issue/%d/resolved", id), nil, nil)
}
