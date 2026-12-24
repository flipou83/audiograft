package tools

import (
	"archive/tar"
	"compress/bzip2"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// The language really spoken in a track is recognised on this machine by sherpa-onnx with OpenAI's smallest Whisper
// model: nothing is sent anywhere. Both archives are fixed versions, checked by their fingerprint before being used.

type archive struct {
	url, sum string
	files    map[string]string // name in the archive (its end) -> name kept
}

// ListenArchives are the two downloads. Tests replace them.
var ListenArchives = []archive{
	{"https://github.com/k2-fsa/sherpa-onnx/releases/download/v2.0.4/sherpa-onnx-v2.0.4-linux-x64-shared.tar.bz2",
		"941e4d2617bd6cc7a57c0b5db13d1066cecaf1972c500e885bbfd754d441f4d0",
		map[string]string{"/bin/sherpa-onnx-offline-language-identification": "listen", "/lib/libonnxruntime.so": "libonnxruntime.so"}},
	{"https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/sherpa-onnx-whisper-tiny.tar.bz2",
		"c46116994e539aa165266d96b325252728429c12535eb9d8b6a2b10f129e66b1",
		map[string]string{"/tiny-encoder.int8.onnx": "encoder.onnx", "/tiny-decoder.int8.onnx": "decoder.onnx"}},
}

func listenDir(configDir string) string { return filepath.Join(configDir, "bin", "listen") }

// ListenReady says whether the recogniser is there.
func ListenReady(configDir string) bool {
	b, _ := os.ReadFile(filepath.Join(listenDir(configDir), "ok"))
	return string(b) == listenStamp()
}

func listenStamp() string {
	s := ""
	for _, a := range ListenArchives {
		s += a.sum + "\n"
	}
	return s
}

// InstallListen downloads the recogniser when it is missing (160 MB once, 130 MB kept in the config folder).
func InstallListen(configDir string) error {
	if ListenReady(configDir) {
		return nil
	}
	if runtime.GOARCH != "amd64" {
		return fmt.Errorf("there is no language recogniser for %s", runtime.GOARCH)
	}
	updating.Lock()
	defer updating.Unlock()
	d := listenDir(configDir)
	if err := os.RemoveAll(d); err != nil {
		return err
	}
	if err := os.MkdirAll(d, 0o755); err != nil {
		return err
	}
	for _, a := range ListenArchives {
		if err := a.fetch(d); err != nil {
			_ = os.RemoveAll(d)
			return err
		}
	}
	return os.WriteFile(filepath.Join(d, "ok"), []byte(listenStamp()), 0o644)
}

func (a archive) fetch(dir string) error {
	resp, err := httpGet(a.url, 30*time.Minute)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("download failed (HTTP %d)", resp.StatusCode)
	}
	tmp, err := os.CreateTemp(dir, "dl-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, h), resp.Body); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != a.sum {
		return fmt.Errorf("the download is not the expected file: %s", path.Base(a.url))
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return err
	}
	left := len(a.files)
	for t := tar.NewReader(bzip2.NewReader(tmp)); left > 0; {
		e, err := t.Next()
		if err != nil {
			return fmt.Errorf("the archive is not complete: %w", err)
		}
		for end, name := range a.files { // only the files we know, under our own names, whatever paths it contains
			if e.Typeflag != tar.TypeReg || !strings.HasSuffix(e.Name, end) {
				continue
			}
			out, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
			if err != nil {
				return err
			}
			_, err = io.Copy(out, t)
			if e := out.Close(); err == nil {
				err = e
			}
			if err != nil {
				return err
			}
			left--
		}
	}
	return nil
}

// Listen gives the language of a short sound file (16 kHz, one channel, WAV), as a two-letter code.
func Listen(configDir, wav string) (string, error) {
	d := listenDir(configDir)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "nice", "-n", "15", filepath.Join(d, "listen"), "--whisper-encoder="+filepath.Join(d, "encoder.onnx"),
		"--whisper-decoder="+filepath.Join(d, "decoder.onnx"), "--num-threads=1", wav)
	cmd.Env = append(os.Environ(), "LD_LIBRARY_PATH="+d)
	out, err := cmd.CombinedOutput()
	l := strings.Split(strings.TrimSpace(string(out)), "\n")
	last := strings.TrimSpace(l[len(l)-1])
	if err != nil {
		return "", fmt.Errorf("the language recogniser failed: %v", err)
	}
	if len(last) < 2 || len(last) > 3 || strings.ToLower(last) != last {
		return "", fmt.Errorf("the language recogniser gave no language")
	}
	return last, nil
}
