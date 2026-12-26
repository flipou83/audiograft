//go:build cgo

package engine

import (
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/flipou83/audiograft/internal/config"
)

// The search of what is missing. Radarr and Sonarr only watch what comes out: a film or an episode added later, or whose
// download failed, is never searched again by itself. Audiograft asks them for one at a time, quietly:
//
//   - only what is watched ("monitored"), already out, not already being downloaded and not taken in the last day;
//   - what has waited longest first; a season of which several episodes are missing is searched whole;
//   - what is not found rests: 3 days, then 7, 14 and 30, so that the indexers are not asked for nothing.

const (
	seekKey   = "seek"
	seekBusy  = 25 // downloads under way: no new search
	seekGrace = 24 * 3600
)

var seekRest = []float64{0, 3 * 86400, 7 * 86400, 14 * 86400, 30 * 86400}

// Seek is what was searched, for the page and the journal.
type Seek struct {
	Last    float64            `json:"last"`
	Asked   int                `json:"asked"`
	Found   int                `json:"found"`
	Missing map[string]int     `json:"missing"` // per application, at the last look
	Resting map[string]int     `json:"resting"`
	Tries   map[string]*tried  `json:"tries"`
	Own     map[string]*tried  `json:"own"`  // what Audiograft looked for itself (see absent.go)
	Open    map[string]float64 `json:"open"` // searches whose result is not known yet
	Lines   []TidyLine         `json:"lines"`
}

type tried struct {
	N  int     `json:"n"`
	At float64 `json:"at"`
}

// SeekState reads it.
func (c *Ctx) SeekState() (s Seek) {
	c.DB.KVGet(seekKey, &s)
	for _, m := range []*map[string]int{&s.Missing, &s.Resting} {
		if *m == nil {
			*m = map[string]int{}
		}
	}
	if s.Own == nil {
		s.Own = map[string]*tried{}
	}
	if s.Tries == nil {
		s.Tries = map[string]*tried{}
	}
	if s.Open == nil {
		s.Open = map[string]float64{}
	}
	return s
}

type wantedOne struct {
	key, title string
	last       float64 // when it was last searched, by anybody
	body       map[string]any
	ids        []int
}

func arrTime(m map[string]any, k string) float64 {
	t, err := time.Parse(time.RFC3339, jstr(m, k))
	if err != nil || t.Year() < 1900 {
		return 0
	}
	return float64(t.Unix())
}

// missingOf lists what is missing, seasons gathered.
func (c *Ctx) missingOf(app string) ([]wantedOne, error) {
	q := url.Values{"page": {"1"}, "pageSize": {"20000"}, "monitored": {"true"}, "includeSeries": {"true"}}
	var page struct {
		Records []map[string]any `json:"records"`
	}
	if err := c.Arr(app).Req("GET", "wanted/missing", q, nil, 180*time.Second, &page); err != nil {
		return nil, err
	}
	var out []wantedOne
	if app == "radarr" {
		for _, m := range page.Records {
			if m["isAvailable"] != true || m["hasFile"] == true {
				continue
			}
			id := jint(m, "id")
			out = append(out, wantedOne{fmt.Sprintf("radarr|%d", id), fmt.Sprintf("%s (%d)", jstr(m, "title"), jint(m, "year")), arrTime(m, "lastSearchTime"),
				map[string]any{"name": "MoviesSearch", "movieIds": []int{id}}, []int{id}})
		}
		return out, nil
	}
	seasons := map[string][]map[string]any{}
	var order []string
	for _, e := range page.Records {
		if at := arrTime(e, "airDateUtc"); at == 0 || Now()-at < seekGrace || e["hasFile"] == true {
			continue
		}
		k := fmt.Sprintf("%d|%d", jint(e, "seriesId"), jint(e, "seasonNumber"))
		if seasons[k] == nil {
			order = append(order, k)
		}
		seasons[k] = append(seasons[k], e)
	}
	for _, k := range order {
		l := seasons[k]
		series, _ := l[0]["series"].(map[string]any)
		title := jstr(series, "title")
		if len(l) >= 4 && jint(l[0], "seasonNumber") > 0 { // a whole season is asked for at once
			w := wantedOne{key: "sonarr|s|" + k, title: fmt.Sprintf("%s, season %d (%d episodes)", title, jint(l[0], "seasonNumber"), len(l)), last: Now(),
				body: map[string]any{"name": "SeasonSearch", "seriesId": jint(l[0], "seriesId"), "seasonNumber": jint(l[0], "seasonNumber")}}
			for _, e := range l {
				w.last = min(w.last, arrTime(e, "lastSearchTime"))
				w.ids = append(w.ids, jint(e, "id"))
			}
			out = append(out, w)
			continue
		}
		for _, e := range l {
			id := jint(e, "id")
			out = append(out, wantedOne{fmt.Sprintf("sonarr|%d", id), fmt.Sprintf("%s S%02dE%02d", title, jint(e, "seasonNumber"), jint(e, "episodeNumber")), arrTime(e, "lastSearchTime"),
				map[string]any{"name": "EpisodeSearch", "episodeIds": []int{id}}, []int{id}})
		}
	}
	return out, nil
}

