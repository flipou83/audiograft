//go:build cgo

package engine

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/planner"
)

func careWorker(t *testing.T, c *Ctx) *Worker {
	t.Helper()
	w := NewWorker(c, Hooks{})
	c.setPreflight(Preflight{State: "ok"})
	careTick = 1e6
	return w
}

// inLibrary registers a real file the way the inventory does.
func inLibrary(t *testing.T, c *Ctx, key, path, status string) Item {
	t.Helper()
	mi, err := media.Probe(path, media.DefaultOptions)
	if err != nil {
		t.Fatal(err)
	}
	c.DB.UpsertItem(key, F{"app": "radarr", "title": key, "path": path, "arr_id": 1, "status": status, "size": mi.Size, "mtime": mi.ModTime,
		"current": string(mi.Summary()), "checked": Now()})
	return *c.DB.GetItem(key)
}

func needTools(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("mkvmerge"); err != nil {
		t.Skip("no mkvmerge")
	}
}

// dressed makes a film with a poster, a font, a commentary and subtitles in four languages (one without a language).
func dressed(t *testing.T, dir, out string) {
	t.Helper()
	v := filepath.Join(dir, "v.mkv")
	makeFilm(t, v, "20", "1")
	a := filepath.Join(dir, "c.mka")
	sh(t, "ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "sine=d=20", "-c:a", "ac3", a)
	jpg, font := filepath.Join(dir, "cover.jpg"), filepath.Join(dir, "f.ttf")
	sh(t, "ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "color=red:s=200x300", "-frames:v", "1", jpg)
	write(t, font, "font")
	args := []string{"-q", "-o", out, v, "--language", "0:eng", "--track-name", "0:Director's commentary", a}
	for _, l := range []string{"eng", "fre", "ger", "und"} {
		p := filepath.Join(dir, l+".srt")
		write(t, p, "1\n00:00:01,000 --> 00:00:02,000\nx\n")
		args = append(args, "--language", "0:"+l, p)
	}
	args = append(args, "--attach-file", jpg, "--attachment-mime-type", "font/ttf", "--attach-file", font)
	sh(t, "mkvmerge", args...)
}

func sh(t *testing.T, name string, args ...string) {
	t.Helper()
	if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
		t.Fatalf("%s: %v %s", name, err, out)
	}
}

var cleanAll = config.Map{"clean": config.Map{"subtitles": true, "posters": true, "commentary": true, "library": true, "subtitle_languages": []any{"fr", "en"}}}

func TestCleaningTheLibrary(t *testing.T) {
	needTools(t)
	c, dir := newTestCtx(t)
	answeringRadarr(t, c, "radarr", nil)
	_ = c.Cfg.Update(cleanAll)
	w := careWorker(t, c)
	p := filepath.Join(dir, "lib", "Amélie", "Amélie.mkv")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	dressed(t, dir, p)
	inLibrary(t, c, "radarr-1", p, "up_to_date")
	before, _ := media.Probe(p, media.DefaultOptions)
	if before.NSub != 4 || before.NCover != 1 || len(before.Audio) != 2 {
		t.Fatalf("bad sample: %+v", before)
	}
	video, _ := media.StreamMD5(p, "v", 0, 0)
	if !w.careOnce() {
		t.Fatal("nothing was done")
	}
	mi, err := media.Probe(p, media.DefaultOptions)
	if err != nil {
		t.Fatal(err)
	}
	if mi.NSub != 3 || mi.NCover != 0 || len(mi.Audio) != 1 || mi.NAttach != before.NAttach {
		t.Errorf("subtitles %d (3: en, fr, unknown), posters %d, sound tracks %d, fonts %d", mi.NSub, mi.NCover, len(mi.Audio), mi.NAttach)
	}
	if v, _ := media.StreamMD5(p, "v", 0, 0); v != video {
		t.Error("the picture changed")
	}
	it := c.DB.GetItem("radarr-1")
	if it.Status != "up_to_date" || it.Plan != "" || it.Size != mi.Size {
		t.Errorf("the item must go back to its state: %q plan %q size %d/%d", it.Status, it.Plan, it.Size, mi.Size)
	}
	if ls := lsDir(t, filepath.Dir(p)); ls != "Amélie.mkv" {
		t.Errorf("left behind: %s", ls)
	}
	if w.careOnce() {
		t.Error("a clean file must not be done twice")
	}
}

// A film that may still be improved is not rewritten now: it will be cleaned when it is rebuilt, or once nothing is left.
func TestCleaningWaitsForTheImprovement(t *testing.T) {
	needTools(t)
	c, dir := newTestCtx(t)
	_ = c.Cfg.Update(cleanAll)
	_ = c.Cfg.Update(config.Map{"auto_search": true, "search_confirmed": true})
	w := careWorker(t, c)
	p := filepath.Join(dir, "lib", "F.mkv")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	dressed(t, dir, p)
	inLibrary(t, c, "radarr-1", p, "wanted")
	c.DB.UpdateItem("radarr-1", F{"checked": 0})
	if w.careOnce() {
		t.Fatal("rewritten although it is still in line")
	}
}

func TestIntegrityFindsDamage(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.mkv")
	sh(t, "ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc=size=640x360:rate=24:duration=120", "-f", "lavfi", "-i", "anoisesrc=r=48000:duration=120",
		"-vf", "noise=alls=30:allf=t", "-c:v", "libx264", "-preset", "ultrafast", "-c:a", "ac3", good)
	b, _ := os.ReadFile(good)
	holed := append([]byte(nil), b...)
	for _, f := range []float64{0.2, 0.4, 0.6, 0.8} {
		at := int(f * float64(len(b)))
		for i := at; i < at+20000; i++ {
			holed[i] = 0
		}
	}
	for name, x := range map[string]struct {
		data []byte
		want string
	}{"good": {b, "ok"}, "holes": {holed, "damaged"}, "cut": {b[:len(b)/2], "damaged"}} {
		p := filepath.Join(dir, name+".x.mkv")
		_ = os.WriteFile(p, x.data, 0o644)
		mi, err := media.Probe(p, media.Options{})
		if err != nil {
			t.Fatal(err)
		}
		r, err := media.CheckIntegrity(p, mi, media.CheckOptions{}, nil)
		if err != nil || r.State != x.want {
			t.Errorf("%s: %+v %v", name, r, err)
		}
	}
}

// What needs the processor waits while there are films to improve; a damaged film goes to the front of the line and stays
// on the disk.
func TestIntegrityOfTheLibrary(t *testing.T) {
	c, dir := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"integrity": config.Map{"library": true, "gpu_device": ""}, "auto_search": true, "search_confirmed": true})
	w := careWorker(t, c)
	p := filepath.Join(dir, "lib", "F.mkv")
	makeFilm(t, p, "60", "1")
	b, _ := os.ReadFile(p)
	_ = os.WriteFile(p, b[:len(b)/2], 0o644)
	inLibrary(t, c, "radarr-1", p, "up_to_date")
	c.DB.UpsertItem("radarr-2", F{"app": "radarr", "title": "waiting", "path": "/x.mkv", "status": "wanted"})
	c.DB.KVSet("care_baseline", true)
	// (a whole film, to see that only its start and end are read for now)
	good := filepath.Join(dir, "lib", "G.mkv")
	makeFilm(t, good, "60", "1")
	g := inLibrary(t, c, "radarr-3", good, "up_to_date")
	c.DB.DeleteItem("radarr-1")
	if !w.careOnce() || c.DB.CareGet(careID(g.Size, g.MTime)).State != "light" {
		t.Fatal("while films wait, only the start and the end are read by the processor")
	}
	if w.careOnce() {
		t.Fatal("the full check waits")
	}
	c.DB.DeleteItem("radarr-3")
	inLibrary(t, c, "radarr-1", p, "up_to_date")
	c.DB.DeleteItem("radarr-2")
	if !w.careOnce() {
		t.Fatal("nothing left to improve: the check must run")
	}
	it := c.DB.GetItem("radarr-1")
	if !c.Damaged(*it) || it.Status != "wanted" || it.Checked != 0 || len(w.Pinned()) != 1 || !exists(p) {
		t.Fatalf("damaged=%v %q checked %v pinned %v file there %v", c.Damaged(*it), it.Status, it.Checked, w.Pinned(), exists(p))
	}
	if r := c.CareReport(); r["damaged"] != 1 {
		t.Fatalf("%v", r)
	}
}

