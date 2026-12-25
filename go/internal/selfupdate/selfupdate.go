// Package selfupdate lets the program replace itself from the page, without touching the Docker container.
//
// The build on GitHub publishes the finished program (page included) as a file of a release called "latest-build".
// "Update" downloads it into /config/code, checks that it starts, then restarts into it. At every start the image's
// program looks for such a copy and hands over to it, as long as it was made for the same image (the file BASE):
// recreating the container with a newer image therefore never leaves an old copy running.
package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Repo, Tag and API can be changed by tests.
var (
	Repo = "flipou83/audiograft"
	Tag  = "latest-build"
	API  = "https://api.github.com"
)

// Error means the update could not be done; nothing was changed.
type Error struct{ Msg string }

func (e *Error) Error() string { return e.Msg }

func fail(f string, a ...any) error { return &Error{fmt.Sprintf(f, a...)} }

// EnvOverlay is set when the running program is the downloaded copy (so it does not hand over again).
const EnvOverlay = "AUDIOGRAFT_OVERLAY"

// EnvImageBin is the path of the program built into the image (to restart through it).
const EnvImageBin = "AUDIOGRAFT_IMAGE_BIN"

// AssetName is the file of the release for this machine.
func AssetName() string { return "audiograft-linux-" + runtime.GOARCH }

// Dir is where the downloaded program is kept.
func Dir(configDir string) string { return filepath.Join(configDir, "code") }

// Bin is the downloaded program.
func Bin(configDir string) string { return filepath.Join(Dir(configDir), "audiograft") }

// HasOverlay says whether a downloaded program is in place.
func HasOverlay(configDir string) bool { _, err := os.Stat(Bin(configDir)); return err == nil }

type release struct {
	Name   string `json:"name"`
	Body   string `json:"body"`
	Assets []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
		Size int64  `json:"size"`
		// Digest is GitHub's own fingerprint of the file ("sha256:...").
		Digest string `json:"digest"`
	} `json:"assets"`
}

func get(url string, timeout time.Duration) (*http.Response, error) {
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("User-Agent", "audiograft-selfupdate")
	req.Header.Set("Accept", "application/vnd.github+json")
	return (&http.Client{Timeout: timeout}).Do(req)
}

func latest() (*release, error) {
	resp, err := get(fmt.Sprintf("%s/repos/%s/releases/tags/%s", API, Repo, Tag), 20*time.Second)
	if err != nil {
		return nil, fail("Could not reach GitHub: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 {
		return nil, fail("GitHub has no published build yet (wait for the green check in GitHub Actions)")
	}
	if resp.StatusCode != 200 {
		return nil, fail("GitHub answered HTTP %d", resp.StatusCode)
	}
	var r release
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, fail("GitHub's answer is unreadable: %v", err)
	}
	return &r, nil
}

// Info is the answer of Check.
type Info struct {
	Running   string `json:"running"`
	Published string `json:"published,omitempty"`
	Newer     bool   `json:"newer"`
	Overlay   bool   `json:"overlay"`
	Error     string `json:"error,omitempty"`
}

// Check compares the running version with the published one (read-only).
func Check(running, configDir string) Info {
	out := Info{Running: running, Overlay: HasOverlay(configDir)}
	r, err := latest()
	if err != nil {
		out.Error = err.Error()
		return out
	}
	out.Published = strings.TrimSpace(r.Name)
	out.Newer = out.Published != "" && out.Published != running && !older(out.Published, running)
	return out
}

// older says whether version a comes before version b ("1.85" before "1.86-abc1234"). Two builds can finish in the wrong
// order on GitHub: the program never goes back by itself. Names that are not numbers are never "older".
func older(a, b string) bool {
	x, okX := numbers(a)
	y, okY := numbers(b)
	if !okX || !okY {
		return false
	}
	return x[0] < y[0] || (x[0] == y[0] && x[1] < y[1])
}

var versionRx = regexp.MustCompile(`^(\d{1,3})\.(\d{1,4})(?:-|$)`)

func numbers(v string) (n [2]int, ok bool) {
	m := versionRx.FindStringSubmatch(v)
	if m == nil {
		return n, false
	}
	n[0], _ = strconv.Atoi(m[1])
	n[1], _ = strconv.Atoi(m[2])
	return n, true
}

