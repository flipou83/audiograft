//go:build cgo

package web

import (
	"bytes"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The owner's pictures: kept, given back, replaced, removed; and nothing else can be written there.
func TestTheOwnersLogos(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AUDIOGRAFT_CONFIG_DIR", dir)
	s, mux := &Server{}, http.NewServeMux()
	mux.HandleFunc("GET /api/logos", s.getLogos)
	mux.HandleFunc("GET /api/logos/{key}", s.getLogo)
	mux.HandleFunc("POST /api/logos/{key}", s.postLogo)
	mux.HandleFunc("DELETE /api/logos/{key}", s.deleteLogo)
	ask := func(method, path string, body []byte) (int, string) {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, bytes.NewReader(body)))
		return w.Code, w.Body.String()
	}
	pic := func(w, h int) []byte {
		var b bytes.Buffer
		_ = png.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, h)))
		return b.Bytes()
	}
	if c, b := ask("POST", "/api/logos/dv?tone=dark", pic(200, 96)); c != 200 || !strings.Contains(b, `"tone":"dark"`) {
		t.Fatal(c, b)
	}
	if c, b := ask("POST", "/api/logos/dv?tone=light", pic(100, 96)); c != 200 || strings.Contains(b, `"dark"`) {
		t.Fatal("the new one takes the place of the old one", c, b)
	}
	if c, b := ask("GET", "/api/logos/dv", nil); c != 200 || !strings.HasPrefix(b, "\x89PNG") {
		t.Fatal(c)
	}
	for path, body := range map[string][]byte{"/api/logos/..%2Fx?tone=dark": pic(9, 9), "/api/logos/other?tone=dark": pic(9, 9), "/api/logos/av1?tone=x": pic(9, 9),
		"/api/logos/av1?tone=dark": []byte("<svg onload=alert(1)>"), "/api/logos/hevc?tone=dark": pic(5000, 96), "/api/logos/h264?tone=dark": make([]byte, maxLogo+5)} {
		if c, _ := ask("POST", path, body); c < 400 {
			t.Errorf("%s was accepted", path)
		}
	}
	if c, b := ask("DELETE", "/api/logos/dv", nil); c != 200 || strings.TrimSpace(b) != "{}" {
		t.Fatal(c, b)
	}
	if l, _ := filepath.Glob(filepath.Join(dir, "logos", "*")); len(l) != 0 {
		t.Error("left behind:", l)
	}
	_ = os.Remove(dir)
}