func TestGraphicsChipIsNotAskedForAV1(t *testing.T) {
	for codec, want := range map[string]bool{"av1": false, "hevc": true, "h264": true, "vp9": false} {
		if media.GPUReads(&media.Video{Codec: codec, PixFmt: "yuv420p"}) != want {
			t.Error(codec)
		}
	}
	if media.GPUReads(&media.Video{Codec: "h264", PixFmt: "yuv420p10le"}) || !media.GPUReads(&media.Video{Codec: "hevc", PixFmt: "yuv420p10le"}) {
		t.Error("10 bits: HEVC yes, H.264 no")
	}
}

// A damaged film accepts an equal version, which a good one refuses; never a lower resolution.
func TestADamagedFileTakesAnEqualVersion(t *testing.T) {
	src := func(id, res string) *planner.Source {
		return &planner.Source{ID: id, Kind: "release", Title: "Film.2000." + res + ".WEB-DL.x265-GRP", SizeGB: 5, Duration: 7200,
			Video: planner.Vid{Codec: "hevc", Res: res, HDR: "sdr", KBPS: 5000}, Tracks: []media.AudioTrack{{Lang: "eng", Cls: "ddp", Channels: 6}}}
	}
	var p planner.Prefs
	_ = json.Unmarshal([]byte(`{"audio":{"languages":["eng"]},"video":{"codec_order":["av1","hevc"],"resolution_order":["2160p","1080p"]}}`), &p)
	p.Video.VideoFirst = true
	cur := src("existing", "1080p")
	for _, x := range []struct {
		res       string
		bad, want bool
	}{{"1080p", false, false}, {"1080p", true, true}, {"720p", true, false}} {
		got, why := planner.Plan(p, "eng", cur, []*planner.Source{src("g", x.res)}, planner.Options{CurrentBad: x.bad})
		if (got != nil) != x.want {
			t.Errorf("%+v: %v (%s)", x, got, why)
		}
		if got != nil && got.VideoSource != "g" {
			t.Errorf("the damaged picture was kept: %s", got.VideoSource)
		}
	}
}