// takenSince lists the films or episodes of which a version was taken since then.
func (c *Ctx) takenSince(app string, since float64) (map[int]float64, error) {
	var l []map[string]any
	q := url.Values{"date": {time.Unix(int64(since), 0).UTC().Format(time.RFC3339)}, "eventType": {"grabbed"}}
	if err := c.Arr(app).Req("GET", "history/since", q, nil, 120*time.Second, &l); err != nil {
		return nil, err
	}
	out := map[int]float64{}
	for _, h := range l {
		id := jint(h, "movieId")
		if app == "sonarr" {
			id = jint(h, "episodeId")
		}
		out[id] = max(out[id], arrTime(h, "date"))
	}
	return out, nil
}

func (w *Worker) seekLoop() {
	c := w.c
	for wait := 6 * time.Minute; ; wait = time.Duration(max(5, config.Or(c.Config(), "seek.minutes", 15)) * float64(time.Minute)) {
		select {
		case <-w.stop:
			return
		case <-time.After(wait):
		}
		d := c.Disk()
		if config.At(c.Config(), "seek.on") == false || w.Draining() || w.Paused() || (d != nil && d.Low) {
			continue
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					c.Warn("", "search of what is missing: %v", r)
				}
			}()
			w.seekRound()
		}()
	}
}

// seekRound asks for one film and one episode (or season) at most.
func (w *Worker) seekRound() {
	c := w.c
	cfg := c.Config()
	s := c.SeekState()
	for _, app := range []string{"radarr", "sonarr"} {
		if !config.Bool(cfg, app+".enabled") {
			continue
		}
		line, err := c.arrQueue(app)
		if err != nil {
			continue
		}
		busy, coming := 0, map[int]bool{}
		for _, p := range line {
			if p.left > 0 {
				busy++
			}
			if app == "radarr" {
				coming[jint(p.owner, "id")] = true
			}
			for _, e := range p.episodes {
				coming[jint(e, "id")] = true
			}
		}
		if busy >= seekBusy {
			continue // the line is full: nothing would be asked
		}
		taken, err := c.takenSince(app, Now()-86400)
		if err != nil {
			continue
		}
		list, err := c.missingOf(app)
		if err != nil {
			continue
		}
		present := map[string]bool{}
		s.Resting[app] = 0
		var can []wantedOne
		for _, x := range list {
			present[x.key] = true
			got := slices.ContainsFunc(x.ids, func(id int) bool { return coming[id] || taken[id] > 0 })
			if at, open := s.Open[x.key]; open && (got || Now()-at > 600) { // the search asked last time: did it bring something?
				delete(s.Open, x.key)
				if got {
					s.Found++
					delete(s.Tries, x.key)
				}
			}
			if got {
				continue
			}
			if t := s.Tries[x.key]; t != nil && Now()-max(t.At, x.last) < seekRest[min(t.N, len(seekRest)-1)] {
				s.Resting[app]++
				continue
			}
			if Now()-x.last < 86400 {
				continue // somebody has just searched it
			}
			can = append(can, x)
		}
		for k := range s.Tries {
			if strings.HasPrefix(k, app+"|") && !present[k] {
				delete(s.Tries, k)
				if _, open := s.Open[k]; open {
					delete(s.Open, k)
					s.Found++ // no longer missing
				}
			}
		}
		s.Missing[app] = len(list)
		w.seekAbsent(&s, app, list, func(id int) bool { return coming[id] || taken[id] > 0 })
		if len(can) == 0 {
			continue
		}
		sort.SliceStable(can, func(i, j int) bool { return can[i].last < can[j].last })
		x := can[0]
		if c.Arr(app).Req("POST", "command", nil, x.body, 0, nil) != nil {
			continue
		}
		t := s.Tries[x.key]
		if t == nil {
			t = &tried{}
			s.Tries[x.key] = t
		}
		t.N, t.At = t.N+1, Now()
		s.Open[x.key] = Now()
		s.Asked++
		said := fmt.Sprintf("%s: %s is missing and is searched again", capital(app), x.title)
		c.Logf("", "%s", said)
		s.Lines = append(s.Lines, TidyLine{Now(), said})
		s.Lines = s.Lines[max(0, len(s.Lines)-50):]
	}
	s.Last = Now()
	c.DB.KVSet(seekKey, s)
}

// SeekText is its part of the journal.
func (c *Ctx) SeekText() string {
	s := c.SeekState()
	if s.Last == 0 {
		return "MISSING FILMS AND EPISODES: not looked at yet\n"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "MISSING FILMS AND EPISODES: %d in Radarr (%d resting), %d in Sonarr (%d resting); since the beginning: %d searches, %d brought something\n",
		s.Missing["radarr"], s.Resting["radarr"], s.Missing["sonarr"], s.Resting["sonarr"], s.Asked, s.Found)
	for _, l := range s.Lines[max(0, len(s.Lines)-15):] {
		b.WriteString("  " + l.Text + "\n")
	}
	return b.String()
}
