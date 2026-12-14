package tools

import (
	"crypto/md5"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/media"
)

func TestUseDropsABrokenUpdatedCopy(t *testing.T) {
	dir := t.TempDir()
	bin := Dir(dir)
	_ = os.WriteFile(filepath.Join(bin, "ffprobe"), []byte("#!/bin/sh\nexit 1\n"), 0o755)
	_ = os.WriteFile(filepath.Join(bin, "ffmpeg"), []byte("#!/bin/sh\necho ffmpeg version 9\n"), 0o755)
	Use(dir)
	if exists(filepath.Join(bin, "ffprobe")) || !exists(filepath.Join(bin, "ffmpeg")) {
		t.Fatal("only the broken copy must be removed")
	}
	if media.ToolDir != bin {
		t.Fatal("media must look in the updated folder first")
	}
	if v := Version("ffmpeg"); !strings.Contains(v, "ffmpeg version 9") || !strings.Contains(v, "updated copy") {
		t.Fatalf("%q", v)
	}
	media.ToolDir = ""
}

func TestUpdateFFmpegVerifiesTheChecksumAndInstalls(t *testing.T) {
	if _, err := exec.LookPath("tar"); err != nil {
		t.Skip("no tar")
	}
	work := t.TempDir()
	root := filepath.Join(work, "ffmpeg-7-static")
	_ = os.MkdirAll(root, 0o755)
	for _, n := range []string{"ffmpeg", "ffprobe"} {
		_ = os.WriteFile(filepath.Join(root, n), []byte("#!/bin/sh\necho "+n+" version 7\n"), 0o755)
	}
	arc := filepath.Join(work, "a.tar.xz")
	if out, err := exec.Command("tar", "-cJf", arc, "-C", work, "ffmpeg-7-static").CombinedOutput(); err != nil {
		t.Skipf("cannot make an xz archive: %v %s", err, out)
	}
	data, _ := os.ReadFile(arc)
	sum := md5.Sum(data)
	good := hex.EncodeToString(sum[:])
	for _, tc := range []struct {
		md5  string
		want bool
	}{{good, true}, {strings.Repeat("0", 32), false}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, ".md5") {
				_, _ = w.Write([]byte(tc.md5 + "  file\n"))
				return
			}
			_, _ = w.Write(data)
		}))
		FFmpegURL = srv.URL + "/f-%s.tar.xz"
		cfg := t.TempDir()
		msg, err := UpdateFFmpeg(cfg)
		if (err == nil) != tc.want {
			t.Fatalf("md5 %s: err=%v msg=%s", tc.md5[:4], err, msg)
		}
		if tc.want {
			if !exists(filepath.Join(cfg, "bin", "ffmpeg")) {
				t.Fatal("ffmpeg not installed")
			}
			if m, _ := UpdateFFmpeg(cfg); !strings.Contains(m, "already up to date") {
				t.Fatalf("second call: %s", m)
			}
		} else if exists(filepath.Join(cfg, "bin", "ffmpeg")) {
			t.Fatal("a bad download must install nothing")
		}
		srv.Close()
	}
}