// The downloads go as soon as the new file is proved identical to them: they do not wait for the video check.
func TestDownloadsAreRemovedBeforeTheVideoCheck(t *testing.T) {
	needTools(t)
	c, dir := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"integrity": config.Map{"new": true, "gpu_device": ""}, "checks": config.Map{"verify_video_hash": true}})
	p := filepath.Join(dir, "x.mkv")
	makeFilm(t, p, "20", "1")
	nw, err := media.Probe(p, media.DefaultOptions)
	if err != nil {
		t.Fatal(err)
	}
	c.DB.UpsertItem("k", F{"app": "radarr", "title": "k"})
	plan := StoredPlan{Keep: []int{0}}
	plan.Base.ID = "g"
	c.startParts("k", plan, nw, nil)
	given := false
	c.early = map[string]func(){"k": func() { given = c.checks.state().Busy == false }}
	if pb := c.checkNew("k", plan, nw, p, nil, map[string]bool{}); len(pb) > 0 || !given {
		t.Fatal(pb, given)
	}
}

// A version downloaded with holes is refused before it takes the place of the film, and it is the one set aside.
func TestADamagedNewVersionIsRefused(t *testing.T) {
	needTools(t)
	c, dir := newTestCtx(t)
	answeringRadarr(t, c, "radarr", nil)
	_ = c.Cfg.Update(config.Map{"integrity": config.Map{"new": true, "gpu_device": ""}, "checks": config.Map{"verify_video_hash": false}})
	target, rel := filepath.Join(dir, "lib", "F", "F.mkv"), filepath.Join(dir, "dl", "rel.mkv")
	_ = os.MkdirAll(filepath.Dir(rel), 0o755)
	makeFilm(t, target, "120", "1")
	sh(t, "ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc=size=640x360:rate=24:duration=120", "-f", "lavfi", "-i", "anoisesrc=r=48000:a=0.4:seed=1:duration=120",
		"-vf", "noise=alls=30:allf=t", "-c:v", "libx264", "-preset", "ultrafast", "-c:a", "ac3", "-metadata:s:a:0", "language=eng", rel)
	b, _ := os.ReadFile(rel)
	for _, f := range []float64{0.2, 0.4, 0.6, 0.8} {
		copy(b[int(f*float64(len(b))):], make([]byte, 30000))
	}
	_ = os.WriteFile(rel, b, 0o644)
	before, _ := os.ReadFile(target)
	sp := &StoredPlan{Keep: []int{0}}
	sp.Base.ID, sp.Base.Path = "g", rel
	storePlan(t, c, "radarr-1", "radarr", target, sp)
	c.DB.SaveRelease("radarr-1", Rel{GUID: "g", Title: "rel"})
	err := c.Finalize("radarr-1")
	if err == nil {
		t.Fatal("a damaged version took the film's place")
	}
	if after, _ := os.ReadFile(target); string(after) != string(before) {
		t.Fatal("the film was touched")
	}
	if !c.DB.TriedGuids("radarr-1")["g"] {
		t.Errorf("the damaged version must be set aside: %v", err)
	}
}

