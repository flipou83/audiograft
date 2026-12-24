// Package tools finds ffmpeg / ffprobe / mkvmerge / mediainfo and keeps them up to date inside the container.
package tools

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/flipou83/audiograft/internal/media"
)

// FFmpegURL is the static build (amd64 / arm64). Tests replace it.
var FFmpegURL = "https://johnvansickle.com/ffmpeg/releases/ffmpeg-release-%s-static.tar.xz"

// Dir is the folder (in the config volume) where updated copies are kept; media.ToolDir points to it.
func Dir(configDir string) string {
	d := filepath.Join(configDir, "bin")
	_ = os.MkdirAll(d, 0o755)
	return d
}

func works(path string) bool {
	out, err := exec.Command(path, "-version").CombinedOutput()
	return err == nil && strings.TrimSpace(string(out)) != ""
}

// Use makes the program prefer our updated copies, but only those that start (a broken download must not hide the
// system's copy). Call it at start-up and after an update.
func Use(configDir string) {
	d := Dir(configDir)
	for _, n := range []string{"ffmpeg", "ffprobe"} {
		if p := filepath.Join(d, n); exists(p) && !works(p) {
			_ = os.Remove(p)
		}
	}
	media.ToolDir = d
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// Version is the first line of a tool's version text, or "missing (…)".
func Version(name string) string {
	path := media.Exe(name)
	if _, err := exec.LookPath(path); err != nil && !filepath.IsAbs(path) {
		return "missing (" + name + " is not installed)"
	}
	flag := map[string]string{"mediainfo": "--Version", "ffmpeg": "-version", "ffprobe": "-version"}[name]
	if flag == "" {
		flag = "--version"
	}
	out, err := exec.Command(path, flag).CombinedOutput()
	line := strings.TrimSpace(strings.SplitN(strings.TrimSpace(string(out)), "\n", 2)[0])
	if len(line) > 80 {
		line = line[:80]
	}
	if err != nil && line == "" {
		return fmt.Sprintf("error: %s failed: %v", path, err)
	}
	if line == "" {
		return "error: " + path + " printed nothing"
	}
	if media.ToolDir != "" && strings.HasPrefix(path, media.ToolDir) {
		line += " (updated copy)"
	}
	return line
}

// Versions of every tool.
func Versions() map[string]string {
	out := map[string]string{}
	for _, n := range []string{"ffmpeg", "ffprobe", "mkvmerge", "mediainfo"} {
		out[n] = Version(n)
	}
	return out
}

func httpGet(url string, timeout time.Duration) (*http.Response, error) {
	return (&http.Client{Timeout: timeout}).Get(url)
}

// UpdateFFmpeg downloads a recent static ffmpeg/ffprobe build into Dir (checked by its published MD5).
func UpdateFFmpeg(configDir string) (string, error) {
	arch := map[string]string{"amd64": "amd64", "arm64": "arm64"}[runtime.GOARCH]
	if arch == "" {
		return "ffmpeg: no static build for " + runtime.GOARCH + ", using the system one", nil
	}
	url := fmt.Sprintf(FFmpegURL, arch)
	d := Dir(configDir)
	r, err := httpGet(url+".md5", 30*time.Second)
	if err != nil {
		return "", err
	}
	b, _ := io.ReadAll(r.Body)
	r.Body.Close()
	f := strings.Fields(string(b))
	if r.StatusCode != 200 || len(f) == 0 {
		return "", fmt.Errorf("could not read the published checksum (HTTP %d)", r.StatusCode)
	}
	remote, stamp := f[0], filepath.Join(d, "ffmpeg.md5")
	if old, _ := os.ReadFile(stamp); strings.TrimSpace(string(old)) == remote && exists(filepath.Join(d, "ffmpeg")) {
		return "ffmpeg: already up to date", nil
	}
	tmp, err := os.CreateTemp(d, "dl-*.tar.xz")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	resp, err := httpGet(url, 30*time.Minute)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("download failed (HTTP %d)", resp.StatusCode)
	}
	h := md5.New()
	if _, err := io.Copy(io.MultiWriter(tmp, h), resp.Body); err != nil {
		return "", err
	}
	tmp.Close()
	if hex.EncodeToString(h.Sum(nil)) != remote {
		return "", fmt.Errorf("ffmpeg download checksum mismatch")
	}
	// only the two programs we want are taken out of the archive, whatever paths it contains
	ex := filepath.Join(d, "extract")
	_ = os.RemoveAll(ex)
	_ = os.MkdirAll(ex, 0o755)
	defer os.RemoveAll(ex)
	if out, err := exec.Command("tar", "-xJf", tmp.Name(), "-C", ex, "--wildcards", "*/ffmpeg", "*/ffprobe", "--strip-components=1").CombinedOutput(); err != nil {
		return "", fmt.Errorf("cannot unpack: %v %s", err, strings.TrimSpace(string(out)))
	}
	for _, n := range []string{"ffmpeg", "ffprobe"} {
		src := filepath.Join(ex, n)
		if !exists(src) {
			return "", fmt.Errorf("%s is not in the archive", n)
		}
		if !works(src) {
			return "", fmt.Errorf("the downloaded %s does not start", n)
		}
		_ = os.Chmod(src, 0o755)
		if err := os.Rename(src, filepath.Join(d, n)); err != nil {
			return "", err
		}
	}
	_ = os.WriteFile(stamp, []byte(remote), 0o644)
	return "ffmpeg: updated to the latest static build", nil
}

