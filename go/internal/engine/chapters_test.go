//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/mux"
)

func marksOf(title string, at ...float64) (l []media.Chapter) {
	for i, s := range at {
		l = append(l, media.Chapter{Start: s, Title: strings.ReplaceAll(title, "#", string(rune('A'+i)))})
	}
	return l
}

func TestTheBestChaptersAreChosen(t *testing.T) {
	at := []float64{0, 312, 700.5, 1333, 1900, 2650, 3333, 4100}
	moved := func(d float64) (o []float64) {
		for _, a := range at {
			o = append(o, max(0, a+d))
		}
		return o
	}
	eng := chapterSet{From: "eng", Length: 5000, List: marksOf("The Title of #", at...)}
	fra := chapterSet{From: "fra", Length: 5000.4, List: marksOf("Le titre de #", moved(0.4)...)}
	deu := chapterSet{From: "deu", Length: 5000, List: marksOf("Der Titel und #", at...)}
	want := []string{"original", "fra"}
	if _, from, how := chooseChapters(nil, 5000, []chapterSet{deu, eng, fra}, "eng", want); from != "fra" || how != "all" {
		t.Error("French first", from, how)
	}
	if _, from, _ := chooseChapters(nil, 5000, []chapterSet{deu, eng}, "eng", want); from != "eng" {
		t.Error("then English", from)
	}
	if l, _, how := chooseChapters(nil, 5000, []chapterSet{deu}, "eng", want); l != nil || how != "none" {
		t.Error("a language nobody reads", how)
	}
	// marks without titles, 12 s later than those of the other version (a longer logo): the titles go on them
	own := marksOf("Chapter 1", moved(12)...)
	own[0].Start = 0
	l, _, how := chooseChapters(own, 5012, []chapterSet{eng}, "eng", want)
	if how != "names" || l[3].Start != at[3]+12 || l[3].Title != "The Title of D" || l[0].Title != "The Title of A" {
		t.Error(how, l)
	}
	// another cut: the marks do not follow, the length either
	if l, _, how := chooseChapters(marksOf("", 0, 300, 911, 1500, 2222, 3010), 5600, []chapterSet{eng}, "eng", want); how != "plain" || len(l) != 6 {
		t.Error("another cut", how)
	}
	if _, _, how := chooseChapters(nil, 5600, []chapterSet{eng}, "eng", want); how != "none" {
		t.Error("another length", how)
	}
	// one mark every five minutes is the work of a program
	if _, _, how := chooseChapters(marksOf("", 0, 300, 600, 900, 1200, 1500), 5000, []chapterSet{eng}, "eng", want); how != "all" {
		t.Error("regular marks", how)
	}
	// the speed of European discs
	if l, _, how := chooseChapters(nil, 5000*24000/25025.0, []chapterSet{eng}, "eng", want); how != "all" || math.Abs(l[3].Start-at[3]*24000/25025) > 0.01 {
		t.Error("25 pictures a second", how)
	}
	// compared by the sound
	k := eng
	k.known, k.delay, k.scale, k.Length = true, -400, 1, 0
	if l, _, how := chooseChapters(nil, 4600, []chapterSet{k}, "eng", want); how != "all" || l[0].Start != 0 || l[0].Title != "The Title of B" || math.Abs(l[1].Start-300.5) > 0.01 {
		t.Error("moved", how, l)
	}
	if l := madeChapters(5000, 10); len(l) != 9 || l[8].Start != 4800 {
		t.Error(l)
	}
	if madeChapters(900, 10) != nil {
		t.Error("too short")
	}
}

func TestTitlesLanguage(t *testing.T) {
	for want, l := range map[string][]string{"eng": {"The Bank Job", "Out of Time", "Alone", "On the Run"}, "fra": {"L'évasion", "Le braquage", "Seul au monde"}, "deu": {"Der Plan", "Flucht und Tod", "Im Wald"},
		"spa": {"El plan", "La fuga y el robo", "Una noche"}, "": {"Rosebud", "Xanadu", "Kane"}, "jpn": {"はじまり"}} {
		var m []media.Chapter
		for _, s := range l {
			m = append(m, media.Chapter{Title: s})
		}
		if got := titlesLanguage(m); got != want {
			t.Errorf("%v: %q, want %q", l, got, want)
		}
	}
}

func chapterFilm(t *testing.T, path string, l []media.Chapter) {
	t.Helper()
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	raw := path + ".raw.mkv"
	if out, err := exec.Command(media.Exe("ffmpeg"), "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc=s=64x64:d=1500:r=2", "-f", "lavfi", "-i", "anullsrc=r=8000:cl=mono", "-t", "1500", "-c:v", "mpeg4", "-c:a", "ac3", "-b:a", "32k", "-ar", "32000", raw).CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	args := []string{"-q", "-o", path}
	if l != nil {
		x := path + ".xml"
		_ = os.WriteFile(x, media.ChaptersXML(l, "eng"), 0o600)
		defer os.Remove(x)
		args = append(args, "--chapters", x)
	}
	if out, err := exec.Command(media.Exe("mkvmerge"), append(args, raw)...).CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	_ = os.Remove(raw)
}