// When a file is improved, it is cleaned in the same pass.
func TestImprovingAlsoCleans(t *testing.T) {
	needTools(t)
	c, dir := newTestCtx(t)
	answeringRadarr(t, c, "radarr", nil)
	_ = c.Cfg.Update(cleanAll)
	target, rel := filepath.Join(dir, "lib", "F", "F.mkv"), filepath.Join(dir, "dl", "rel.mkv")
	_ = os.MkdirAll(filepath.Dir(rel), 0o755)
	makeFilm(t, target, "20", "1")
	dressed(t, dir, rel)
	sp := &StoredPlan{Keep: []int{0}}
	sp.Base.ID, sp.Base.Path = "g", rel
	storePlan(t, c, "radarr-1", "radarr", target, sp)
	if err := c.Finalize("radarr-1"); err != nil {
		t.Fatal(err)
	}
	mi, err := media.Probe(c.Local(c.DB.GetItem("radarr-1").Path), media.DefaultOptions)
	if err != nil || mi.NSub != 3 || mi.NCover != 0 || len(mi.Audio) != 1 {
		t.Fatalf("%+v %v", mi, err)
	}
}

// The files that Tdarr had read are taken as good, once, except the AV1 ones; adding sound does not call for a new check.
func TestCareBaseline(t *testing.T) {
	c, _ := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"integrity": config.Map{"known_good": true}})
	for k, codec := range map[string]string{"a": "hevc", "b": "h264", "c": "av1"} {
		c.DB.UpsertItem(k, F{"app": "radarr", "title": k, "path": "/" + k, "size": 100 + int(k[0]), "mtime": 5.0, "current": `{"video":{"codec":"` + codec + `"}}`})
	}
	c.careBaseline()
	for k, want := range map[string]string{"a": "ok", "b": "ok", "c": ""} {
		if got := c.DB.CareGet(careID(100+int64(k[0]), 5)).State; got != want {
			t.Errorf("%s: %q", k, got)
		}
	}
	c.DB.UpsertItem("d", F{"app": "radarr", "title": "d", "path": "/d", "size": 1, "mtime": 5.0, "current": `{"video":{"codec":"hevc"}}`})
	c.careBaseline()
	if c.DB.CareGet(careID(1, 5)).State != "" {
		t.Error("a file that came later must be checked")
	}
}
