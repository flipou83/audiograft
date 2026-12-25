package web

import (
	"compress/gzip"
	"net/http"
	"strings"
	"sync"
)

// smaller compresses the answers: a list of files goes from 65 kB to 4 kB, which is felt on a phone. Only the JSON ones,
// from 1 kB up; a live stream or a picture goes through as it is.
func smaller(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api/events" || r.Method == http.MethodHead || !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			next.ServeHTTP(w, r)
			return
		}
		z := &zipped{ResponseWriter: w}
		defer z.end()
		next.ServeHTTP(z, r)
	})
}

const worthZipping = 1024

var zips = sync.Pool{New: func() any { w, _ := gzip.NewWriterLevel(nil, gzip.BestSpeed); return w }}

// zipped keeps the first bytes until it is known whether the answer is worth compressing.
type zipped struct {
	http.ResponseWriter
	code int
	wait []byte
	z    *gzip.Writer
	sent bool
}

func (z *zipped) WriteHeader(code int) {
	if z.code == 0 {
		z.code = code
	}
}

func (z *zipped) Write(b []byte) (int, error) {
	if z.code == 0 {
		z.code = http.StatusOK
	}
	h := z.Header()
	if !z.sent && (!strings.HasPrefix(h.Get("Content-Type"), "application/json") || h.Get("Content-Encoding") != "") {
		z.plain()
	}
	switch {
	case z.z != nil:
		return z.z.Write(b)
	case z.sent:
		return z.ResponseWriter.Write(b)
	}
	z.wait = append(z.wait, b...)
	if len(z.wait) < worthZipping {
		return len(b), nil
	}
	h.Set("Content-Encoding", "gzip")
	h.Add("Vary", "Accept-Encoding")
	h.Del("Content-Length")
	z.ResponseWriter.WriteHeader(z.code)
	z.sent = true
	z.z = zips.Get().(*gzip.Writer)
	z.z.Reset(z.ResponseWriter)
	_, err := z.z.Write(z.wait)
	z.wait = nil
	return len(b), err
}

// plain sends what was kept, as it is.
func (z *zipped) plain() {
	if z.sent {
		return
	}
	z.sent = true
	if z.code == 0 {
		z.code = http.StatusOK
	}
	z.ResponseWriter.WriteHeader(z.code)
	if len(z.wait) > 0 {
		_, _ = z.ResponseWriter.Write(z.wait)
		z.wait = nil
	}
}

func (z *zipped) end() {
	z.plain()
	if z.z != nil {
		_ = z.z.Close()
		zips.Put(z.z)
		z.z = nil
	}
}

func (z *zipped) Flush() {
	z.plain()
	if z.z != nil {
		_ = z.z.Flush()
	}
	if f, ok := z.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (z *zipped) Unwrap() http.ResponseWriter { return z.ResponseWriter }
