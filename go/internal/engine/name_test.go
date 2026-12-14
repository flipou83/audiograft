package engine

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
)

func TestSplitGroup(t *testing.T) {
	s, g := splitGroup("Movie.2020.1080p.WEB-DL.DDP5.1.x265-SM737")
	if s != "Movie.2020.1080p.WEB-DL.DDP5.1.x265" || g != "SM737" {
		t.Fatal(s, g)
	}
	if _, g := splitGroup("Movie 2020"); g != "" {
		t.Fatal("no group expected")
	}
}

func TestTdarrRequeueClearsThenScans(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		calls = append(calls, r.URL.Path+" "+string(b))
	}))
	defer srv.Close()
	c, _ := newTestCtx(t)
	c.tdarrRequeue("k", config.Map{"tdarr": config.Map{"url": srv.URL}}, "lib1", "/m/Old.mkv", "/m/New.mkv")
	if len(calls) != 3 || !strings.Contains(calls[0], "removeOne") || !strings.Contains(calls[0], "/m/New.mkv") ||
		!strings.Contains(calls[1], "/m/Old.mkv") || !strings.Contains(calls[2], "scan-files") {
		t.Fatal(calls)
	}
}