// Install downloads the published program, checks it starts and reports the version it announces, then puts it in
// place. builtIn is the version built into the image (kept in BASE). It does not restart.
func Install(configDir, builtIn string) (string, error) {
	r, err := latest()
	if err != nil {
		return "", err
	}
	url, digest, size := "", "", int64(0)
	for _, a := range r.Assets {
		if a.Name == AssetName() {
			url, digest, size = a.URL, a.Digest, a.Size
		}
	}
	if url == "" {
		return "", fail("The published build has no file for this machine (%s)", AssetName())
	}
	dir := Dir(configDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fail("Cannot write in %s: %v", dir, err)
	}
	tmp := filepath.Join(dir, "audiograft.new")
	defer os.Remove(tmp)
	resp, err := get(url, 5*time.Minute)
	if err != nil {
		return "", fail("Could not download from GitHub: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fail("GitHub answered HTTP %d for the download", resp.StatusCode)
	}
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return "", fail("Cannot write the download: %v", err)
	}
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, sum), resp.Body)
	if err != nil {
		f.Close()
		return "", fail("The download was interrupted: %v", err)
	}
	if size > 0 && n != size || strings.HasPrefix(digest, "sha256:") && digest != "sha256:"+hex.EncodeToString(sum.Sum(nil)) {
		f.Close()
		return "", fail("The downloaded file is not the published one, nothing was changed")
	}
	err = f.Sync() // a power cut must not leave half a program under the final name
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return "", fail("Cannot write the download: %v", err)
	}
	version := versionOf(tmp)
	if version == "" {
		return "", fail("The new program does not start, nothing was changed")
	}
	if want := strings.TrimSpace(r.Name); want != "" && version != want {
		return "", fail("The new program says it is version %s, not %s: nothing was changed", version, want)
	}
	base := filepath.Join(dir, "BASE")
	if b, _ := os.ReadFile(base); string(b) != builtIn { // (written for nothing on a full disk, it would be emptied)
		if err := os.WriteFile(base, []byte(builtIn), 0o644); err != nil {
			return "", err
		}
	}
	bin := Bin(configDir)
	_ = os.Remove(bin + ".old")
	if _, err := os.Stat(bin); err == nil {
		_ = os.Rename(bin, bin+".old")
	}
	if err := os.Rename(tmp, bin); err != nil {
		return "", fail("Cannot put the new program in place: %v", err)
	}
	_ = os.Remove(bootFile(configDir)) // the starts counted so far were those of the program before
	_ = os.Remove(refusedFile(configDir))
	return version, nil
}

// Reset removes the downloaded program: the image's own version runs again at the next start.
func Reset(configDir string) { _ = os.RemoveAll(Dir(configDir)) }

// HandOver is called first thing at start-up. When a downloaded program made for this image exists, it replaces the
// running process (same container, same PID). A downloaded program made for an OLDER image is deleted. Returns only
// when nothing was handed over.
func HandOver(configDir, builtIn string) {
	if os.Getenv(EnvOverlay) == "1" {
		return
	}
	base, _ := os.ReadFile(filepath.Join(Dir(configDir), "BASE"))
	if strings.TrimSpace(string(base)) != builtIn {
		Reset(configDir) // the image is newer than the copy: the image wins
		return
	}
	if !HasOverlay(configDir) {
		return
	}
	// a downloaded program that keeps stopping before it has run a few minutes is put aside: the previous one (or the
	// image's own) runs instead, so a bad update can never leave the software dead while nobody is there to fix it
	if n := bootCount(configDir); n >= 3 {
		bin := Bin(configDir)
		_ = os.WriteFile(refusedFile(configDir), []byte(versionOf(bin)), 0o644)
		_ = os.Remove(bootFile(configDir))
		_ = os.Remove(bin)
		if os.Rename(bin+".old", bin) != nil {
			return // no previous one: the image's own
		}
	}
	_ = os.WriteFile(bootFile(configDir), []byte(fmt.Sprint(bootCount(configDir)+1)), 0o644)
	self, err := os.Executable()
	if err != nil {
		return
	}
	env := append(os.Environ(), EnvOverlay+"=1", EnvImageBin+"="+self)
	_ = syscall.Exec(Bin(configDir), os.Args, env) // only returns on failure: carry on with the image's program
}

// Restart starts again in the same process, through the image's program (which decides again what to run).
func Restart(delay time.Duration) {
	go func() {
		time.Sleep(delay)
		self := os.Getenv(EnvImageBin)
		if self == "" {
			var err error
			if self, err = os.Executable(); err != nil {
				return
			}
		}
		var env []string
		for _, e := range os.Environ() {
			if !strings.HasPrefix(e, EnvOverlay+"=") && !strings.HasPrefix(e, EnvImageBin+"=") {
				env = append(env, e)
			}
		}
		_ = syscall.Exec(self, os.Args, env)
	}()
}

func bootFile(configDir string) string { return filepath.Join(Dir(configDir), "BOOTS") }

func refusedFile(configDir string) string { return filepath.Join(Dir(configDir), "REFUSED") }

var versionTime = 30 * time.Second // replaced in tests

// versionOf asks a program its version ("" = it does not start, or never answers).
func versionOf(bin string) string {
	ctx, cancel := context.WithTimeout(context.Background(), versionTime)
	defer cancel()
	c := exec.CommandContext(ctx, bin, "-version")
	c.WaitDelay = time.Second
	out, err := c.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func bootCount(configDir string) int {
	b, err := os.ReadFile(bootFile(configDir))
	if err != nil {
		return 0
	}
	var n int
	_, _ = fmt.Sscan(strings.TrimSpace(string(b)), &n)
	return n
}

// MarkHealthy says the downloaded program has run long enough to be trusted (called a few minutes after the start).
func MarkHealthy(configDir string) { _ = os.Remove(bootFile(configDir)) }

// Refused is the version that was put aside after it kept stopping ("" = none).
func Refused(configDir string) string {
	b, _ := os.ReadFile(refusedFile(configDir))
	return strings.TrimSpace(string(b))
}

// AutoTried is the published version the automatic update installed last, so it never installs the same one twice.
func AutoTried(configDir string) string {
	b, _ := os.ReadFile(filepath.Join(configDir, "auto-update-tried"))
	return strings.TrimSpace(string(b))
}

// SetAutoTried remembers it.
func SetAutoTried(configDir, v string) {
	_ = os.WriteFile(filepath.Join(configDir, "auto-update-tried"), []byte(v), 0o644)
}
