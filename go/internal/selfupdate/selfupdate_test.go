package selfupdate

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func fakeGitHub(t *testing.T, script string) (*httptest.Server, *int) {
	hits := new(int)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*hits++
		switch r.URL.Path {
		case "/repos/o/r/releases/tags/latest-build":
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "2026-12-15-abc1234", "assets": []map[string]any{
				{"name": AssetName(), "browser_download_url": srv.URL + "/dl/bin"}}})
		case "/dl/bin":
			_, _ = w.Write([]byte(script))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	Repo, API = "o/r", srv.URL
	return srv, hits
}

func TestCheckInstallAndReset(t *testing.T) {
	dir := t.TempDir()
	fakeGitHub(t, "#!/bin/sh\necho 2026-12-15-abc1234\n")
	in := Check("2026-12-13-old", dir)
	if !in.Newer || in.Published != "2026-12-15-abc1234" || in.Overlay {
		t.Fatalf("%+v", in)
	}
	if Check("2026-12-15-abc1234", dir).Newer {
		t.Fatal("same version is not newer")
	}
	v, err := Install(dir, "image-1")
	if err != nil || v != "2026-12-15-abc1234" {
		t.Fatalf("%v %v", v, err)
	}
	if !HasOverlay(dir) {
		t.Fatal("not in place")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "code", "BASE")); string(b) != "image-1" {
		t.Fatalf("BASE %q", b)
	}
	Reset(dir)
	if HasOverlay(dir) {
		t.Fatal("reset failed")
	}
}

func TestInstallRefusesAProgramThatDoesNotStart(t *testing.T) {
	dir := t.TempDir()
	fakeGitHub(t, "#!/bin/sh\nexit 3\n")
	if _, err := Install(dir, "x"); err == nil {
		t.Fatal("a broken program must be refused")
	}
	if HasOverlay(dir) {
		t.Fatal("nothing must be installed")
	}
}

func TestHandOverDropsACopyMadeForAnOlderImage(t *testing.T) {
	dir := t.TempDir()
	fakeGitHub(t, "#!/bin/sh\necho 2026-12-15-abc1234\n")
	if _, err := Install(dir, "image-OLD"); err != nil {
		t.Fatal(err)
	}
	HandOver(dir, "image-NEW") // the image is newer: the copy is deleted, nothing is executed
	if HasOverlay(dir) {
		t.Fatal("the stale copy must be removed")
	}
}
