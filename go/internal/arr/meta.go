package arr

import (
	"fmt"
	"net/url"
	"strconv"
	"time"
)

// Meta is what Radarr/Sonarr know about a title beyond its name: the identifiers every indexer understands and the
// other names (translations) the title is known by.
type Meta struct {
	TmdbID    int
	TvdbID    int
	ImdbID    string
	Year      int
	Title     string
	OrigTitle string
	Alt       []string
}

// Runtime is the announced length of a film or an episode, in minutes (0 = not known).
func (c *Client) Runtime(it Item) (int, error) {
	var one struct {
		Runtime int `json:"runtime"`
	}
	if c.Kind == "radarr" {
		err := c.Req("GET", "movie/"+strconv.Itoa(it.ArrID), nil, nil, 60*time.Second, &one)
		return one.Runtime, err
	}
	var eps []struct {
		File    int `json:"episodeFileId"`
		Runtime int `json:"runtime"`
	}
	if err := c.Req("GET", "episode", url.Values{"seriesId": {strconv.Itoa(it.SeriesID)}}, nil, 60*time.Second, &eps); err != nil {
		return 0, err
	}
	n, sum, known := 0, 0, true
	for _, e := range eps {
		if e.File == it.ArrID { // two episodes in one file: both lengths
			n, sum, known = n+1, sum+e.Runtime, known && e.Runtime > 0
		}
	}
	if n == 0 {
		return 0, nil
	}
	if known {
		return sum, nil
	}
	err := c.Req("GET", "series/"+strconv.Itoa(it.SeriesID), nil, nil, 60*time.Second, &one)
	return one.Runtime * n, err
}

// Known is what Radarr says of a film and of its file: year, announced length in minutes, edition of the file.
func (c *Client) Known(it Item) (year, minutes int, edition string, err error) {
	var m struct {
		Year    int `json:"year"`
		Runtime int `json:"runtime"`
		File    struct {
			Edition string `json:"edition"`
		} `json:"movieFile"`
	}
	err = c.Req("GET", "movie/"+strconv.Itoa(it.ArrID), nil, nil, 60*time.Second, &m)
	return m.Year, m.Runtime, m.File.Edition, err
}

// Meta reads the identifiers and alternative titles of a movie (Radarr) or of the series of an episode (Sonarr).
func (c *Client) Meta(it Item) (*Meta, error) {
	var raw struct {
		TmdbID    int    `json:"tmdbId"`
		TvdbID    int    `json:"tvdbId"`
		ImdbID    string `json:"imdbId"`
		Year      int    `json:"year"`
		Title     string `json:"title"`
		OrigTitle string `json:"originalTitle"`
		Alt       []struct {
			Title string `json:"title"`
		} `json:"alternateTitles"`
	}
	path := "movie/" + strconv.Itoa(it.ArrID)
	if c.Kind == "sonarr" {
		path = "series/" + strconv.Itoa(it.SeriesID)
	}
	if err := c.Req("GET", path, nil, nil, 60*time.Second, &raw); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	m := &Meta{TmdbID: raw.TmdbID, TvdbID: raw.TvdbID, ImdbID: raw.ImdbID, Year: raw.Year, Title: raw.Title, OrigTitle: raw.OrigTitle}
	for _, a := range raw.Alt {
		m.Alt = append(m.Alt, a.Title)
	}
	return m, nil
}

// Find gives the number, here, of the film TheMovieDB calls so (of the series TheTVDB calls so in Sonarr); 0 = not here.
func (c *Client) Find(number int) (int, error) {
	path, name := "movie", "tmdbId"
	if c.Kind == "sonarr" {
		path, name = "series", "tvdbId"
	}
	var l []struct {
		ID int `json:"id"`
	}
	if err := c.Req("GET", path, url.Values{name: {strconv.Itoa(number)}}, nil, 60*time.Second, &l); err != nil || len(l) != 1 {
		return 0, err
	}
	return l[0].ID, nil
}

// EpisodeFile is the number of the file that holds an episode (0 = none); two episodes can be in the same one.
func (c *Client) EpisodeFile(series, season, episode int) (int, error) {
	var l []struct {
		Season  int `json:"seasonNumber"`
		Episode int `json:"episodeNumber"`
		File    int `json:"episodeFileId"`
	}
	err := c.Req("GET", "episode", url.Values{"seriesId": {strconv.Itoa(series)}}, nil, 60*time.Second, &l)
	for _, e := range l {
		if e.Season == season && e.Episode == episode {
			return e.File, err
		}
	}
	return 0, err
}
