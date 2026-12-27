//go:build cgo

package engine

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/mux"
	"github.com/flipou83/audiograft/internal/planner"
)

// A Prophet, 25 and 26 December 2026: two posters of the type "image/jpg", taken out as they should be, made the new file
// look incomplete: ffmpeg counts them as attachments, not as pictures.
func TestThePostersOfARareType(t *testing.T) {
	if _, err := exec.LookPath("mkvmerge"); err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	do := func(name string, a ...string) {
		t.Helper()
		if out, err := exec.Command(name, a...).CombinedOutput(); err != nil {
			t.Fatal(name, err, string(out))
		}
	}
	v, pic, font, src, out := filepath.Join(dir, "v.mkv"), filepath.Join(dir, "c.png"), filepath.Join(dir, "f.ttf"), filepath.Join(dir, "s.mkv"), filepath.Join(dir, "o.mkv")
	do("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=d=1:s=64x64", "-c:v", "libx264", v)
	do("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=d=1:s=64x64", "-frames:v", "1", pic)
	if err := os.WriteFile(font, []byte("font"), 0o644); err != nil {
		t.Fatal(err)
	}
	do("mkvmerge", "-q", "-o", src, "--attachment-mime-type", "image/jpg", "--attach-file", pic, "--attachment-mime-type", "image/webp", "--attach-file", pic,
		"--attachment-mime-type", "image/png", "--attach-file", pic, "--attachment-mime-type", "font/ttf", "--attach-file", font, v)
	was, err := media.Probe(src, media.DefaultOptions)
	if err != nil {
		t.Fatal(err)
	}
	cl, err := mux.PlanClean(src, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := mux.BuildCommand(mux.Spec{Out: out, Base: src, KeepAll: true, Clean: cl})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = mux.Run(cmd, nil); err != nil {
		t.Fatal(err)
	}
	now, err := media.Probe(out, media.DefaultOptions)
	if err != nil {
		t.Fatal(err)
	}
	posters, attached := cl.Left(was.NCover, was.NAttach)
	if was.NAttach != 3 || now.NAttach != 1 || posters != now.NCover || attached != now.NAttach {
		t.Fatalf("expected %d posters and %d attachments, found %d and %d (before: %d and %d)", posters, attached, now.NCover, now.NAttach, was.NCover, was.NAttach)
	}
}

// All About Eve, 26 December 2026: SABnzbd refused a disc for a forbidden file it holds, and 46 GB of the same disc were
// taken again from another indexer, to end the same way.
func TestTheSameForbiddenFileTwice(t *testing.T) {
	c, _ := newTestCtx(t)
	of := func(id, title string, gb float64) *Cand {
		return &Cand{S: &planner.Source{ID: id, Title: title, SizeGB: gb}}
	}
	disc := "Eve.1950.1080p.MEX.Blu-ray.AVC.DTS-HD.MA.5.1-CtrlHD"
	w := &improving{c: c, key: "radarr-1", failed: map[string]bool{}}
	w.cands = []*Cand{of("a", disc, 46.4), of("b", "Eve 1950 1080p MEX Blu-ray AVC DTS-HD MA 5.1-CtrlHD", 46), of("c", disc, 20), of("d", "Eve.1950.1080p.BluRay.FLAC-SPiRiT", 18)}
	w.giveUpOn(&planner.Combo{}, "a", w.cands[0], "SABnzbd: Aborted, unwanted extension detected")
	if !w.failed["a"] || !w.failed["b"] || w.failed["c"] || w.failed["d"] {
		t.Fatal(w.failed)
	}
}

// The West Wing and Air Force One, 26 December 2026: "Completed" without its folder, for a few seconds. 21 GB were thrown away.
func TestTheFolderComesAMomentLater(t *testing.T) {
	c, dir := newTestCtx(t)
	c.Sleep = func(time.Duration) {}
	film := filepath.Join(dir, "Film.2020", "Film.2020.mkv")
	_ = os.MkdirAll(filepath.Dir(film), 0o755)
	_ = os.WriteFile(film, make([]byte, 1<<20), 0o644)
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("mode") {
		case "history":
			asked++
			where := ""
			if asked > 2 {
				where = filepath.Dir(film)
			}
			fmt.Fprintf(w, `{"history":{"slots":[{"nzo_id":"j","status":"Completed","storage":%q}]}}`, where)
		default:
			fmt.Fprint(w, `{"queue":{"slots":[]}}`)
		}
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"sabnzbd": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
	none := ""
	got, err := c.sabFile(Handle{Client: "sabnzbd", ID: "j"}, Item{Key: "radarr-1", App: "radarr"}, clients.JobStatus{State: "completed", Path: &none}, func(float64, string) {})
	if err != nil || got != film {
		t.Fatal(got, err)
	}
}
