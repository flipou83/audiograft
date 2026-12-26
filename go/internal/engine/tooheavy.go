//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/planner"
	"github.com/flipou83/audiograft/internal/releases"
)

// Never over your share of the Remux, for what Radarr and Sonarr download too. A version that goes over it is treated as a
// failed download: taken out, blocked for good, and another one is searched.

// tooHeavy says why the picture of a download goes over the limit ("" = it does not, or nobody can tell).
func (c *Ctx) tooHeavy(app, title string, size float64, owner map[string]any, episodes []map[string]any) string {
	cfg := c.Config()
	if !config.Bool(cfg, "preferences.video.remux_cap.enabled") {
		return ""
	}
	if releases.IsRemux(title) && config.At(cfg, "preferences.video.no_remux") != false {
		return "a Remux, over your limit"
	}
	key := fmt.Sprintf("radarr-%d", jint(owner, "id"))
	minutes := toF(owner["runtime"])
	if app == "sonarr" {
		if len(episodes) == 0 {
			return ""
		}
		key = fmt.Sprintf("sonarr-%d", jint(episodes[0], "episodeFileId"))
		size /= float64(len(episodes)) // (a season is weighed by its episodes)
		if m := toF(episodes[0]["runtime"]); m > 0 {
			minutes = m
		}
	}
	it := c.DB.GetItem(key)
	if it == nil { // never looked at: the weight of its Remux is not known
		return ""
	}
	length := lengthOf(*it)
	if length <= 0 {
		length = minutes * 60
	}
	view := releases.ParseTitle(title, nil, it.OrigLang, nil)
	P := c.EffectivePrefs(*it)
	ref := c.RemuxCaps(it.Key, &planner.Source{Duration: length}, P, cfg)[view.Video.Res].Ref
	est := estimateKbps(int64(size), length, view.Audio)
	if ref <= 0 || est == nil {
		return ""
	}
	limit := ref * planner.CapPercent(P.Video.RemuxCap, vidOfGuess(view.Video)) / 100
	if float64(*est) <= 1.15*limit { // the weight only gives an estimate: some room, as for the versions of Audiograft
		return ""
	}
	return fmt.Sprintf("its picture is at about %.0f %% of the bit rate of the Remux, over your limit", float64(*est)/ref*100)
}

var oneEpisode = regexp.MustCompile(`(?i)\bS\d{1,3}[ ._-]?E\d{1,4}|\d{4}[ ._-]\d{2}[ ._-]\d{2}`)

// lengthOf is the length of the file of the library, in seconds (0 = not read yet).
func lengthOf(it Item) float64 {
	var cur struct {
		Duration float64 `json:"duration"`
	}
	_ = json.Unmarshal([]byte(it.Current), &cur)
	return cur.Duration
}

// heavyRound looks at what Radarr and Sonarr are downloading.
func (w *Worker) heavyRound() {
	c := w.c
	cfg := c.Config()
	if !config.Bool(cfg, "preferences.video.remux_cap.enabled") || config.At(cfg, "queue.too_heavy") == false {
		return
	}
	q, n := c.QueueState(), 0
	for _, app := range []string{"radarr", "sonarr"} {
		if !config.Bool(cfg, app+".enabled") {
			continue
		}
		l, err := c.arrQueue(app)
		if err != nil {
			continue
		}
		for _, p := range l {
			if n >= queueRemovals || len(p.targets(app)) == 0 || p.size <= 0 {
				continue
			}
			why := c.tooHeavy(app, p.title, p.size, p.owner, p.episodes)
			if why == "" || !p.replaces() && q.blockedBefore(app, p) >= c.queueSearches() { // there is nothing yet, and nothing lighter came
				continue
			}
			torrents, _ := c.torrentStates()
			if ignoredPull(cfg, p, torrents[strings.ToLower(p.download)].Torrent) || p.left <= 0 && c.arrMoving(app) { // (it is being imported: not in the middle)
				continue
			}
			if c.refuse(&q, app, p, why) {
				q.Refused++
				n++
			}
		}
	}
	if n > 0 {
		left := map[string]string{} // what needs the person was found by the other round: it stays
		var was QueueCare
		c.DB.KVGet(queueKey, &was)
		for k, v := range was.Left {
			left[k] = v
		}
		for k, v := range q.Left {
			left[k] = v
		}
		q.Left = left
		c.DB.KVSet(queueKey, q)
	}
}

// failTooHeavy tells Radarr/Sonarr that the download of the file just replaced had failed, so that it is not taken again.
// Only the download the file came from, and only when it was over the limit.
func (c *Ctx) failTooHeavy(item Item) {
	if config.At(c.Config(), "queue.too_heavy") == false {
		return
	}
	a := c.Arr(item.App)
	var l []map[string]any
	var owner map[string]any
	var episodes []map[string]any
	if item.App == "radarr" {
		if err := a.Req("GET", "history/movie", url.Values{"movieId": {strconv.Itoa(item.ArrID)}}, nil, 60*time.Second, &l); err != nil {
			c.Warn(item.Key, "Its old version could not be marked as failed in %s: %v", capital(item.App), err)
			return
		}
		owner = map[string]any{"id": float64(item.ArrID)}
	} else {
		var page struct {
			Records []map[string]any `json:"records"`
		}
		if err := a.Req("GET", "history", url.Values{"episodeId": {strconv.Itoa(item.SearchID)}, "page": {"1"}, "pageSize": {"100"}, "sortKey": {"date"}, "sortDirection": {"descending"}}, nil, 60*time.Second, &page); err != nil {
			c.Warn(item.Key, "Its old version could not be marked as failed in %s: %v", capital(item.App), err)
			return
		}
		l = page.Records
	}
	last := func(kind, download string) (out map[string]any) {
		for _, h := range l {
			if jstr(h, "eventType") == kind && jstr(h, "downloadId") != "" && (download == "" || jstr(h, "downloadId") == download) && (out == nil || arrTime(h, "date") > arrTime(out, "date")) {
				out = h
			}
		}
		return out
	}
	in := last("downloadFolderImported", "")
	if in == nil {
		return // it was not downloaded by Radarr/Sonarr: they cannot take it again by themselves
	}
	grab := last("grabbed", jstr(in, "downloadId"))
	if grab == nil {
		return
	}
	title := jstr(grab, "sourceTitle")
	data, _ := grab["data"].(map[string]any)
	size, _ := strconv.ParseFloat(jstr(data, "size"), 64)
	if size <= 0 {
		size = float64(item.Size) // the file it became
	}
	if item.App == "sonarr" { // one episode of a season would block the whole season: its weight says nothing here
		if !oneEpisode.MatchString(title) {
			return
		}
		episodes = []map[string]any{{"episodeFileId": float64(item.ArrID)}}
	}
	if why := c.tooHeavy(item.App, title, size, owner, episodes); why == "" {
		return
	}
	if err := a.Req("POST", "history/failed/"+strconv.Itoa(jint(grab, "id")), nil, map[string]any{}, 60*time.Second, nil); err != nil {
		c.Warn(item.Key, "Its old version could not be marked as failed in %s: %v", capital(item.App), err)
		return
	}
	c.Logf(item.Key, "'%s' is marked as a failed download in %s: over your limit, it will not be taken again", short(title, 110), capital(item.App))
}
