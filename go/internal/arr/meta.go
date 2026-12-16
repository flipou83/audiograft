package arr

import (
	"fmt"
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
