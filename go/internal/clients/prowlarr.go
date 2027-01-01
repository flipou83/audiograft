package clients

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ErrProwlarr means Prowlarr could not be reached or answered with an error.
var ErrProwlarr = errors.New("Prowlarr")

const (
	MovieCats = 2000
	TVCats    = 5000
)

// Prowlarr is a client: search all indexers, list indexers and download clients, grab a release.
type Prowlarr struct {
	Base, Key string
	Timeout   time.Duration
}

// NewProwlarr trims the address like the Python version.
func NewProwlarr(u, key string) *Prowlarr {
	return &Prowlarr{Base: strings.TrimRight(u, "/"), Key: key, Timeout: 60 * time.Second}
}

func (p *Prowlarr) req(method, path string, q url.Values, body any, timeout time.Duration) (json.RawMessage, error) {
	if timeout == 0 {
		timeout = p.Timeout
	}
	u := p.Base + "/api/v1/" + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	r, err := http.NewRequest(method, u, rd)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProwlarr, err)
	}
	r.Header.Set("X-Api-Key", p.Key)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	c := *shared(p.Base)
	c.Timeout = timeout
	resp, err := c.Do(r)
	if err != nil {
		err = fmt.Errorf("%w: %v", ErrProwlarr, err)
		if path != "search" || method != "GET" { // a search can be slow because of one indexer: that is not Prowlarr being away
			err = away(err)
		}
		return nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		err := fmt.Errorf("%w: %d %s for url: %s", ErrProwlarr, resp.StatusCode, http.StatusText(resp.StatusCode), u)
		var said []struct {
			Message string `json:"errorMessage"`
		}
		if json.Unmarshal(b, &said) == nil && len(said) > 0 && said[0].Message != "" { // what is wrong with an indexer
			err = fmt.Errorf("%w: %s", ErrProwlarr, said[0].Message)
		}
		var one struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(b, &one) == nil && one.Message != "" { // "Search failed due to all selected indexers being unavailable"
			err = fmt.Errorf("%w: %d %s", ErrProwlarr, resp.StatusCode, one.Message)
		}
		if awayStatus(resp.StatusCode) {
			err = away(err)
		}
		return nil, err
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return nil, nil
	}
	if !json.Valid(b) {
		return nil, fmt.Errorf("%w: the answer is not JSON", ErrProwlarr)
	}
	return b, nil
}

// Status is the application name and version (connection test).
func (p *Prowlarr) Status() (string, error) {
	b, err := p.req("GET", "system/status", nil, nil, 0)
	if err != nil {
		return "", err
	}
	var s struct{ AppName, Version string }
	_ = json.Unmarshal(b, &s)
	if s.AppName == "" {
		s.AppName = "Prowlarr"
	}
	return s.AppName + " " + s.Version, nil
}

// Release is one search result (the fields Audiograft uses; everything else is kept in Raw).
type Release struct {
	GUID        string          `json:"guid"`
	Title       string          `json:"title"`
	Size        int64           `json:"size"`
	Protocol    string          `json:"protocol"`
	Seeders     *int            `json:"seeders"`
	IndexerID   *int            `json:"indexerId"`
	Indexer     string          `json:"indexer"`
	DownloadURL string          `json:"downloadUrl"`
	MagnetURL   string          `json:"magnetUrl"`
	PublishDate string          `json:"publishDate"`
	Raw         json.RawMessage `json:"-"`
}

func (p *Prowlarr) search(id int, query string, tv bool, limit int, timeout time.Duration) ([]Release, error) {
	cat := MovieCats
	if tv {
		cat = TVCats
	}
	kind := "search"
	if strings.Contains(query, "{ImdbId:") || strings.Contains(query, "{TmdbId:") || strings.Contains(query, "{TvdbId:") {
		kind = "movie" // a search by identifier: Prowlarr wants the search type that matches
		if tv {
			kind = "tvsearch"
		}
	}
	q := url.Values{"query": {query}, "type": {kind}, "indexerIds": {strconv.Itoa(id)}, "categories": {strconv.Itoa(cat)}, "limit": {strconv.Itoa(limit)}}
	return p.fetch(q, timeout)
}

func (p *Prowlarr) fetch(q url.Values, timeout time.Duration) ([]Release, error) {
	b, err := p.req("GET", "search", q, nil, timeout)
	if err != nil || b == nil {
		return nil, err
	}
	var raws []json.RawMessage
	if err := json.Unmarshal(b, &raws); err != nil {
		return nil, fmt.Errorf("%w: unexpected search answer", ErrProwlarr)
	}
	out := make([]Release, 0, len(raws))
	for _, r := range raws {
		var rel Release
		if json.Unmarshal(r, &rel) == nil {
			rel.Raw = r
			out = append(out, rel)
		}
	}
	return out, nil
}

// Search asks all indexers at once.
func (p *Prowlarr) Search(query string, tv bool, limit int) ([]Release, error) {
	return p.search(-1, query, tv, limit, 100*time.Second)
}

