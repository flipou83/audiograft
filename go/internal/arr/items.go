package arr

import (
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/flipou83/audiograft/internal/langs"
)

// Item is one media file known to Radarr/Sonarr: what the inventory keeps.
type Item struct {
	Key       string `json:"key"`
	App       string `json:"app"`
	ArrID     int    `json:"arr_id"`
	SearchID  int    `json:"search_id"`
	Title     string `json:"title"`
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	Season    int    `json:"season,omitempty"`
	Episode   int    `json:"episode,omitempty"`
	SeriesID  int    `json:"series_id,omitempty"`
	OrigLang  string `json:"orig_lang"`
	ProfileID int    `json:"profile_id"`
	ArrScore  *int   `json:"arr_score"`
	// Interest is how much people watch it, from 0 to about 3 (the tens of its popularity or of its votes).
	Interest float64 `json:"interest,omitempty"`
}

type ratings struct {
	Votes float64 `json:"votes"` // Sonarr
	Imdb  struct {
		Votes float64 `json:"votes"`
	} `json:"imdb"`
}

func interest(popularity float64, r ratings) float64 {
	v := max(math.Log10(1+max(0, popularity)), math.Log10(1+max(0, r.Votes))/2, math.Log10(1+max(0, r.Imdb.Votes))/2)
	return math.Round(v*10) / 10
}

type movieFile struct {
	ID                int    `json:"id"`
	Path              string `json:"path"`
	Size              int64  `json:"size"`
	CustomFormatScore *int   `json:"customFormatScore"`
}

type language struct {
	Name string `json:"name"`
}

// Movies lists the movies that have a file. onProgress (optional) is told what is happening.
func (c *Client) Movies(onProgress func(note string)) ([]Item, error) {
	var movies []struct {
		ID               int        `json:"id"`
		Title            string     `json:"title"`
		Year             int        `json:"year"`
		HasFile          bool       `json:"hasFile"`
		MovieFile        *movieFile `json:"movieFile"`
		OriginalLanguage language   `json:"originalLanguage"`
		QualityProfileID int        `json:"qualityProfileId"`
		Popularity       float64    `json:"popularity"`
		Ratings          ratings    `json:"ratings"`
	}
	if err := c.Req("GET", "movie", nil, nil, 180*time.Second, &movies); err != nil {
		return nil, err
	}
	scores := map[int]*int{}
	var need []int
	for _, m := range movies {
		if m.HasFile && m.MovieFile != nil && m.MovieFile.CustomFormatScore == nil && m.MovieFile.ID != 0 {
			need = append(need, m.MovieFile.ID)
		}
	}
	for i := 0; i < len(need); i += 100 { // scores asked in batches when the list does not carry them
		end := min(i+100, len(need))
		if onProgress != nil {
			onProgress(fmt.Sprintf("Radarr: reading scores (%d/%d)", end, len(need)))
		}
		q := url.Values{}
		for _, id := range need[i:end] {
			q.Add("movieFileIds", strconv.Itoa(id))
		}
		var files []movieFile
		if err := c.Req("GET", "moviefile", q, nil, 120*time.Second, &files); err == nil {
			for _, f := range files {
				scores[f.ID] = f.CustomFormatScore
			}
		}
	}
	var out []Item
	for _, m := range movies {
		f := m.MovieFile
		if !m.HasFile || f == nil {
			continue
		}
		sc := f.CustomFormatScore
		if sc == nil {
			sc = scores[f.ID]
		}
		out = append(out, Item{Key: fmt.Sprintf("radarr-%d", m.ID), App: "radarr", ArrID: m.ID, SearchID: m.ID,
			Title: fmt.Sprintf("%s (%d)", m.Title, m.Year), Path: f.Path, Size: f.Size,
			OrigLang: langs.Norm(m.OriginalLanguage.Name), ProfileID: m.QualityProfileID, ArrScore: sc,
			Interest: interest(m.Popularity, m.Ratings)})
	}
	return out, nil
}

