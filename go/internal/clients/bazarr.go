package clients

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ErrBazarr is wrapped by everything this client reports.
var ErrBazarr = errors.New("Bazarr")

// Bazarr talks to Bazarr, the program of the subtitles.
type Bazarr struct{ Base, Key string }

// NewBazarr builds one.
func NewBazarr(u, key string) *Bazarr { return &Bazarr{strings.TrimRight(u, "/"), key} }

// Do is any request: q goes in the address, form in the body. The answer is read into out.
func (b *Bazarr) Do(method, path string, q, form url.Values, timeout time.Duration, out any) error {
	u := b.Base + "/api/" + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	var rd io.Reader
	if form != nil {
		rd = strings.NewReader(form.Encode())
	}
	r, err := http.NewRequest(method, u, rd)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrBazarr, err)
	}
	r.Header.Set("X-API-KEY", b.Key)
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if timeout == 0 {
		timeout = 60 * time.Second
	}
	c := *shared(b.Base)
	c.Timeout = timeout
	resp, err := c.Do(r)
	if err != nil {
		return away(fmt.Errorf("%w: %v", ErrBazarr, err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		err := fmt.Errorf("%w: %d %s", ErrBazarr, resp.StatusCode, http.StatusText(resp.StatusCode))
		if awayStatus(resp.StatusCode) {
			err = away(err)
		}
		return err
	}
	if out == nil || len(body) == 0 {
		return nil
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("%w: the answer is not the one expected", ErrBazarr)
	}
	return nil
}

// Version is the version (the key is checked).
func (b *Bazarr) Version() (string, error) {
	var j struct {
		Data struct {
			Version string `json:"bazarr_version"`
		} `json:"data"`
	}
	err := b.Do("GET", "system/status", nil, nil, 20*time.Second, &j)
	if err == nil && j.Data.Version == "" {
		err = fmt.Errorf("%w: the answer is not the one expected", ErrBazarr)
	}
	return j.Data.Version, err
}
