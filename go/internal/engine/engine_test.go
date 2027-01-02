//go:build cgo

package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/arr"
	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/planner"
	"github.com/flipou83/audiograft/internal/store"
)

func newTestCtx(t *testing.T) (*Ctx, string) {
	t.Helper()
	dir := t.TempDir()
	db, err := OpenDB(filepath.Join(dir, "e.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	cfg := config.Open(filepath.Join(dir, "settings.json"))
	if err := cfg.Update(config.AllOn()); err != nil { // (a new installation starts with the automations off)
		t.Fatal(err)
	}
	_ = cfg.Update(config.Map{"chapters": config.Map{"library": false}, "dubs": config.Map{"on": false}, "signs": config.Map{"library": false}}) // (it would come after each check, in every test of the quiet line)
	c := NewCtx(cfg, db, nil)
	c.Sleep = func(time.Duration) {}
	if os.Getenv("AG_FARM") != "" { // the whole suite, with every long work going through the line of the computers
		c.StartFarm()
		t.Cleanup(func() { media.Share, media.ChipDone = nil, nil })
	}
	return c, dir
}

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestReplaceKeepsABackupAndRevertPutsTheOriginalBack(t *testing.T) {
	c, dir := newTestCtx(t)
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "Film", "path": filepath.Join(dir, "Film.mkv")})
	target, tmp := filepath.Join(dir, "Film.mkv"), filepath.Join(dir, "Film.mkv.audiograft-tmp")
	write(t, target, "ORIGINAL")
	write(t, tmp, "NEW")
	final, err := c.replace("radarr:1", target, tmp, c.Config(), "", true)
	if err != nil || final != target {
		t.Fatalf("replace: %v %s", err, final)
	}
	if read(t, target) != "NEW" || read(t, target+".audiograft-bak") != "ORIGINAL" {
		t.Fatal("the new file must be in place and the original kept as a backup")
	}
	if c.backups["radarr:1"] == "" {
		t.Fatal("the backup must be remembered for a possible revert")
	}
	it := *c.DB.GetItem("radarr:1")
	c.revertSwapNoArr(it, final, target, c.backups["radarr:1"])
	if read(t, target) != "ORIGINAL" || exists(target+".audiograft-bak") {
		t.Fatal("the original must be back and the backup consumed")
	}
}

func TestReplaceWithANewNameLeavesNothingBehindWithoutBackup(t *testing.T) {
	c, dir := newTestCtx(t)
	target, tmp := filepath.Join(dir, "Film.mp4"), filepath.Join(dir, "x.audiograft-tmp")
	write(t, target, "OLD")
	write(t, tmp, "NEW")
	cfg := c.Config()
	if config.Bool(cfg, "after.keep_backup") {
		t.Skip("default settings keep a backup")
	}
	final, err := c.replace("k", target, tmp, cfg, filepath.Join(dir, "Film.mkv"), false)
	if err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(dir)
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	if read(t, final) != "NEW" {
		t.Fatalf("final file wrong, dir=%v", names)
	}
	for _, n := range names {
		if strings.Contains(n, "audiograft-") {
			t.Fatalf("leftover %s", n)
		}
	}
}

func TestRecoverInterruptedSwapPutsTheOriginalBack(t *testing.T) {
	c, dir := newTestCtx(t)
	target := filepath.Join(dir, "lib", "Film (2000)", "Film (2000).mkv")
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "Film", "path": target})
	write(t, target+".audiograft-bak", "ORIGINAL") // the power went out between "backup" and "new file in place"
	if n := c.RecoverInterruptedSwaps(); n != 1 {
		t.Fatalf("recovered %d", n)
	}
	if read(t, target) != "ORIGINAL" {
		t.Fatal("original not restored")
	}
	// when the new file is already there (maybe renamed) nothing is touched
	c.DB.UpsertItem("radarr:2", F{"app": "radarr", "title": "B", "path": filepath.Join(dir, "b", "B.mkv")})
	write(t, filepath.Join(dir, "b", "B.mkv.audiograft-bak"), "OLD")
	write(t, filepath.Join(dir, "b", "B - renamed.mkv"), "NEW")
	if n := c.RecoverInterruptedSwaps(); n != 0 {
		t.Fatalf("must not restore when the new file exists, got %d", n)
	}
}

