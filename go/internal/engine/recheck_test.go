//go:build cgo

package engine

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/clients"
)

// A torrent stopped on an error is checked by qBittorrent before it is given up, but not when its files are out of sight.
func TestATorrentIsCheckedBeforeItIsGivenUp(t *testing.T) {
	c, dir := newTestCtx(t)
	asked := 0
	qb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "torrents/recheck") {
			asked++
		}
		fmt.Fprint(w, "Ok.")
	}))
	defer qb.Close()
	q := clients.NewQBit(qb.URL, "u", "p")
	here := filepath.Join(dir, "film.mkv")
	_ = os.WriteFile(here, []byte("x"), 0o600)
	for _, x := range []struct {
		t    clients.Torrent
		want bool
	}{{clients.Torrent{Hash: "a", State: "error", Progress: 0.4}, true}, {clients.Torrent{Hash: "a", State: "error"}, false},
		{clients.Torrent{Hash: "a", State: "missingFiles", Progress: 0.4, ContentPath: "/nowhere/film.mkv"}, false}, {clients.Torrent{Hash: "a", State: "missingFiles", Progress: 0.4, ContentPath: here}, true}} {
		if got := c.recheck("", q, &x.t); got != x.want {
			t.Errorf("%+v: %v", x.t, got)
		}
	}
	if asked != 2 {
		t.Error(asked)
	}
}