// UpdateMKVToolNix upgrades through apt (only as root, with apt available).
func UpdateMKVToolNix() (string, error) {
	if os.Geteuid() != 0 {
		return "MKVToolNix: automatic update needs root + apt (skipped)", nil
	}
	if _, err := exec.LookPath("apt-get"); err != nil {
		return "MKVToolNix: automatic update needs root + apt (skipped)", nil
	}
	for _, c := range [][]string{{"apt-get", "update", "-qq"}, {"apt-get", "install", "-y", "-qq", "--only-upgrade", "mkvtoolnix", "mediainfo"}} {
		if out, err := exec.Command(c[0], c[1:]...).CombinedOutput(); err != nil {
			s := strings.TrimSpace(string(out))
			if len(s) > 200 {
				s = s[:200]
			}
			return "MKVToolNix: update failed (" + s + ")", nil
		}
	}
	return "MKVToolNix / MediaInfo: update check done", nil
}

// GPUDriver installs the video driver of Intel chips when it is missing (images built before 1.83). Needs root and apt.
func GPUDriver() {
	if runtime.GOARCH != "amd64" || os.Geteuid() != 0 || exists("/usr/lib/x86_64-linux-gnu/dri/iHD_drv_video.so") {
		return
	}
	if _, err := exec.LookPath("apt-get"); err != nil {
		return
	}
	updating.Lock()
	defer updating.Unlock()
	for _, c := range [][]string{{"apt-get", "update", "-qq"}, {"apt-get", "install", "-y", "-qq", "--no-install-recommends", "intel-media-va-driver"}} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		err := exec.CommandContext(ctx, c[0], c[1:]...).Run()
		cancel()
		if err != nil {
			return // the check says by itself that the chip does not answer
		}
	}
}

// one update at a time: the weekly one and the button on the page share the same working folder
var updating sync.Mutex

// UpdateAll updates every tool; one message per tool.
func UpdateAll(configDir string) []string {
	updating.Lock()
	defer updating.Unlock()
	var msgs []string
	if m, err := UpdateFFmpeg(configDir); err != nil {
		msgs = append(msgs, "update ffmpeg: failed ("+err.Error()+")")
	} else {
		msgs = append(msgs, m)
	}
	if m, err := UpdateMKVToolNix(); err != nil {
		msgs = append(msgs, "update mkvtoolnix: failed ("+err.Error()+")")
	} else {
		msgs = append(msgs, m)
	}
	Use(configDir)
	b, _ := json.Marshal(LastCheck{At: float64(time.Now().Unix()), Messages: msgs})
	_ = os.WriteFile(filepath.Join(Dir(configDir), "last-check.json"), b, 0o644)
	return msgs
}

// LastCheck is when the tools were last compared with the published versions, and what came of it.
type LastCheck struct {
	At       float64  `json:"at"` // 0 = never
	Messages []string `json:"messages"`
	Running  bool     `json:"running"`
}

// Last reads it.
func Last(configDir string) (l LastCheck) {
	b, _ := os.ReadFile(filepath.Join(Dir(configDir), "last-check.json"))
	_ = json.Unmarshal(b, &l)
	if updating.TryLock() {
		updating.Unlock()
	} else {
		l.Running = true
	}
	return l
}

// KeepRecent checks the tools once a day, whatever the restarts, and only while no file is being assembled.
func KeepRecent(configDir string, busy func() bool) {
	time.Sleep(10 * time.Minute)
	for {
		if time.Since(time.Unix(int64(Last(configDir).At), 0)) > 24*time.Hour && !busy() {
			for _, m := range UpdateAll(configDir) {
				log.Print("tools: ", m)
			}
		}
		time.Sleep(15 * time.Minute)
	}
}