func TestSafeRootNeverTouchesTheLibrary(t *testing.T) {
	lib := []string{"/data/movies/Film/Film.mkv"}
	cases := map[string]bool{"/data/movies/Film": false, "/data/movies/Film/Film.mkv": false, "/data/downloads/x": true,
		"/data": false, "/downloads": false, "/mnt/pool/dl/x": true}
	for root, want := range cases {
		if got := safeRoot(root, lib); got != want {
			t.Errorf("safeRoot(%s)=%v want %v", root, got, want)
		}
	}
}

func TestSweepRemovesOnlyOldReleasedFolders(t *testing.T) {
	c, dir := newTestCtx(t)
	lib := filepath.Join(dir, "lib", "Film", "Film.mkv")
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "Film", "path": lib})
	write(t, lib, "x")
	old, fresh := filepath.Join(dir, "dl", "old", "a"), filepath.Join(dir, "dl", "fresh", "b")
	write(t, filepath.Join(old, "f.mkv"), "x")
	write(t, filepath.Join(fresh, "f.mkv"), "x")
	c.DB.DlAdd("qbit", "H1", "radarr:1", "old", 1, "g1")
	c.DB.DlRoot("qbit", "H1", old)
	c.DB.DlRelease("qbit", "H1") // done with: may be removed
	c.DB.DlAdd("qbit", "H2", "radarr:1", "fresh", 1, "g2")
	c.DB.DlRoot("qbit", "H2", fresh) // still wanted (started just now)
	done := c.Sweep(false, false, false)
	if exists(old) || !exists(fresh) || !exists(lib) {
		t.Fatalf("old=%v fresh=%v lib=%v done=%v", exists(old), exists(fresh), exists(lib), done)
	}
	if got := c.Sweep(false, false, true); len(got) != 0 {
		t.Fatalf("a dry run found %v", got)
	}
}

func TestHousekeepingDeletesOldBackups(t *testing.T) {
	c, dir := newTestCtx(t)
	p := filepath.Join(dir, "b.bak")
	write(t, p, "x")
	c.DB.AddBackup(p)
	_ = c.DB.x("UPDATE backups SET ts=?", Now()-400*86400)
	c.Housekeeping()
	if exists(p) || len(c.DB.OldBackups(1)) != 0 {
		t.Fatal("old backup not removed")
	}
}

func TestRunGuardedTurnsOutcomesIntoStatuses(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "Film", "path": "/x.mkv", "status": "running"})
	cases := []struct {
		fn   func(string) error
		want string
	}{
		{func(string) error { return &UpToDate{Msg: "already best"} }, "up_to_date"},
		{func(string) error { return &Skip{Msg: "no suitable version"} }, "no_source"},
		{func(string) error { return &Skip{Msg: "verification failed - original untouched"} }, "wanted"},
		{func(string) error { return os.ErrPermission }, "failed"},
		{func(string) error { panic(Cancelled{}) }, "wanted"},
		{func(string) error { panic("boom") }, "failed"},
		{func(string) error { return nil }, "failed"}, // no change: stays what it was
	}
	for i, tc := range cases {
		c.DB.UpdateItem("radarr:1", F{"status": "failed"})
		if i == len(cases)-1 {
			c.DB.UpdateItem("radarr:1", F{"status": "failed"})
		}
		c.RunGuarded("radarr:1", tc.fn)
		if got := c.DB.GetItem("radarr:1").Status; got != tc.want {
			t.Errorf("case %d: status %s, want %s", i, got, tc.want)
		}
	}
}

func TestRejectForgetsThePlanAndNeverProposesAgain(t *testing.T) {
	c, _ := newTestCtx(t)
	plan := `{"downloads":[{"guid":"g1","handle":{"client":"qbit","id":"H"}}],"sources":[{"release":"R","gives":["audio eng truehd"]}]}`
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "Film", "path": "/x.mkv", "status": "awaiting_approval", "plan": plan})
	c.Reject("radarr:1")
	it := c.DB.GetItem("radarr:1")
	if it.Status != "wanted" || it.Plan != "" {
		t.Fatalf("status %s plan %q", it.Status, it.Plan)
	}
	if !c.DB.TriedGuids("radarr:1")["g1"] {
		t.Fatal("the version must be remembered as refused")
	}
}

