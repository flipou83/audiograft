package clients

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// "Prowlarr: 400 Bad Request for url: ..." (220 times on 23 December) hid the reason that Prowlarr gives.
func TestProwlarrSaysWhy(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		_, _ = w.Write([]byte(`{"message":"Search failed due to all selected indexers being unavailable","content":null}`))
	}))
	defer srv.Close()
	_, err := NewProwlarr(srv.URL, "k").SearchOne(1, "x", false, 10, time.Second)
	if err == nil || !strings.Contains(err.Error(), "being unavailable") || strings.Contains(err.Error(), "url") {
		t.Fatal(err)
	}
}