func TestAFilmOfTheLibraryGetsItsChapters(t *testing.T) {
	c, dir := newTestCtx(t)
	w := NewWorker(c, Hooks{})
	path := filepath.Join(dir, "lib", "Film (2001)", "Film (2001).mkv")
	chapterFilm(t, path, nil)
	save := func() Item {
		fi, _ := os.Stat(path)
		c.DB.UpsertItem("radarr-1", F{"app": "radarr", "arr_id": 1, "title": "Film (2001)", "path": path, "status": "done", "orig_lang": "eng", "size": fi.Size(), "mtime": float64(fi.ModTime().UnixNano()) / 1e9})
		return *c.DB.GetItem("radarr-1")
	}
	it := save()
	c.DB.CareSet(CareRow{ID: careID(it.Size, it.MTime), Key: it.Key, State: "ok"})
	md, _ := media.StreamMD5(path, "v", 0, 0)
	if !w.chaptersOne(it) { // no version has any: one every ten minutes
		t.Fatal("nothing done")
	}
	got, _ := media.Chapters(path)
	if len(got) != 3 || got[1].Start != 600 || !strings.HasSuffix(got[1].Title, " 2") {
		t.Fatal(got)
	}
	it = *c.DB.GetItem("radarr-1")
	fi, _ := os.Stat(path)
	if it.Size != fi.Size() || c.DB.CareGet(careID(it.Size, it.MTime)).State != "ok" {
		t.Fatal("the file is no longer known", it.Size, fi.Size())
	}
	if c.chapterDue(it, c.chapterNote(it.Key)) {
		t.Fatal("looked at again at once")
	}
	// later another version is read, with real titles
	c.noteChapters(it.Key, "Film.2001.BluRay", "g1", 1500, marksOf("The End of #", 0, 200, 555, 900, 1300))
	if !w.chaptersOne(it) {
		t.Fatal("nothing done")
	}
	if got, _ = media.Chapters(path); len(got) != 5 || got[2].Title != "The End of C" || got[2].Start != 555 {
		t.Fatal(got)
	}
	if now, _ := media.StreamMD5(path, "v", 0, 0); now != md {
		t.Fatal("the picture changed")
	}
	if n := c.chapterNote(it.Key); n.State != "titled" {
		t.Fatal(n.State)
	}
	// a torrent shares the file: it is not written in
	_ = os.Link(path, filepath.Join(dir, "seed.mkv"))
	x := path + ".xml"
	_ = os.WriteFile(x, media.ChaptersXML(marksOf("", 0, 300, 600), "eng"), 0o600)
	it = save()

	c.DB.KVDel("chapters:" + it.Key)
	_ = media.SetChapters(path, x)
	it = save()
	before, _ := os.ReadFile(path)
	w.chaptersOne(it)
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatal("a file shared with a torrent was written in")
	}
}

func TestTheNewFileGetsTheChapters(t *testing.T) {
	c, dir := newTestCtx(t)
	base, mine := filepath.Join(dir, "dl", "base.mkv"), filepath.Join(dir, "lib", "F (2001)", "F.mkv")
	chapterFilm(t, base, nil)
	chapterFilm(t, mine, marksOf("The Story of #", 0, 200, 555, 900, 1300))
	mi, _ := media.Probe(base, media.Options{})
	a := &assembly{c: c, cfg: c.Config(), key: "radarr-1", item: Item{Key: "radarr-1", OrigLang: "eng"}, basePath: base, target: mine, baseInfo: mi, tmp: filepath.Join(dir, "out.mkv")}
	a.plan.Base.ID = "g"
	a.plan.Donors = []PlanDonor{{ID: "existing", Path: mine, Sync: SyncResult{OK: true, DelayMS: 2000}}}
	spec := mux.Spec{Out: a.tmp, Base: base, KeepAll: true}
	spec.Chapters, a.nChapters = a.chapters()
	if a.nChapters != 5 || a.chapterState != "titled" {
		t.Fatal(a.nChapters, a.chapterState)
	}
	cmd, err := mux.BuildCommand(spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := mux.Run(cmd, nil); err != nil {
		t.Fatal(err)
	}
	l, _ := media.Chapters(a.tmp)
	if len(l) != 5 || l[1].Start != 202 || l[1].Title != "The Story of B" || a.expected(spec).NChapters != 5 {
		t.Fatal(l)
	}
}

func TestTheInventoryKeepsTheSecrets(t *testing.T) {
	var x any
	_ = json.Unmarshal([]byte(`[{"id":3,"name":"Jellyfin tnbackup","onUpgrade":true,"onMovieFileDelete":true,"fields":[{"name":"host","value":"192.168.1.19"},{"name":"port","value":8096},
	 {"name":"apiKey","value":"0123456789abcdef0123","privacy":"apiKey"},{"name":"updateLibrary","value":true},{"name":"note","value":"see https://x.y/z"},{"name":"secretish","value":"hello","privacy":"password"}],"tags":[1,2]}]`), &x)
	v := &inventory{}
	v.put("", x)
	s := strings.Join(v.lines, "\n")
	for _, bad := range []string{"192.168", "0123456789", "https", "hello"} {
		if strings.Contains(s, bad) {
			t.Errorf("%q left: %s", bad, s)
		}
	}
	for _, good := range []string{"[Jellyfin tnbackup].onUpgrade = true", "onMovieFileDelete = true", "updateLibrary = true", "port = 8096"} {
		if !strings.Contains(s, good) {
			t.Errorf("%q is missing: %s", good, s)
		}
	}
	m := map[string]any{"web_ui_password": "x", "web_ui_username": "bob", "max_active_downloads": 5.0, "proxy_ip": "1.2.3.4", "mail_notification_sender": "a@b.c", "save_path": "/downloads", "current_network_interface": "tun0", "dyndns_domain": "me.example.com", "announce_ip": "", "queueing_enabled": true}
	v = &inventory{}
	v.put("", m)
	if s := fmt.Sprint(v.lines); s != "[max_active_downloads = 5 queueing_enabled = true save_path = /downloads]" {
		t.Error(s)
	}
}