func TestMirrorRegistersFilesAndDropsGoneOnes(t *testing.T) {
	c, dir := newTestCtx(t)
	p := filepath.Join(dir, "Film.mkv")
	write(t, p, "data")
	e := store.Entry{Item: arr.Item{Key: "radarr:1", App: "radarr", ArrID: 1, SearchID: 1, Title: "Film", Path: p, OrigLang: "eng"},
		Status: "analysed", Duration: 100,
		Video: &media.Video{Codec: "h264", Res: "1080p"},
		Audio: []media.AudioTrack{{Ordinal: 0, Cls: "ac3", Lang: "eng", Channels: 6}}}
	if n := c.Mirror([]store.Entry{e}); n != 1 {
		t.Fatalf("registered %d", n)
	}
	it := c.DB.GetItem("radarr:1")
	if it == nil || it.Size != 4 || it.Current == "" || (it.Status != "wanted" && it.Status != "satisfied") {
		t.Fatalf("%+v", it)
	}
	// unchanged file: not analysed again
	if n := c.Mirror([]store.Entry{e}); n != 0 {
		t.Fatalf("second pass registered %d", n)
	}
	// a file that left the library disappears, unless it is being worked on
	c.DB.UpsertItem("radarr:9", F{"app": "radarr", "title": "Gone", "path": "/nope", "status": "wanted"})
	c.DB.UpsertItem("radarr:8", F{"app": "radarr", "title": "Busy", "path": "/nope2", "status": "running"})
	c.Mirror([]store.Entry{e})
	if c.DB.GetItem("radarr:9") != nil || c.DB.GetItem("radarr:8") == nil {
		t.Fatal("gone files must go, running ones must stay")
	}
	// a non-readable container is skipped, a missing file fails with a clear note
	mp4 := filepath.Join(dir, "x.wmv")
	write(t, mp4, "d")
	c.Mirror([]store.Entry{e, {Item: arr.Item{Key: "radarr:2", App: "radarr", Title: "W", Path: mp4}},
		{Item: arr.Item{Key: "radarr:3", App: "radarr", Title: "M", Path: filepath.Join(dir, "missing.mkv")}}})
	if c.DB.GetItem("radarr:2").Status != "skipped" || c.DB.GetItem("radarr:3").Status != "failed" {
		t.Fatal("skip/fail statuses wrong")
	}
}

func TestWorkerQueueJournalAndResume(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "Film", "path": "/x.mkv", "status": "wanted"})
	w := NewWorker(c, Hooks{})
	if !w.Submit("process", "radarr:1") || w.Submit("process", "radarr:1") {
		t.Fatal("a job must be accepted once")
	}
	if got := c.DB.GetItem("radarr:1").Status; got != "queued" {
		t.Fatalf("status %s", got)
	}
	if len(c.DB.JobsOpen()) != 1 {
		t.Fatal("the job must be written down")
	}
	// a second run of the program finds the journal and resumes it
	w2 := NewWorker(c, Hooks{})
	if w2.resumed || len(w2.resumeJobs) != 1 {
		t.Fatalf("resume state: %v %d", w2.resumed, len(w2.resumeJobs))
	}
	w2.resume()
	if !w2.queued[tag{"process", "radarr:1"}] || c.Resume == nil {
		t.Fatal("job not resumed")
	}
	w2.SetPaused(true)
	w2.SetPinned([]string{"a", "b"})
	w3 := NewWorker(c, Hooks{})
	if !w3.Paused() || len(w3.Pinned()) != 2 {
		t.Fatal("pause and pinned files must survive a restart")
	}
}

func TestDueItemsOrderPinnedAndSeasonClusters(t *testing.T) {
	c, _ := newTestCtx(t)
	s1, s2 := 1, 2
	add := func(key string, f F) {
		f["app"], f["title"], f["path"], f["status"] = or(f["app"].(string), "sonarr"), key, "/"+key, "wanted"
		c.DB.UpsertItem(key, f)
	}
	add("e1", F{"app": "sonarr", "series_id": 7, "season": s1, "checked": 1})
	add("m1", F{"app": "radarr", "checked": 2, "size": 5})
	add("e2", F{"app": "sonarr", "series_id": 7, "season": s2, "checked": 3})
	add("e3", F{"app": "sonarr", "series_id": 7, "season": s1, "checked": 4})
	w := NewWorker(c, Hooks{})
	keys := func() []string {
		var o []string
		for _, i := range w.DueItems() {
			o = append(o, i.Key)
		}
		return o
	}
	got := strings.Join(keys(), ",")
	if got != "e1,e3,m1,e2" { // e3 follows e1 (same season: one shared search)
		t.Fatalf("order %s", got)
	}
	w.SetPinned([]string{"e2"})
	if got := keys()[0]; got != "e2" {
		t.Fatalf("pinned file must come first, got %s", got)
	}
}