// Episodes lists the episode files of every series, a few series at a time.
func (c *Client) Episodes(onItem func(Item)) error {
	var series []struct {
		ID               int      `json:"id"`
		Title            string   `json:"title"`
		OriginalLanguage language `json:"originalLanguage"`
		QualityProfileID int      `json:"qualityProfileId"`
		Ratings          ratings  `json:"ratings"`
		Statistics       struct {
			EpisodeFileCount int `json:"episodeFileCount"`
		} `json:"statistics"`
	}
	if err := c.Req("GET", "series", nil, nil, 180*time.Second, &series); err != nil {
		return err
	}
	type result struct {
		idx   int
		items []Item
		err   error
	}
	var todo []int
	for i, s := range series {
		if s.Statistics.EpisodeFileCount > 0 {
			todo = append(todo, i)
		}
	}
	load := func(i int) ([]Item, error) {
		s := series[i]
		var files []struct {
			ID                int    `json:"id"`
			Path              string `json:"path"`
			Size              int64  `json:"size"`
			CustomFormatScore *int   `json:"customFormatScore"`
		}
		q := url.Values{"seriesId": {strconv.Itoa(s.ID)}}
		if err := c.Req("GET", "episodefile", q, nil, 0, &files); err != nil {
			return nil, err
		}
		var eps []struct {
			ID            int `json:"id"`
			SeasonNumber  int `json:"seasonNumber"`
			EpisodeNumber int `json:"episodeNumber"`
			EpisodeFileID int `json:"episodeFileId"`
		}
		if err := c.Req("GET", "episode", q, nil, 0, &eps); err != nil {
			return nil, err
		}
		first := map[int]int{}
		for k, e := range eps {
			if e.EpisodeFileID != 0 {
				if _, ok := first[e.EpisodeFileID]; !ok {
					first[e.EpisodeFileID] = k
				}
			}
		}
		var out []Item
		for _, f := range files {
			k, ok := first[f.ID]
			if !ok {
				continue
			}
			e := eps[k]
			out = append(out, Item{Key: fmt.Sprintf("sonarr-%d", f.ID), App: "sonarr", ArrID: f.ID, SearchID: e.ID,
				Title: fmt.Sprintf("%s S%02dE%02d", s.Title, e.SeasonNumber, e.EpisodeNumber), Path: f.Path, Size: f.Size,
				Season: e.SeasonNumber, Episode: e.EpisodeNumber, SeriesID: s.ID, OrigLang: langs.Norm(s.OriginalLanguage.Name),
				ProfileID: s.QualityProfileID, ArrScore: f.CustomFormatScore, Interest: interest(0, s.Ratings)})
		}
		return out, nil
	}
	// 4 series at a time, results delivered in order, never more than 8 read ahead (memory)
	const workers, ahead = 4, 8
	results := make([]chan result, len(todo))
	sem := make(chan struct{}, workers)
	next := 0
	start := func() {
		if next >= len(todo) {
			return
		}
		i := next
		next++
		results[i] = make(chan result, 1)
		go func() {
			sem <- struct{}{}
			items, err := load(todo[i])
			<-sem
			results[i] <- result{todo[i], items, err}
		}()
	}
	for k := 0; k < ahead; k++ {
		start()
	}
	for i := range todo {
		r := <-results[i]
		start()
		if r.err != nil {
			return r.err
		}
		for _, it := range r.items {
			onItem(it)
		}
	}
	return nil
}

// Releases are the releases Radarr/Sonarr themselves found for an item (interactive search).
func (c *Client) Releases(it Item) ([]map[string]any, error) {
	key := "episodeId"
	if c.Kind == "radarr" {
		key = "movieId"
	}
	var out []map[string]any
	return out, c.Req("GET", "release", url.Values{key: {strconv.Itoa(it.SearchID)}}, nil, 240*time.Second, &out)
}

// Rescan asks Radarr/Sonarr to rescan the item's folder (after a replacement) and returns the command id.
func (c *Client) Rescan(it Item) (int, error) {
	body := map[string]any{"name": "RescanMovie", "movieId": it.ArrID}
	if c.Kind == "sonarr" {
		body = map[string]any{"name": "RescanSeries", "seriesId": it.SeriesID}
	}
	var r struct {
		ID int `json:"id"`
	}
	return r.ID, c.Req("POST", "command", nil, body, 0, &r)
}

// WaitCommand waits (up to 3 minutes) for a Radarr/Sonarr command to finish and returns its status.
func (c *Client) WaitCommand(id int) string {
	end := time.Now().Add(180 * time.Second)
	for id != 0 && time.Now().Before(end) {
		var r struct {
			Status string `json:"status"`
		}
		if err := c.Req("GET", "command/"+strconv.Itoa(id), nil, nil, 0, &r); err == nil {
			switch strings.ToLower(r.Status) {
			case "completed", "failed", "aborted", "cancelled", "orphaned": // (orphaned: it was running when the program was restarted)
				return r.Status
			}
		} else if notFound(err) {
			return ""
		}
		time.Sleep(2 * time.Second)
	}
	return ""
}
