package web

import (
	"bytes"
	"compress/gzip"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"
)

// pageFiles serves the page. Its files are compressed once and kept in memory (180 KB travel instead of 780), and those
// whose name changes with their content (assets/) are kept by the browser for good.
func pageFiles() http.Handler {
	sub, _ := fs.Sub(uiFS, "ui")
	type file struct {
		raw, small []byte
		kind       string
	}
	var mu sync.Mutex
	kept := map[string]*file{}
	load := func(name string) *file {
		mu.Lock()
		defer mu.Unlock()
		if f, ok := kept[name]; ok {
			return f
		}
		b, err := fs.ReadFile(sub, name)
		if err != nil {
			return nil // (not remembered: names come from outside)
		}
		f := &file{raw: b, kind: mime.TypeByExtension(path.Ext(name))}
		if f.kind == "" {
			f.kind = http.DetectContentType(b)
		}
		if strings.HasPrefix(f.kind, "text/") || strings.Contains(f.kind, "javascript") || strings.Contains(f.kind, "json") || strings.Contains(f.kind, "svg") {
			var z bytes.Buffer
			w, _ := gzip.NewWriterLevel(&z, gzip.BestCompression)
			_, _ = w.Write(b)
			_ = w.Close()
			if z.Len() < len(b) {
				f.small = z.Bytes()
			}
		}
		kept[name] = f
		return f
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			http.NotFound(w, r)
			return
		}
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		f := (*file)(nil)
		if name != "" && fs.ValidPath(name) {
			f = load(name)
		}
		if f == nil {
			if strings.HasPrefix(name, "assets/") { // a page of an older version: an answer in HTML would be read as code
				http.NotFound(w, r)
				return
			}
			name = "index.html"
			if f = load(name); f == nil {
				http.NotFound(w, r)
				return
			}
		}
		h := w.Header()
		h.Set("Content-Type", f.kind)
		h.Set("Vary", "Accept-Encoding")
		h.Set("X-Content-Type-Options", "nosniff")
		if strings.HasPrefix(name, "assets/") {
			h.Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			h.Set("Cache-Control", "no-cache")
		}
		b := f.raw
		if f.small != nil && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			h.Set("Content-Encoding", "gzip")
			b = f.small
		}
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(b))
	})
}

// pageFile is the name of the file that holds the page given now. A page that finds another name in its own address is an
// old one.
var pageFile = sync.OnceValue(func() string {
	if l, _ := fs.Glob(uiFS, "ui/assets/App-*.js"); len(l) == 1 {
		return path.Base(l[0])
	}
	return ""
})