func TestFeederSaysWhyNothingStarts(t *testing.T) {
	c, _ := newTestCtx(t)
	w := NewWorker(c, Hooks{})
	cfg := c.Config()
	cfg["auto_search"], cfg["search_confirmed"] = true, true
	if f := w.feed(cfg); f.Why != "noscan" {
		t.Fatalf("%+v", f)
	}
	w.lastScan = time.Now()
	c.Preflight.State = "ok"
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "Film", "path": "/x.mkv", "status": "wanted"})
	if f := w.feed(cfg); f.Why != "started" || !w.queued[tag{"prepare", "radarr:1"}] {
		t.Fatalf("%+v %v", f, w.queued)
	}
	w.SetPaused(true)
	if f := w.feed(cfg); f.Why != "paused" {
		t.Fatalf("%+v", f)
	}
}

func TestPaceGivesSpeedAndTimeLeft(t *testing.T) {
	var p Pace
	for i := 0; i <= 10; i++ {
		p.Add(float64(i*5), 1000+float64(i*10)) // 5 % every 10 s
	}
	eta := p.ETA(50)
	if eta == nil || *eta < 95 || *eta > 105 {
		t.Fatalf("eta %v", eta)
	}
	sp := p.Speed(10) // 10 GB, 0.5 %/s
	if sp == nil || *sp < 50 || *sp > 52 {
		t.Fatalf("speed %v", sp)
	}
	var q Pace
	q.Add(10, 1000)
	if q.ETA(10) != nil {
		t.Fatal("no estimate from one reading")
	}
}

func TestPickRefPrefersOriginalLanguage(t *testing.T) {
	base := []media.AudioTrack{{Ordinal: 0, Lang: "fra"}, {Ordinal: 1, Lang: "eng"}}
	donor := []media.AudioTrack{{Ordinal: 0, Lang: "eng"}, {Ordinal: 1, Lang: "fra"}}
	b, d := pickRef(base, donor, "eng")
	if b.Ordinal != 1 || d.Ordinal != 0 {
		t.Fatalf("%d %d", b.Ordinal, d.Ordinal)
	}
	if b, d := pickRef(nil, donor, "eng"); b != nil || d != nil {
		t.Fatal("nothing to compare")
	}
}

func TestSearchQueryAndSeasonQuery(t *testing.T) {
	if got := SearchQuery("The Film (2001)"); got != "The Film 2001" {
		t.Fatal(got)
	}
	s := 2
	if got := SeasonQuery(Item{Title: "Show S02E05", Season: &s}); got != "Show S02" {
		t.Fatal(got)
	}
}

func TestDlOverviewListsWhatTheDownloadsGive(t *testing.T) {
	cands := []*Cand{
		{S: &planner.Source{ID: "g1", Title: "Rel.1", SizeGB: 20, Tracks: []media.AudioTrack{{Lang: "eng", Cls: "truehd_atmos", Channels: 8}}}, Raw: Rel{Protocol: "usenet"}},
		{S: &planner.Source{ID: "g2", Title: "Rel.2", SizeGB: 5}, Raw: Rel{Protocol: "torrent"}},
	}
	plan := &planner.Combo{VideoSource: "g2", Donors: []planner.Donor{{Source: "g1", Tracks: []int{0}}}}
	real := map[string]*Real{"g2": {}}
	ov := dlOverview(plan, cands, real, "g1")
	if len(ov) != 2 || ov[0].GUID != "g2" || ov[0].State != "done" || ov[1].State != "run" || len(ov[1].Gives) != 1 {
		t.Fatalf("%+v", ov)
	}
}

func TestEstimateKbps(t *testing.T) {
	if estimateKbps(0, 100, nil) != nil {
		t.Fatal("no size, no estimate")
	}
	k := estimateKbps(1_000_000_000, 1000, []media.AudioTrack{{Bitrate: 640000}})
	if k == nil || *k != 7360 {
		t.Fatalf("%v", k)
	}
}

// revertSwapNoArr is revertSwap without telling Radarr/Sonarr (tests).
func (c *Ctx) revertSwapNoArr(item Item, finalPath, target, backup string) {
	removeQuiet(finalPath)
	if moveFile(backup, target) == nil {
		c.DB.DelBackup(backup)
	}
}
