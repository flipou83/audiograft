// Package arr talks to Radarr and Sonarr (API v3): list files, read scores and profiles, parse release names,
// ask for releases. Only the Go standard library is used.
package arr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/flipou83/audiograft/internal/inflight"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Error means Radarr or Sonarr could not be reached or answered with an error.
type Error struct {
	Msg  string
	Code int // the HTTP status, 0 when there was no answer
	Body []byte
}

func (e *Error) Error() string { return e.Msg }

// notFound says Radarr/Sonarr answered "there is no such thing" (and not that something else went wrong).
func notFound(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == 404
}

// every client shares these connections: one is made for each question, and each would otherwise open its own
var sharedTransport = &http.Transport{MaxIdleConnsPerHost: 8, IdleConnTimeout: 60 * time.Second}

// Client is a Radarr ("radarr") or Sonarr ("sonarr") connection.
type Client struct {
	Kind, Base, Key string
	Timeout         time.Duration
	HTTP            *http.Client
}

// New builds a client. The address is whatever the user typed: "http://192.168.1.20:7878" or with a path prefix.
func New(kind, baseURL, apiKey string) *Client {
	h := &http.Client{Transport: sharedTransport}
	inflight.Wrap(h, strings.ToUpper(kind[:1])+kind[1:])
	return &Client{Kind: kind, Base: strings.TrimRight(strings.TrimSpace(baseURL), "/"), Key: apiKey,
		Timeout: 60 * time.Second, HTTP: h}
}

// Req makes one API call and decodes the JSON answer into out (nil = ignore the body).
func (c *Client) Req(method, path string, params url.Values, body any, timeout time.Duration, out any) error {
	if timeout <= 0 {
		timeout = c.Timeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	u := c.Base + "/api/v3/" + path
	if len(params) > 0 {
		u += "?" + params.Encode()
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return &Error{Msg: fmt.Sprintf("%s: %v", c.Kind, err)}
	}
	req.Header.Set("X-Api-Key", c.Key)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return &Error{Msg: fmt.Sprintf("%s: %v", c.Kind, err)}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return &Error{Msg: fmt.Sprintf("%s: %v", c.Kind, err)}
	}
	if resp.StatusCode >= 400 {
		return &Error{fmt.Sprintf("%s: %d %s for %s", c.Kind, resp.StatusCode, http.StatusText(resp.StatusCode), path), resp.StatusCode, data}
	}
	if out != nil && len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return &Error{Msg: fmt.Sprintf("%s: answer unreadable: %v", c.Kind, err)}
		}
	}
	return nil
}

// Status is the application name and version (the connection test).
func (c *Client) Status() (string, error) {
	var s struct {
		AppName string `json:"appName"`
		Version string `json:"version"`
	}
	if err := c.Req("GET", "system/status", nil, nil, 0, &s); err != nil {
		return "", err
	}
	if s.AppName == "" {
		s.AppName = c.Kind
	}
	return strings.TrimSpace(s.AppName + " " + s.Version), nil
}

// ---------------------------------------------------------------- scoring system

// SpecField is one field of a custom-format rule; Radarr/Sonarr send them as a list of {name, value}.
type SpecField struct {
	Name  string `json:"name"`
	Value any    `json:"value"`
}

// Spec is one rule of a custom format.
type Spec struct {
	Name           string      `json:"name"`
	Implementation string      `json:"implementation"`
	Negate         bool        `json:"negate"`
	Required       bool        `json:"required"`
	Fields         []SpecField `json:"fields"`
}

// CustomFormat is a named set of rules.
type CustomFormat struct {
	ID             int    `json:"id"`
	Name           string `json:"name"`
	Specifications []Spec `json:"specifications"`
}

// FormatItem is the score a profile gives to a custom format.
type FormatItem struct {
	Format int    `json:"format"`
	Name   string `json:"name"`
	Score  int    `json:"score"`
}

// QualityProfile is the part of a profile that matters for scoring.
type QualityProfile struct {
	ID                int          `json:"id"`
	Name              string       `json:"name"`
	MinFormatScore    int          `json:"minFormatScore"`
	CutoffFormatScore int          `json:"cutoffFormatScore"`
	FormatItems       []FormatItem `json:"formatItems"`
}

// CustomFormats reads every custom format with its rules.
func (c *Client) CustomFormats() ([]CustomFormat, error) {
	var out []CustomFormat
	return out, c.Req("GET", "customformat", nil, nil, 120*time.Second, &out)
}

// QualityProfiles reads every quality profile with its custom-format scores.
func (c *Client) QualityProfiles() ([]QualityProfile, error) {
	var out []QualityProfile
	return out, c.Req("GET", "qualityprofile", nil, nil, 60*time.Second, &out)
}

// Languages reads the list of languages (id -> name); older versions have none.
func (c *Client) Languages() (map[string]string, error) {
	var l []struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	}
	if err := c.Req("GET", "language", nil, nil, 0, &l); err != nil {
		return nil, err
	}
	m := map[string]string{}
	for _, x := range l {
		m[fmt.Sprint(x.ID)] = x.Name
	}
	return m, nil
}

// ParseResult is how Radarr/Sonarr read a release name.
type ParseResult struct {
	Score     *int
	Formats   []string
	Languages []string
	// MovieID (Radarr) or SeriesID + EpisodeIDs (Sonarr); zero when the name matched nothing.
	MovieID, SeriesID int
	EpisodeIDs        []int
}

// Parse asks Radarr/Sonarr how they read a release name.
func (c *Client) Parse(title string) (*ParseResult, error) {
	var j struct {
		Score   *int `json:"customFormatScore"`
		Formats []struct {
			Name string `json:"name"`
		} `json:"customFormats"`
		Languages []struct {
			Name string `json:"name"`
		} `json:"languages"`
		Movie *struct {
			ID int `json:"id"`
		} `json:"movie"`
		Series *struct {
			ID int `json:"id"`
		} `json:"series"`
		Episodes []struct {
			ID int `json:"id"`
		} `json:"episodes"`
	}
	if err := c.Req("GET", "parse", url.Values{"title": {title}}, nil, 0, &j); err != nil {
		return nil, err
	}
	r := &ParseResult{Score: j.Score}
	for _, f := range j.Formats {
		r.Formats = append(r.Formats, f.Name)
	}
	for _, l := range j.Languages {
		r.Languages = append(r.Languages, l.Name)
	}
	if j.Movie != nil {
		r.MovieID = j.Movie.ID
	}
	if j.Series != nil {
		r.SeriesID = j.Series.ID
	}
	for _, e := range j.Episodes {
		r.EpisodeIDs = append(r.EpisodeIDs, e.ID)
	}
	return r, nil
}
