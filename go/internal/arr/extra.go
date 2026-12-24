package arr

import (
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// IsSameItem is true when Radarr/Sonarr's reading of a release name matches this movie/episode.
func (c *Client) IsSameItem(p *ParseResult, it Item) bool {
	if p == nil {
		return false
	}
	if c.Kind == "radarr" {
		return p.MovieID != 0 && p.MovieID == it.ArrID
	}
	for _, e := range p.EpisodeIDs {
		if e == it.SearchID {
			return true
		}
	}
	return false
}

func num(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int:
		return float64(x)
	case string:
		f, _ := strconv.ParseFloat(x, 64)
		return f
	}
	return 0
}

func isStr(v any) string { s, _ := v.(string); return s }

// ProtocolPolicy reads the Delay Profile that matches the item (by tags, else the default): the protocol Radarr/Sonarr
// prefer and the set they allow.
func (c *Client) ProtocolPolicy(it Item) (string, map[string]bool) {
	all := map[string]bool{"usenet": true, "torrent": true}
	var profiles []map[string]any
	if err := c.Req("GET", "delayprofile", nil, nil, 0, &profiles); err != nil {
		return "usenet", all
	}
	path := "movie/" + strconv.Itoa(it.ArrID)
	if c.Kind != "radarr" {
		path = "series/" + strconv.Itoa(it.SeriesID)
	}
	var obj map[string]any
	if err := c.Req("GET", path, nil, nil, 0, &obj); err != nil {
		return "usenet", all
	}
	sort.SliceStable(profiles, func(i, j int) bool { return num(profiles[i]["order"]) < num(profiles[j]["order"]) })
	tags := map[float64]bool{}
	if l, ok := obj["tags"].([]any); ok {
		for _, t := range l {
			tags[num(t)] = true
		}
	}
	hasTags := func(p map[string]any) []any { l, _ := p["tags"].([]any); return l }
	var chosen map[string]any
	for _, p := range profiles {
		for _, t := range hasTags(p) {
			if tags[num(t)] {
				chosen = p
				break
			}
		}
		if chosen != nil {
			break
		}
	}
	if chosen == nil {
		for _, p := range profiles {
			if len(hasTags(p)) == 0 {
				chosen = p
				break
			}
		}
	}
	if chosen == nil && len(profiles) > 0 {
		chosen = profiles[0]
	}
	if chosen == nil {
		chosen = map[string]any{}
	}
	pref := "usenet"
	if v, ok := chosen["preferredProtocol"]; ok {
		switch x := v.(type) {
		case float64:
			pref = map[float64]string{1: "usenet", 2: "torrent"}[x]
			if pref == "" {
				pref = fmt.Sprint(int(x))
			}
		case string:
			pref = strings.ToLower(x)
		}
	}
	allowed := map[string]bool{}
	for n, k := range map[string]string{"usenet": "enableUsenet", "torrent": "enableTorrent"} {
		if v, ok := chosen[k]; !ok || v == true {
			allowed[n] = true
		}
	}
	if len(allowed) == 0 {
		allowed = all
	}
	return pref, allowed
}

// MinFormatScore is the minimum custom-format score of a quality profile (0 when unreadable).
func (c *Client) MinFormatScore(profileID int) int {
	var p map[string]any
	if c.Req("GET", "qualityprofile/"+strconv.Itoa(profileID), nil, nil, 0, &p) != nil {
		return 0
	}
	return int(num(p["minFormatScore"]))
}

// ProfileFormatScores is {custom format name: score} of a quality profile (0 scores left out).
func (c *Client) ProfileFormatScores(profileID int) (map[string]int, error) {
	var p struct {
		FormatItems []struct {
			Name  string  `json:"name"`
			Score float64 `json:"score"`
		} `json:"formatItems"`
	}
	if err := c.Req("GET", "qualityprofile/"+strconv.Itoa(profileID), nil, nil, 0, &p); err != nil {
		return nil, err
	}
	out := map[string]int{}
	for _, f := range p.FormatItems {
		if f.Score != 0 {
			out[f.Name] = int(f.Score)
		}
	}
	return out, nil
}