// SearchOne asks one indexer (so one slow indexer never blocks the others).
func (p *Prowlarr) SearchOne(indexerID int, query string, tv bool, limit int, timeout time.Duration) ([]Release, error) {
	return p.search(indexerID, query, tv, limit, timeout)
}

// Raw is any other request (the care of the indexers): the answer is read into out.
func (p *Prowlarr) Raw(method, path string, q url.Values, body any, timeout time.Duration, out any) error {
	b, err := p.req(method, path, q, body, timeout)
	if err != nil || out == nil || len(b) == 0 {
		return err
	}
	return json.Unmarshal(b, out)
}

// Latest is what an indexer has just announced (its RSS), films and series together, in one single request.
func (p *Prowlarr) Latest(indexerID, limit int, timeout time.Duration) ([]Release, error) {
	return p.fetch(url.Values{"query": {""}, "type": {"search"}, "indexerIds": {strconv.Itoa(indexerID)}, "categories": {strconv.Itoa(MovieCats), strconv.Itoa(TVCats)}, "limit": {strconv.Itoa(limit)}}, timeout)
}

// NoRSS are the indexers whose owner does not want them read all the time (their profile in Prowlarr has RSS off:
// usually those with a small limit per day), and those that have none.
func (p *Prowlarr) NoRSS() (map[int]bool, error) {
	b, err := p.req("GET", "appprofile", nil, nil, 0)
	if err != nil {
		return nil, err
	}
	var profs []struct {
		ID  int   `json:"id"`
		RSS *bool `json:"enableRss"`
	}
	if err := json.Unmarshal(b, &profs); err != nil {
		return nil, fmt.Errorf("%w: unexpected profile answer", ErrProwlarr)
	}
	off := map[int]bool{}
	for _, x := range profs {
		if x.RSS != nil && !*x.RSS {
			off[x.ID] = true
		}
	}
	if b, err = p.req("GET", "indexer", nil, nil, 0); err != nil {
		return nil, err
	}
	var l []struct {
		ID      int   `json:"id"`
		Profile int   `json:"appProfileId"`
		RSS     *bool `json:"supportsRss"`
	}
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, fmt.Errorf("%w: unexpected indexer answer", ErrProwlarr)
	}
	out := map[int]bool{}
	for _, i := range l {
		if off[i.Profile] || (i.RSS != nil && !*i.RSS) {
			out[i.ID] = true
		}
	}
	return out, nil
}

// Indexer is an enabled indexer.
type Indexer struct {
	ID     int    `json:"id"`
	Name   string `json:"name"`
	Movies bool   `json:"movies"` // it says it has films (true when it does not say what it has)
	TV     bool   `json:"tv"`
	Proto  string `json:"protocol"` // usenet, torrent ("" = not said)
	Local  bool   `json:"local"`    // it runs at home (bitmagnet, Spottarr...): quick, and without any limit
}

// AtHome says whether an address is one of the local network.
func AtHome(addr string) bool {
	u, err := url.Parse(strings.TrimSpace(addr))
	if err != nil || u.Hostname() == "" {
		return false
	}
	h := strings.ToLower(u.Hostname())
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast()
	}
	if !strings.Contains(h, ".") { // the name of a container
		return true
	}
	for _, end := range []string{".local", ".lan", ".home", ".internal", ".home.arpa", ".localhost"} {
		if strings.HasSuffix(h, end) {
			return true
		}
	}
	return false
}

// DisabledTill lists the indexers Prowlarr has put aside itself (an indexer that asked to wait, or that fails) and until
// when: its own accounting of the limits. Indexer id -> time it is available again.
func (p *Prowlarr) DisabledTill() (map[int]time.Time, error) {
	b, err := p.req("GET", "indexerstatus", nil, nil, 0)
	if err != nil || b == nil {
		return nil, err
	}
	var l []struct {
		IndexerID    int     `json:"indexerId"`
		DisabledTill *string `json:"disabledTill"`
	}
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, fmt.Errorf("%w: unexpected indexer status answer", ErrProwlarr)
	}
	out := map[int]time.Time{}
	for _, x := range l {
		if x.DisabledTill == nil {
			continue
		}
		if t, err := time.Parse(time.RFC3339, *x.DisabledTill); err == nil && t.After(time.Now()) {
			out[x.IndexerID] = t
		}
	}
	return out, nil
}

