package clients

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A Plex session that is converted on the way (a phone away from home) does not say its file.
func TestPlexSaysTheFileOfAConvertedSession(t *testing.T) {
	knows := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/status/sessions":
			_, _ = fmt.Fprint(w, `{"MediaContainer":{"size":3,"Metadata":[
				{"ratingKey":"12","type":"movie","title":"Dune","year":2021,"Media":[{"Part":[{"id":"9","decision":"transcode","protocol":"dash"}]}]},
				{"ratingKey":"13","type":"episode","title":"Pilot","grandparentTitle":"Lost","parentIndex":1,"index":2,"Media":[{"Part":[{"decision":"transcode"}]}]},
				{"ratingKey":"14","type":"movie","title":"Heat","year":1995,"Media":[{"Part":[{"file":"/m/Heat (1995)/Heat.mkv","decision":"directplay"}]}]}]}}`)
		case r.URL.Path == "/library/metadata/12" && knows:
			_, _ = fmt.Fprint(w, `{"MediaContainer":{"Metadata":[{"ratingKey":"12","Media":[{"Part":[{"file":"/m/Dune (2021)/Dune.2021.mkv"}]}]}]}}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	see := func() string {
		files, titles, err := NewPlayer(srv.URL, "k").Playing()
		return fmt.Sprint(strings.Join(files, "|"), " / ", strings.Join(titles, "|"), err)
	}
	if got := see(); got != "Dune.2021.mkv|Heat.mkv / Lost S01E02<nil>" {
		t.Error(got)
	}
	knows = false
	if got := see(); got != "Heat.mkv / Dune (2021)|Lost S01E02<nil>" {
		t.Error(got)
	}
}
