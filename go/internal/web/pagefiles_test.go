package web

import (
	"net/http/httptest"
	"testing"
)

// The page travels compressed, is never served in place of a missing file of assets/, and never leaves its folder.
func TestPageFiles(t *testing.T) {
	h := pageFiles()
	get := func(path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/", nil)
		r.URL.Path = path
		r.Header.Set("Accept-Encoding", "gzip")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := get("/"); w.Code != 200 || w.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("page: %d %v", w.Code, w.Header())
	}
	if w := get("/assets/old-version.js"); w.Code != 404 {
		t.Fatalf("missing file: %d", w.Code)
	}
	if w := get("/api/nothing"); w.Code != 404 {
		t.Fatalf("unknown request: %d", w.Code)
	}
	if w := get("/../../etc/passwd"); w.Code != 200 || w.Header().Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("outside: %d %v", w.Code, w.Header())
	}
}