// Indexers are the enabled indexers.
func (p *Prowlarr) Indexers() ([]Indexer, error) {
	b, err := p.req("GET", "indexer", nil, nil, 0)
	if err != nil || b == nil {
		return nil, err
	}
	var l []struct {
		ID     int     `json:"id"`
		Name   *string `json:"name"`
		Enable *bool   `json:"enable"`
		Proto  string  `json:"protocol"`
		Fields []struct {
			Name  string `json:"name"`
			Value any    `json:"value"`
		} `json:"fields"`
		Caps struct {
			Categories []struct {
				ID int `json:"id"`
			} `json:"categories"`
		} `json:"capabilities"`
	}
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, fmt.Errorf("%w: unexpected indexer answer", ErrProwlarr)
	}
	var out []Indexer
	for _, i := range l {
		if i.Enable != nil && !*i.Enable {
			continue
		}
		n := strconv.Itoa(i.ID)
		if i.Name != nil {
			n = *i.Name
		}
		home := false
		for _, fd := range i.Fields {
			if v, ok := fd.Value.(string); ok && strings.EqualFold(fd.Name, "baseUrl") && AtHome(v) {
				home = true
			}
		}
		x := Indexer{Proto: strings.ToLower(i.Proto), Local: home, ID: i.ID, Name: n, Movies: len(i.Caps.Categories) == 0, TV: len(i.Caps.Categories) == 0}
		for _, k := range i.Caps.Categories {
			x.Movies = x.Movies || k.ID/1000 == 2 || k.ID >= 100000 // (its own categories: unknown, so it is asked)
			x.TV = x.TV || k.ID/1000 == 5 || k.ID >= 100000
		}
		out = append(out, x)
	}
	return out, nil
}

// ErrForgotten: Prowlarr keeps the releases of a search for half an hour only.
var ErrForgotten = errors.New("Prowlarr no longer knows this release")

// Grab asks Prowlarr to send this release to ITS download client.
func (p *Prowlarr) Grab(rel Release) error {
	if rel.GUID == "" || rel.IndexerID == nil {
		return fmt.Errorf("%w: release has no guid/indexerId", ErrProwlarr)
	}
	_, err := p.req("POST", "search", nil, map[string]any{"guid": rel.GUID, "indexerId": *rel.IndexerID}, 120*time.Second)
	if err != nil && strings.Contains(err.Error(), "404 ") {
		return fmt.Errorf("%w: %w", ErrForgotten, err)
	}
	return err
}

// DownloadClient is a download client as Prowlarr stores it. Hidden secrets are returned as "".
type DownloadClient struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"` // one of TorrentKinds or UsenetKinds | other
	Enabled  bool   `json:"enabled"`
	Host     string `json:"host"`
	Port     any    `json:"port"`
	SSL      bool   `json:"ssl"`
	Base     string `json:"base"`
	Category string `json:"category"`
	Username string `json:"username"`
	Password string `json:"password"`
	APIKey   string `json:"api_key"`
	Priority int    `json:"priority"` // lower = used first by the program it comes from
}

func clean(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		if x == "********" {
			return ""
		}
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		if x {
			return "True"
		}
		return "False"
	}
	return fmt.Sprint(v)
}

func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case float64:
		return x != 0
	}
	return true
}

// DownloadClients lists the download clients Prowlarr knows.
func (p *Prowlarr) DownloadClients() ([]DownloadClient, error) {
	b, err := p.req("GET", "downloadclient", nil, nil, 0)
	if err != nil || b == nil {
		return nil, err
	}
	return ParseDownloadClients(b)
}

// ParseDownloadClients reads the "downloadclient" list of Prowlarr, Radarr or Sonarr (they share the format).
func ParseDownloadClients(b []byte) ([]DownloadClient, error) {
	var l []struct {
		Priority       int    `json:"priority"`
		Name           string `json:"name"`
		Implementation string `json:"implementation"`
		Enable         *bool  `json:"enable"`
		Fields         []struct {
			Name  string `json:"name"`
			Value any    `json:"value"`
		} `json:"fields"`
	}
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, errors.New("unexpected download client answer")
	}
	var out []DownloadClient
	for _, c := range l {
		f := map[string]any{}
		for _, x := range c.Fields {
			f[x.Name] = x.Value
		}
		impl := strings.ToLower(c.Implementation)
		kind := "other"
		for word, k := range map[string]string{"qbit": "qbittorrent", "sab": "sabnzbd", "transmission": "transmission", "deluge": "deluge", "rtorrent": "rtorrent", "nzbget": "nzbget"} {
			if strings.Contains(impl, word) {
				kind = k
			}
		}
		cat := ""
		for _, k := range []string{"category", "movieCategory", "tvCategory"} {
			if truthy(f[k]) {
				cat = clean(f[k])
				break
			}
		}
		host, base := "", ""
		if truthy(f["host"]) {
			host = clean(f["host"])
		}
		if truthy(f["urlBase"]) {
			base = clean(f["urlBase"])
		}
		port := f["port"]
		out = append(out, DownloadClient{Priority: c.Priority, Name: c.Name, Kind: kind, Enabled: c.Enable == nil || *c.Enable, Host: host, Port: port,
			SSL: truthy(f["useSsl"]), Base: base, Category: cat, Username: clean(f["username"]), Password: clean(f["password"]), APIKey: clean(f["apiKey"])})
	}
	return out, nil
}

// ClientURL is the address of a download client as Prowlarr stores it (host, port, base path).
func ClientURL(c DownloadClient) string {
	base := ""
	if c.Base != "" {
		base = "/" + strings.Trim(c.Base, "/")
	}
	port := ""
	if truthy(c.Port) {
		port = ":" + clean(c.Port)
	}
	scheme := "http"
	if c.SSL {
		scheme = "https"
	}
	return scheme + "://" + c.Host + port + base
}
