//go:build cgo

package engine

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
)

// The numbers Seerr gives are those of the server it knows: another Radarr (4K) has others.
func TestAReportedFilmIsFoundByItsRealNumber(t *testing.T) {
	c, _ := newTestCtx(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch q := r.URL.Query(); strings.TrimPrefix(r.URL.Path, "/api/v3/") {
		case "movie":
			if q.Get("tmdbId") == "603" {
				_, _ = fmt.Fprint(w, `[{"id":2}]`)
				return
			}
		case "series":
			if q.Get("tvdbId") == "777" {
				_, _ = fmt.Fprint(w, `[{"id":9}]`)
				return
			}
		case "episode": // two episodes in one file
			_, _ = fmt.Fprint(w, `[{"id":1,"seasonNumber":1,"episodeNumber":1,"episodeFileId":50},{"id":2,"seasonNumber":1,"episodeNumber":2,"episodeFileId":50}]`)
			return
		}
		_, _ = fmt.Fprint(w, `[]`)
	}))
	defer srv.Close()
	on := config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}
	_ = c.Cfg.Update(config.Map{"radarr": on, "sonarr": on})
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "arr_id": 1, "title": "Another film", "path": "/a", "status": "done"})
	c.DB.UpsertItem("radarr-2", F{"app": "radarr", "arr_id": 2, "title": "The Matrix", "path": "/b", "status": "done"})
	c.DB.UpsertItem("sonarr-50", F{"app": "sonarr", "arr_id": 50, "series_id": 9, "season": 1, "episode": 1, "title": "S S01E01", "path": "/c", "status": "done"})
	key := func(kind string, id, id4k, tmdb, tvdb, season, episode int) string {
		var i clients.Issue
		i.Media.Kind, i.Media.ID, i.Media.ID4K, i.Media.Tmdb, i.Media.Tvdb, i.Season, i.Episode = kind, id, id4k, tmdb, tvdb, season, episode
		it, err := c.reported(i)
		if err != nil {
			t.Fatal(err)
		}
		if it == nil {
			return ""
		}
		return it.Key
	}
	for _, x := range [][2]string{
		{key("movie", 1, 0, 603, 0, 0, 0), "radarr-2"}, // its number is the one of the other Radarr
		{key("movie", 0, 1, 603, 0, 0, 0), "radarr-2"}, // asked for in 4K
		{key("movie", 0, 0, 603, 0, 0, 0), "radarr-2"}, // never asked for in Seerr: seen in the player only
		{key("movie", 1, 0, 604, 0, 0, 0), ""},         // it is not here
		{key("movie", 2, 0, 0, 0, 0, 0), "radarr-2"},   // an old Seerr
		{key("tv", 3, 0, 1, 777, 1, 2), "sonarr-50"},   // the second episode of the file
		{key("tv", 3, 0, 1, 777, 1, 0), ""},            // a whole season
	} {
		if x[0] != x[1] {
			t.Errorf("%q instead of %q", x[0], x[1])
		}
	}
}

func TestAReportedEpisodeIsClosedUnderItsNewNumber(t *testing.T) {
	c, _ := newTestCtx(t)
	var said []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			said = append(said, strings.TrimPrefix(r.URL.Path, "/api/v1/issue/"))
			return
		}
		_, _ = fmt.Fprint(w, `{"results":[{"id":7,"issueType":1,"problemSeason":1,"problemEpisode":2,"media":{"mediaType":"tv","externalServiceId":3}}]}`)
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"seerr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
	c.DB.UpsertItem("sonarr-10", F{"app": "sonarr", "arr_id": 10, "series_id": 3, "season": 1, "episode": 2, "title": "S S01E02", "path": "/c", "status": "wanted"})
	c.DB.KVSet(reportsKey, map[string]Report{"7": {Key: "sonarr-10", Type: 1, At: Now() - 3600}})
	c.DB.UpdateItem("sonarr-10", F{"status": "done", "last_modified": Now()})
	c.DB.Rekey("sonarr-10", "sonarr-55") // Sonarr gives a new number to the new file
	if err := c.reportsRound(); err != nil || strings.Join(said, " ") != "7/comment 7/resolved" {
		t.Fatal(err, said)
	}
}
