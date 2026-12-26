//go:build cgo

package web

import (
	"bytes"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/flipou83/audiograft/internal/config"
)

// The pictures the owner puts in place of the names of the formats. The page cuts and shrinks them before sending them:
// only small PNG files get here, one per format, kept in /config/logos as <format>.<light|dark>.png (what the drawing is made
// of, so that the page puts the contrary behind it).
var logoKeys = []string{"2160p", "1080p", "720p", "av1", "hevc", "h264", "dv_hdr10plus", "dv", "hdr10plus", "hdr10", "sdr",
	"atmos", "truehd_atmos", "ddp_atmos", "truehd", "ddp", "ac3", "dts_x", "dtshd_ma", "dtshd_hra", "dts", "flac", "aac", "opus"}

const maxLogo = 300 << 10

func (s *Server) logoDir() string { return filepath.Join(config.Dir(), "logos") }

// logoFile is the file of a format and what it is made of ("" = none).
func (s *Server) logoFile(key string) (path, tone string) {
	if !slices.Contains(logoKeys, key) {
		return "", ""
	}
	for _, tone := range []string{"light", "dark"} {
		p := filepath.Join(s.logoDir(), key+"."+tone+".png")
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			return p, tone
		}
	}
	return "", ""
}

// getLogos answers GET /api/logos: the formats that have a picture, and what it is made of.
func (s *Server) getLogos(w http.ResponseWriter, _ *http.Request) {
	out := map[string]any{}
	for _, k := range logoKeys {
		if p, tone := s.logoFile(k); p != "" {
			st, err := os.Stat(p)
			if err == nil {
				out[k] = map[string]any{"tone": tone, "rev": st.ModTime().Unix()}
			}
		}
	}
	writeJSON(w, 200, out)
}

// getLogo answers GET /api/logos/{key}.
func (s *Server) getLogo(w http.ResponseWriter, r *http.Request) {
	p, _ := s.logoFile(r.PathValue("key"))
	if p == "" {
		bad(w, 404, "no picture")
		return
	}
	b, err := os.ReadFile(p)
	if err != nil {
		bad(w, 404, "no picture")
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "max-age=86400")
	_, _ = w.Write(b)
}

// postLogo answers POST /api/logos/{key}?tone=light|dark: the body is the picture.
func (s *Server) postLogo(w http.ResponseWriter, r *http.Request) {
	key, tone := r.PathValue("key"), r.URL.Query().Get("tone")
	if !slices.Contains(logoKeys, key) || (tone != "light" && tone != "dark") {
		bad(w, 400, "unknown format")
		return
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, maxLogo+1))
	if err != nil || len(b) > maxLogo {
		bad(w, 400, "this picture is too heavy")
		return
	}
	if c, err := png.DecodeConfig(bytes.NewReader(b)); err != nil || c.Width > 1200 || c.Height > 400 {
		bad(w, 400, "this is not a picture that can be used")
		return
	}
	if err := os.MkdirAll(s.logoDir(), 0o755); err != nil {
		bad(w, 500, err.Error())
		return
	}
	to := filepath.Join(s.logoDir(), key+"."+tone+".png")
	err = os.WriteFile(to+".part", b, 0o644)
	if err == nil {
		err = os.Rename(to+".part", to)
	}
	if err != nil {
		bad(w, 500, err.Error())
		return
	}
	_ = os.Remove(filepath.Join(s.logoDir(), key+"."+map[string]string{"light": "dark", "dark": "light"}[tone]+".png"))
	s.getLogos(w, r)
}

// deleteLogo answers DELETE /api/logos/{key}: the name of the format comes back.
func (s *Server) deleteLogo(w http.ResponseWriter, r *http.Request) {
	if p, _ := s.logoFile(r.PathValue("key")); p != "" && strings.HasPrefix(p, s.logoDir()) {
		if err := os.Remove(p); err != nil {
			bad(w, 500, err.Error())
			return
		}
	}
	s.getLogos(w, r)
}