// HasFile says whether Radarr/Sonarr still have a file recorded for the item (false once a rescan found it gone).
func (c *Client) HasFile(it Item) (bool, error) {
	if c.Kind == "radarr" {
		var l []any
		err := c.Req("GET", "moviefile", url.Values{"movieId": {strconv.Itoa(it.ArrID)}}, nil, 0, &l)
		return len(l) > 0, err
	}
	var f map[string]any
	err := c.Req("GET", "episodefile/"+strconv.Itoa(it.ArrID), nil, nil, 0, &f)
	if notFound(err) {
		return false, nil
	}
	return len(f) > 0, err
}

// FileScore is Radarr/Sonarr's rating of a file.
type FileScore struct {
	Score        *int
	CutoffNotMet *bool
	Quality      string
	Unreadable   bool
}

// FileScoreOf reads the rating of the item's current file (after a rename Sonarr gives it a new id: look it up by path).
func (c *Client) FileScoreOf(it Item, path string) FileScore {
	var f map[string]any
	switch {
	case c.Kind == "radarr":
		var l []map[string]any
		if c.Req("GET", "moviefile", url.Values{"movieId": {strconv.Itoa(it.ArrID)}}, nil, 0, &l) != nil {
			return FileScore{Unreadable: true}
		}
		if len(l) > 0 {
			f = l[0]
		}
	case path != "":
		var l []map[string]any
		if c.Req("GET", "episodefile", url.Values{"seriesId": {strconv.Itoa(it.SeriesID)}}, nil, 0, &l) != nil {
			return FileScore{Unreadable: true}
		}
		for _, x := range l {
			if isStr(x["path"]) == path {
				f = x
				break
			}
		}
	default:
		if c.Req("GET", "episodefile/"+strconv.Itoa(it.ArrID), nil, nil, 0, &f) != nil {
			return FileScore{Unreadable: true}
		}
	}
	out := FileScore{}
	if v, ok := f["customFormatScore"].(float64); ok {
		n := int(v)
		out.Score = &n
	}
	if v, ok := f["qualityCutoffNotMet"].(bool); ok {
		out.CutoffNotMet = &v
	}
	if q, ok := f["quality"].(map[string]any); ok {
		if q2, ok := q["quality"].(map[string]any); ok {
			out.Quality = isStr(q2["name"])
		}
	}
	return out
}

func (c *Client) tagID(label string) (int, error) {
	var tags []map[string]any
	if err := c.Req("GET", "tag", nil, nil, 0, &tags); err != nil {
		return 0, err
	}
	for _, t := range tags {
		if isStr(t["label"]) == label {
			return int(num(t["id"])), nil
		}
	}
	var r map[string]any
	if err := c.Req("POST", "tag", nil, map[string]any{"label": label}, 0, &r); err != nil {
		return 0, err
	}
	return int(num(r["id"])), nil
}

// Protect stops Radarr/Sonarr from searching/upgrading (and so replacing) this file, and tags it for easy filtering.
func (c *Client) Protect(it Item, tag string) error {
	if c.Kind == "radarr" {
		var m map[string]any
		p := "movie/" + strconv.Itoa(it.ArrID)
		if err := c.Req("GET", p, nil, nil, 0, &m); err != nil {
			return err
		}
		id, err := c.tagID(tag)
		if err != nil {
			return err
		}
		m["monitored"] = false
		have := map[int]bool{id: true}
		if l, ok := m["tags"].([]any); ok {
			for _, t := range l {
				have[int(num(t))] = true
			}
		}
		var ids []int
		for k := range have {
			ids = append(ids, k)
		}
		sort.Ints(ids)
		m["tags"] = ids
		return c.Req("PUT", p, nil, m, 0, nil)
	}
	var eps []map[string]any
	if err := c.Req("GET", "episode", url.Values{"seriesId": {strconv.Itoa(it.SeriesID)}}, nil, 0, &eps); err != nil {
		return err
	}
	n := 0
	for _, e := range eps {
		if int(num(e["episodeFileId"])) != it.ArrID {
			continue
		}
		n++
		e["monitored"] = false
		if err := c.Req("PUT", "episode/"+strconv.Itoa(int(num(e["id"]))), nil, e, 0, nil); err != nil {
			return err
		}
	}
	if n == 0 { // the file has another number since it was renamed
		return errors.New("no episode was changed in Sonarr")
	}
	return nil
}

