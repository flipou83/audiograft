package clients

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Direct is an indexer asked without Prowlarr: Newznab (Usenet) and Torznab (torrents) speak the same language.
type Direct struct {
	ID    int // negative: Prowlarr's own numbers are positive
	Name  string
	URL   string
	Key   string
	Proto string // usenet, torrent
}

// ErrDirect is anything that went wrong with one of them.
var ErrDirect = errors.New("indexer")

type nzFeed struct {
	XMLName xml.Name
	Code    string `xml:"code,attr"`
	Why     string `xml:"description,attr"`
	Items   []struct {
		Title string `xml:"title"`
		GUID  string `xml:"guid"`
		Link  string `xml:"link"`
		Date  string `xml:"pubDate"`
		Encl  struct {
			URL    string `xml:"url,attr"`
			Length string `xml:"length,attr"`
		} `xml:"enclosure"`
		Attr []struct {
			Name  string `xml:"name,attr"`
			Value string `xml:"value,attr"`
		} `xml:"attr"`
	} `xml:"channel>item"`
}

func (d *Direct) endpoint() string {
	u := strings.TrimRight(strings.TrimSpace(d.URL), "/")
	if u != "" && !strings.Contains(u, "://") {
		u = "https://" + u
	}
	if p, err := url.Parse(u); err == nil && !strings.HasSuffix(p.Path, "/api") {
		u += "/api"
	}
	return u
}

func (d *Direct) ask(q url.Values, timeout time.Duration) (*nzFeed, error) {
	if d.Key != "" {
		q.Set("apikey", d.Key)
	}
	c := *shared(d.endpoint())
	c.Timeout = timeout
	resp, err := c.Get(d.endpoint() + "?" + q.Encode())
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // the full address holds the key: only the cause is kept
		}
		return nil, fmt.Errorf("%w: %v", ErrDirect, Redact(err.Error()))
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("%w: %d %s", ErrDirect, resp.StatusCode, http.StatusText(resp.StatusCode))
	}
	var f nzFeed
	x := xml.NewDecoder(io.LimitReader(resp.Body, 32<<20))
	x.Strict = false
	x.CharsetReader = func(_ string, in io.Reader) (io.Reader, error) { return in, nil }
	if err := x.Decode(&f); err != nil {
		return nil, fmt.Errorf("%w: the answer is not the one of an indexer", ErrDirect)
	}
	if strings.EqualFold(f.XMLName.Local, "error") {
		return nil, fmt.Errorf("%w: %s", ErrDirect, trunc(f.Why, 120))
	}
	return &f, nil
}

// Test asks for one result: the address and the key are then both known to be right.
func (d *Direct) Test() (string, error) {
	r, err := d.SearchOne(d.ID, "2024", false, 5, 20*time.Second)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%d results", len(r)), nil
}

var reIdent = regexp.MustCompile(`\{(ImdbId|TmdbId|TvdbId|Season|Episode):([^}]+)\}`)

// SearchOne asks it. A search written for Prowlarr by identifier ("{ImdbId:tt0133093}") becomes the one of the indexer.
func (d *Direct) SearchOne(_ int, query string, tv bool, limit int, timeout time.Duration) ([]Release, error) {
	cat := MovieCats
	if tv {
		cat = TVCats
	}
	q := url.Values{"t": {"search"}, "cat": {strconv.Itoa(cat)}, "limit": {strconv.Itoa(limit)}, "extended": {"1"}}
	ids := reIdent.FindAllStringSubmatch(query, -1)
	if query == "" {
		q.Set("cat", fmt.Sprintf("%d,%d", MovieCats, TVCats)) // the latest ones: films and series in one request
	}
	for _, m := range ids {
		v := strings.TrimSpace(m[2])
		switch m[1] {
		case "ImdbId":
			q.Set("imdbid", strings.TrimPrefix(v, "tt"))
		case "TmdbId":
			q.Set("tmdbid", v)
		case "TvdbId":
			q.Set("tvdbid", v)
		case "Season":
			q.Set("season", v)
		case "Episode":
			q.Set("ep", v)
		}
	}
	if len(ids) > 0 {
		q.Set("t", "movie")
		if tv {
			q.Set("t", "tvsearch")
		}
	}
	if rest := strings.TrimSpace(reIdent.ReplaceAllString(query, " ")); rest != "" {
		q.Set("q", rest)
	}
	f, err := d.ask(q, timeout)
	if err != nil {
		return nil, err
	}
	id, out := d.ID, make([]Release, 0, len(f.Items))
	for _, i := range f.Items {
		r := Release{GUID: i.GUID, Title: strings.TrimSpace(i.Title), Protocol: d.Proto, IndexerID: &id, Indexer: d.Name, DownloadURL: i.Encl.URL, PublishDate: i.Date}
		if r.DownloadURL == "" {
			r.DownloadURL = i.Link
		}
		r.Size, _ = strconv.ParseInt(i.Encl.Length, 10, 64)
		hash := ""
		for _, a := range i.Attr {
			switch strings.ToLower(a.Name) {
			case "size":
				if n, _ := strconv.ParseInt(a.Value, 10, 64); n > 0 {
					r.Size = n
				}
			case "seeders":
				if n, err := strconv.Atoi(a.Value); err == nil {
					r.Seeders = &n
				}
			case "magneturl":
				r.MagnetURL = a.Value
			case "infohash":
				hash = a.Value
			}
		}
		if strings.HasPrefix(r.DownloadURL, "magnet:") {
			r.MagnetURL, r.DownloadURL = r.DownloadURL, ""
		}
		if r.GUID == "" {
			r.GUID = r.DownloadURL
		}
		r.GUID = d.Name + ":" + r.GUID // two indexers may number their versions the same way
		if r.Title == "" || (r.DownloadURL == "" && r.MagnetURL == "") {
			continue
		}
		r.Raw = []byte(fmt.Sprintf(`{"infoHash":%q}`, hash))
		out = append(out, r)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// Indexers are all those that can be asked: the ones of Prowlarr (nil = not used), and the direct ones.
type Indexers struct {
	P    *Prowlarr
	Own  []*Direct
	Skip map[string]bool // left out by their owner, by name
}

// List is the ones to ask. When everything was left out, nothing is.
func (x *Indexers) List() ([]Indexer, error) {
	var all []Indexer
	if x.P != nil {
		l, err := x.P.Indexers()
		if err != nil {
			return nil, err
		}
		all = l
	}
	for _, d := range x.Own {
		all = append(all, Indexer{ID: d.ID, Name: d.Name, Movies: true, TV: true, Proto: d.Proto, Local: AtHome(d.endpoint())})
	}
	var out []Indexer
	for _, i := range all {
		if !x.Skip[i.Name] {
			out = append(out, i)
		}
	}
	if len(out) == 0 {
		return all, nil
	}
	return out, nil
}

// Latest is what one of them has just announced.
func (x *Indexers) Latest(id, limit int, timeout time.Duration) ([]Release, error) {
	if id < 0 || x.P == nil {
		return x.Ask(id, "", false, limit, timeout)
	}
	return x.P.Latest(id, limit, timeout)
}

// Ask asks one of them.
func (x *Indexers) Ask(id int, query string, tv bool, limit int, timeout time.Duration) ([]Release, error) {
	for _, d := range x.Own {
		if d.ID == id {
			return d.SearchOne(id, query, tv, limit, timeout)
		}
	}
	if x.P == nil {
		return nil, fmt.Errorf("%w: unknown", ErrDirect)
	}
	return x.P.SearchOne(id, query, tv, limit, timeout)
}
