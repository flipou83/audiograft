package clients

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSabStatusSeesAJobThatIsStillFetchingItsNZB(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"queue":{"slots":[{"nzo_id":"a","status":"Grabbing","filename":"Film","mb":"0","percentage":"0"},` +
			`{"nzo_id":"b","status":"Downloading","filename":"Film2","mb":"900","percentage":"12"}]}}`))
	}))
	defer srv.Close()
	s := NewSAB(srv.URL, "k")
	if st, _ := s.Status("a"); st.State != "fetching" || st.Name != "Film" {
		t.Fatalf("%+v", st)
	}
	if st, _ := s.Status("b"); st.State != "downloading" {
		t.Fatalf("%+v", st)
	}
}