// ProfileSummary is a quality profile in simple terms.
type ProfileSummary struct {
	Name           string
	Resolutions    []string
	MinKbps        int
	MaxKbps        int
	MinScore       int
	CutoffScore    int
	UpgradeAllowed bool
}

// ProfileSummary reads the allowed resolutions, size limits (kb/s), cutoff and minimum score of a profile.
func (c *Client) ProfileSummary(id int) (*ProfileSummary, error) {
	var prof struct {
		Name           string   `json:"name"`
		MinFormatScore float64  `json:"minFormatScore"`
		CutoffScore    float64  `json:"cutoffFormatScore"`
		UpgradeAllowed *bool    `json:"upgradeAllowed"`
		Items          []qpItem `json:"items"`
	}
	if err := c.Req("GET", "qualityprofile/"+strconv.Itoa(id), nil, nil, 0, &prof); err != nil {
		return nil, err
	}
	var defsL []struct {
		Quality struct {
			ID int `json:"id"`
		} `json:"quality"`
		MinSize float64 `json:"minSize"`
		MaxSize float64 `json:"maxSize"`
	}
	if err := c.Req("GET", "qualitydefinition", nil, nil, 0, &defsL); err != nil {
		return nil, err
	}
	type def struct{ min, max float64 }
	defs := map[int]def{}
	for _, d := range defsL {
		defs[d.Quality.ID] = def{d.MinSize, d.MaxSize}
	}
	var allowed []qpQuality
	var walk func(items []qpItem, inherited bool)
	walk = func(items []qpItem, inherited bool) {
		for _, it := range items {
			ok := inherited || it.Allowed
			if len(it.Items) > 0 {
				walk(it.Items, ok)
			} else if ok && it.Quality != nil {
				allowed = append(allowed, *it.Quality)
			}
		}
	}
	walk(prof.Items, false)
	resSet := map[int]bool{}
	for _, q := range allowed {
		if q.Resolution != 0 {
			resSet[q.Resolution] = true
		}
	}
	var res []int
	for r := range resSet {
		res = append(res, r)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(res)))
	var resolutions []string
	seen := map[string]bool{}
	for _, r := range res {
		n := "sd"
		switch {
		case r >= 1900:
			n = "2160p"
		case r >= 1000:
			n = "1080p"
		case r >= 700:
			n = "720p"
		}
		if !seen[n] {
			seen[n] = true
			resolutions = append(resolutions, n)
		}
	}
	var mins, maxs []float64
	for _, q := range allowed {
		if d, ok := defs[q.ID]; ok {
			mins = append(mins, d.min)
			maxs = append(maxs, d.max)
		}
	}
	kbps := func(mbPerMin float64) int { return int(mbPerMin * 8 * 1048576 / 60 / 1000) }
	out := &ProfileSummary{Name: prof.Name, Resolutions: resolutions, MinScore: int(prof.MinFormatScore),
		CutoffScore: int(prof.CutoffScore), UpgradeAllowed: prof.UpgradeAllowed == nil || *prof.UpgradeAllowed}
	if len(mins) > 0 {
		m := mins[0]
		for _, x := range mins {
			if x < m {
				m = x
			}
		}
		if m != 0 {
			out.MinKbps = kbps(m)
		}
	}
	unlimited := len(maxs) == 0
	hi := 0.0
	for _, x := range maxs {
		if x == 0 {
			unlimited = true
		}
		if x > hi {
			hi = x
		}
	}
	if !unlimited {
		out.MaxKbps = kbps(hi)
	}
	return out, nil
}

