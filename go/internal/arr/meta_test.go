package arr

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMetaReadsIdentifiersAndOtherTitles(t *testing.T) {
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		w.Write([]byte(`{"tmdbId":278,"imdbId":"tt0111161","year":1994,"title":"The Shawshank Redemption","originalTitle":"The Shawshank Redemption","alternateTitles":[{"title":"Les Évadés"},{"title":"Cadena perpetua"}]}`))
	}))
	defer srv.Close()
	m, err := New("radarr", srv.URL, "k").Meta(Item{ArrID: 12})
	if err != nil || path != "/api/v3/movie/12" || m.TmdbID != 278 || m.ImdbID != "tt0111161" || len(m.Alt) != 2 || m.Alt[0] != "Les Évadés" {
		t.Fatalf("%+v %v %q", m, err, path)
	}
	New("sonarr", srv.URL, "k").Meta(Item{ArrID: 5, SeriesID: 9})
	if path != "/api/v3/series/9" {
		t.Fatalf("series path %q", path)
	}
}
