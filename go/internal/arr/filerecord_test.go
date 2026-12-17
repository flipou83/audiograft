package arr

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFileRecordAndDelete(t *testing.T) {
	var deleted string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "DELETE":
			deleted = r.URL.Path
		case r.URL.Path == "/api/v3/moviefile" && r.URL.Query().Get("movieId") == "7":
			_, _ = w.Write([]byte(`[{"id":42,"mediaInfo":{"videoCodec":"x265"}}]`))
		case r.URL.Path == "/api/v3/moviefile":
			_, _ = w.Write([]byte(`[{"id":43,"mediaInfo":{}}]`))
		}
	}))
	defer srv.Close()
	c := New("radarr", srv.URL, "k")
	r, err := c.FileRecordOf(Item{ArrID: 7})
	if err != nil || r.ID != 42 || !r.ReadsIt {
		t.Fatalf("%+v %v", r, err)
	}
	r, _ = c.FileRecordOf(Item{ArrID: 8})
	if r.ID != 43 || r.ReadsIt || !r.Exists {
		t.Fatalf("%+v", r)
	}
	if err := c.DeleteFile(43); err != nil || deleted != "/api/v3/moviefile/43" {
		t.Fatalf("%q %v", deleted, err)
	}
}