type qpQuality struct {
	ID         int `json:"id"`
	Resolution int `json:"resolution"`
}

type qpItem struct {
	Allowed bool       `json:"allowed"`
	Quality *qpQuality `json:"quality"`
	Items   []qpItem   `json:"items"`
}

// WaitCommandFor is WaitCommand with a chosen limit.
func (c *Client) WaitCommandFor(id int, limit time.Duration) string {
	end := time.Now().Add(limit)
	for id != 0 && time.Now().Before(end) {
		var r map[string]any
		if c.Req("GET", "command/"+strconv.Itoa(id), nil, nil, 0, &r) == nil {
			switch st := isStr(r["status"]); st {
			case "completed", "failed", "aborted", "cancelled":
				return st
			}
		}
		time.Sleep(2 * time.Second)
	}
	return ""
}

// FileRecord is what Radarr/Sonarr keep about the item's file: its id, and whether they could read it (media info).
type FileRecord struct {
	ID       int
	Exists   bool
	ReadsIt  bool
	Resolved string
	Path     string // where Radarr/Sonarr say it is ("" = they did not say)
}

func fileRecordOf(m map[string]any) FileRecord {
	r := FileRecord{Exists: true}
	if f, ok := m["id"].(float64); ok {
		r.ID = int(f)
	}
	if r.Path = isStr(m["path"]); r.Path == "" {
		r.Path = isStr(m["relativePath"])
	}
	if mi, ok := m["mediaInfo"].(map[string]any); ok {
		if vc, _ := mi["videoCodec"].(string); vc != "" {
			r.ReadsIt = true
		}
	}
	return r
}

// SameName says whether the record is about the file at this path. A film found by its number may have been replaced by
// another file since: nothing may then be deleted in the name of the old one.
func (r FileRecord) SameName(path string) bool {
	base := func(p string) string { return p[strings.LastIndexAny(p, "/\\")+1:] }
	return r.Path != "" && base(r.Path) == base(path)
}

// FileRecordOf looks up the file Radarr/Sonarr have recorded for the item.
func (c *Client) FileRecordOf(it Item) (FileRecord, error) {
	if c.Kind == "radarr" {
		var l []map[string]any
		if err := c.Req("GET", "moviefile", url.Values{"movieId": {strconv.Itoa(it.ArrID)}}, nil, 0, &l); err != nil {
			return FileRecord{}, err
		}
		if len(l) == 0 {
			return FileRecord{}, nil
		}
		return fileRecordOf(l[0]), nil
	}
	var f map[string]any
	err := c.Req("GET", "episodefile/"+strconv.Itoa(it.ArrID), nil, nil, 0, &f)
	if notFound(err) {
		return FileRecord{}, nil
	}
	if err != nil || len(f) == 0 {
		return FileRecord{}, err
	}
	return fileRecordOf(f), nil
}

// DeleteFile asks Radarr/Sonarr to delete the file (and forget it): it removes it from the disk when it is still there.
func (c *Client) DeleteFile(id int) error {
	kind := "moviefile/"
	if c.Kind == "sonarr" {
		kind = "episodefile/"
	}
	return c.Req("DELETE", kind+strconv.Itoa(id), nil, nil, 0, nil)
}

// SearchFor asks Radarr/Sonarr to look for the item again (a movie, or an episode).
func (c *Client) SearchFor(it Item) error {
	body := map[string]any{"name": "MoviesSearch", "movieIds": []int{it.SearchID}}
	if c.Kind == "sonarr" {
		body = map[string]any{"name": "EpisodeSearch", "episodeIds": []int{it.SearchID}}
	}
	return c.Req("POST", "command", nil, body, 0, nil)
}
