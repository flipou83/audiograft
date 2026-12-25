package arr

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestParseAndErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v3/parse" && r.URL.Query().Get("title") == "Film.2013.1080p":
			w.Write([]byte(`{"customFormatScore":120,"customFormats":[{"name":"A"},{"name":"B"}],"languages":[{"name":"English"}],"movie":{"id":42}}`))
		case r.URL.Path == "/api/v3/parse":
			w.Write([]byte(`{}`))
		default:
			http.Error(w, "boom", 500)
		}
	}))
	defer srv.Close()
	c := New("radarr", srv.URL+"/", "k")
	p, err := c.Parse("Film.2013.1080p")
	if err != nil || p.Score == nil || *p.Score != 120 || p.MovieID != 42 || strings.Join(p.Formats, ",") != "A,B" || p.Languages[0] != "English" {
		t.Fatalf("parse: %+v %v", p, err)
	}
	if p, _ := c.Parse("unknown"); p.Score != nil || p.MovieID != 0 {
		t.Fatalf("unmatched name must give no score: %+v", p)
	}
	if _, err := c.Status(); err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("a server error must be reported: %v", err)
	}
	dead := New("sonarr", "http://127.0.0.1:1", "k")
	if _, err := dead.Status(); err == nil {
		t.Fatal("an unreachable server must be an error")
	}
}

func TestMoviesReadMissingScoresInBatches(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/movie":
			w.Write([]byte(`[{"id":1,"title":"A","year":2000,"hasFile":true,"qualityProfileId":3,"originalLanguage":{"name":"French"},"movieFile":{"id":11,"path":"/m/a.mkv","size":5}},
				{"id":2,"title":"B","year":2001,"hasFile":false},
				{"id":3,"title":"C","year":2002,"hasFile":true,"qualityProfileId":3,"originalLanguage":{"name":"English"},"movieFile":{"id":13,"path":"/m/c.mkv","size":7,"customFormatScore":-4}}]`))
		case "/api/v3/moviefile":
			if got := r.URL.Query()["movieFileIds"]; len(got) != 1 || got[0] != "11" {
				t.Errorf("only the file without a score must be asked: %v", got)
			}
			w.Write([]byte(`[{"id":11,"customFormatScore":250}]`))
		}
	}))
	defer srv.Close()
	items, err := New("radarr", srv.URL, "k").Movies(nil)
	if err != nil || len(items) != 2 {
		t.Fatalf("%v %v", items, err)
	}
	if items[0].Title != "A (2000)" || items[0].OrigLang != "fra" || *items[0].ArrScore != 250 || items[1].ArrScore == nil || *items[1].ArrScore != -4 {
		t.Fatalf("items: %+v", items)
	}
}

func TestACommandCutShortIsNotWaitedFor(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/2") {
			w.WriteHeader(404)
			return
		}
		_, _ = w.Write([]byte(`{"id":1,"status":"orphaned"}`))
	}))
	defer srv.Close()
	begun := time.Now()
	c := New("radarr", srv.URL, "k")
	if s := c.WaitCommand(1); s != "orphaned" || c.WaitCommand(2) != "" || time.Since(begun) > time.Second {
		t.Fatal(s, time.Since(begun))
	}
}
