//go:build cgo

package engine

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/planner"
	"github.com/flipou83/audiograft/internal/store"
	"github.com/flipou83/audiograft/internal/tools"
)

func TestTheSpokenLanguageIsOnlyAskedInDoubt(t *testing.T) {
	tr := func(l ...string) (out []media.AudioTrack) {
		for i, x := range l {
			out = append(out, media.AudioTrack{Ordinal: i, Lang: x})
		}
		return out
	}
	for _, x := range []struct {
		name string
		t    []media.AudioTrack
		n    int
	}{{"Film.2020.VFQ.1080p", tr("eng", "fra"), 0}, {"Film.2020.1080p", tr("eng", "und"), 1}, {"Film.2020.FRENCH.1080p", tr("eng"), 1}, {"Film.2020.1080p", tr("eng"), 0},
		{"The.French.Dispatch.2021", tr("eng"), 1}, {"Film.2020.1080p", []media.AudioTrack{{Lang: "und", Comment: true}}, 0}} {
		if d := doubtful(x.name, x.t); len(d) != x.n {
			t.Errorf("%s: %v", x.name, d)
		}
	}
	if s := spread(14); len(s) != 14 || s[0] != 0 || s[1] < 3 {
		t.Errorf("%v", s)
	}
}

func hearing(t *testing.T, answers ...string) (*Ctx, string, *media.Info, *int) {
	needTools(t)
	c, dir := newTestCtx(t)
	p := filepath.Join(dir, "f.mkv")
	makeFilm(t, p, "400", "1")
	mi, err := media.Probe(p, media.DefaultOptions)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	c.Listen = func(string) (string, error) {
		n++
		a := answers[(n-1)%len(answers)]
		if a == "!" {
			return "", errors.New("broken")
		}
		return a, nil
	}
	return c, p, mi, &n
}

func TestTheVotesDecide(t *testing.T) {
	want := []string{"eng", "fra"}
	for _, x := range []struct {
		answers []string
		label   string
		name    string
		out     string
	}{
		{[]string{"fr"}, "und", "Film", "fra"},
		{[]string{"fr", "fr", "en", "nn"}, "und", "Film", "fra"},         // music here and there
		{[]string{"fr", "en"}, "und", "Film", "und"},                     // not clear
		{[]string{"nn"}, "und", "Film", "und"},                           // nobody speaks
		{[]string{"ko"}, "und", "Film", "und"},                           // not a language that is wanted: the label is left alone
		{[]string{"!"}, "und", "Film", "und"},                            //
		{[]string{"fr"}, "eng", "Film.FRENCH.1080p", "fra"},              // the label was wrong
		{[]string{"fr", "fr", "en"}, "eng", "Film.FRENCH.1080p", "eng"},  // not sure enough to correct a label
		{[]string{"en"}, "eng", "The.French.Dispatch.2021.1080p", "eng"}, // only the title
		{[]string{"fr"}, "eng", "Film.1080p", "eng"},                     // no doubt: not even asked
	} {
		c, p, mi, _ := hearing(t, x.answers...)
		mi.Audio[0].Lang = x.label
		c.hear("k", x.name, p, mi, want)
		if mi.Audio[0].Lang != x.out {
			t.Errorf("%v on %s (%s): %s", x.answers, x.label, x.name, mi.Audio[0].Lang)
		}
	}
	c, p, mi, n := hearing(t, "fr")
	mi.Audio[0].Lang = "und"
	c.hear("k", "Film", p, mi, want)
	first := *n
	mi.Audio[0].Lang = "und"
	c.hear("k", "Film", p, mi, want)
	if *n != first || first != hearVotes || mi.Audio[0].Lang != "fra" {
		t.Errorf("asked %d then %d times, %s", first, *n, mi.Audio[0].Lang)
	}
}

// What was heard is written in the new file.
func TestTheNewFileSaysWhatWasHeard(t *testing.T) {
	needTools(t)
	c, dir := newTestCtx(t)
	answeringRadarr(t, c, "radarr", nil)
	v, target := filepath.Join(dir, "v.mkv"), filepath.Join(dir, "lib", "F", "F.mkv")
	rel := filepath.Join(dir, "dl", "rel.mkv")
	makeFilm(t, v, "400", "1")
	makeFilm(t, target, "400", "1")
	_ = os.MkdirAll(filepath.Dir(rel), 0o755)
	sh(t, "mkvmerge", "-q", "-o", rel, "--language", "1:und", v)
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "F", "path": target, "arr_id": 1})
	id, _ := fileCareID(rel)
	c.DB.KVSet(heardPrefix+id, map[string]string{strconv.Itoa(0): "fra"})
	sp := &StoredPlan{Keep: []int{0}}
	sp.Base.ID, sp.Base.Path = "g", rel
	storePlan(t, c, "radarr-1", "radarr", target, sp)
	if err := c.Finalize("radarr-1"); err != nil {
		t.Fatal(err)
	}
	mi, err := media.Probe(c.Local(c.DB.GetItem("radarr-1").Path), media.DefaultOptions)
	if err != nil || mi.Audio[0].Lang != "fra" || mi.Audio[0].Title != "Français DD 1.0" {
		t.Fatalf("%+v %v", mi.Audio, err)
	}
}

// The real recogniser, when it is on this machine (AUDIT_LISTEN = a config folder, AUDIT_VOICES = sound files).
func TestTheRealRecogniser(t *testing.T) {
	cfg, voices := os.Getenv("AUDIT_LISTEN"), os.Getenv("AUDIT_VOICES")
	if cfg == "" {
		t.Skip()
	}
	if err := tools.InstallListen(cfg); err != nil {
		t.Fatal(err)
	}
	for _, l := range []string{"fr-french", "en-english", "ko-korean"} {
		out := filepath.Join(t.TempDir(), "a.mkv")
		sh(t, "ffmpeg", "-v", "error", "-stream_loop", "80", "-i", filepath.Join(voices, l+".wav"), "-t", "300", "-c:a", "ac3", "-ac", "6", "-metadata:s:a:0", "language=und", out)
		mi, err := media.Probe(out, media.DefaultOptions)
		if err != nil {
			t.Fatal(err)
		}
		c, _ := newTestCtx(t)
		c.Listen = func(w string) (string, error) { return tools.Listen(cfg, w) }
		c.hear("k", "Film", out, mi, []string{"eng", "fra", "kor"})
		if mi.Audio[0].Lang[:2] != l[:2] {
			t.Errorf("%s: %s %v", l, mi.Audio[0].Lang, c.DB.Logs("k", 0, 5))
		}
	}
}

// Two episodes that last the same, without a language in common: the pictures tell them apart.
func TestAnotherEpisodeOfTheSameLength(t *testing.T) {
	needTools(t)
	c, dir := newTestCtx(t)
	film := func(name, src, size, codec, lang string) (string, *media.Info) {
		p := filepath.Join(dir, name)
		sh(t, "ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", src+"=size="+size+":rate=12", "-f", "lavfi", "-i", "anoisesrc=r=48000:a=0.3", "-t", "120",
			"-c:v", codec, "-preset", "ultrafast", "-c:a", "ac3", "-metadata:s:a:0", "language="+lang, p)
		mi, err := media.Probe(p, media.DefaultOptions)
		if err != nil {
			t.Fatal(err)
		}
		return p, mi
	}
	one, i1 := film("one.mkv", "testsrc2", "640x360", "libx264", "eng")
	again, i2 := film("again.mkv", "testsrc2", "320x180", "libx265", "fra")
	other, i3 := film("other.mkv", "mandelbrot", "640x360", "libx264", "fra")
	if why := c.sameFilm(i1, one, i2, again, "jpn", true); why != "" {
		t.Errorf("the same episode, another encode: %s", why)
	}
	if why := c.sameFilm(i1, one, i3, other, "jpn", true); why == "" {
		t.Error("another episode was taken for this one")
	}
}

// The graphics chip is set up but does not answer: a new film is still read whole, by the processor.
func TestABrokenChipDoesNotShortenTheCheck(t *testing.T) {
	needTools(t)
	c, dir := newTestCtx(t)
	c.DB.UpsertItem("k", F{"app": "radarr", "title": "k", "status": "running"})
	c.DB.UpsertItem("other", F{"app": "radarr", "title": "other", "status": "wanted"})
	c.Worker = NewWorker(c, Hooks{})
	_ = c.Cfg.Update(config.Map{"auto_search": true, "search_confirmed": true})
	p := filepath.Join(dir, "f.mkv")
	makeFilm(t, p, "60", "1")
	mi, _ := media.Probe(p, media.DefaultOptions)
	var plan StoredPlan
	plan.Base.ID = "g"
	state := func(chip string) string {
		_ = c.Cfg.Update(config.Map{"auto_search": true, "search_confirmed": true, "integrity": config.Map{"new": true, "gpu_device": chip}})
		if l := c.checkNew("k", plan, mi, p, nil, map[string]bool{}); len(l) > 0 {
			t.Fatal(l)
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, l := range c.DB.Logs("k", 0, 50) {
			if l.Msg == "Integrity: start and end checked for now, the whole film is read later" {
				_ = c.DB.x("DELETE FROM logs")
				return "quick"
			}
		}
		return "whole"
	}
	if !c.Worker.Improving("k") {
		t.Skip("no other film waits")
	}
	if s := state("/dev/dri/none"); s != "whole" {
		t.Errorf("a chip that does not answer: %s", s)
	}
	if s := state(""); s != "quick" {
		t.Errorf("no chip at all: %s", s)
	}
	// a chip that works, but cannot read this kind of film: it says so on the film itself, then it is known
	fake, was := filepath.Join(dir, "ffmpeg"), media.SystemFFmpeg
	defer func() { media.SystemFFmpeg = was }()
	media.SystemFFmpeg = fake
	if err := os.WriteFile(fake, []byte("#!/bin/sh\ncase \"$*\" in *color=*) exit 0;; esac\necho 'Failed setup for format vaapi: hwaccel initialisation returned error.' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	chip := filepath.Join(dir, "renderD128")
	write(t, chip, "")
	for i := 0; i < 2; i++ {
		if s := state(chip); s != "quick" {
			t.Errorf("a chip that cannot read it, time %d: %s", i+1, s)
		}
	}
	c.DB.DeleteItem("other")
	if s := state(chip); s != "whole" {
		t.Errorf("nothing else waits: %s", s)
	}
}

func TestAWorkUndoneByRadarrIsCounted(t *testing.T) {
	c, dir := newTestCtx(t)
	p := filepath.Join(dir, "F.mkv")
	write(t, p, "new file from Radarr")
	built := int64(5)
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "F", "path": p, "size": built, "mtime": 1, "status": "done", "current": "{}"})
	c.DB.AddChange("radarr:1", "applied", Change{SizeAfter: &built})
	c.Mirror([]store.Entry{scanned(t, "radarr:1", p)})
	if n := c.DB.Undone(0); n != 1 {
		t.Fatalf("%d", n)
	}
	c.DB.UpdateItem("radarr:1", F{"size": 7}) // another file, that Audiograft never touched
	c.Mirror([]store.Entry{scanned(t, "radarr:1", p)})
	if n := c.DB.Undone(0); n != 1 {
		t.Fatalf("%d", n)
	}
}

// Seen on the real server on 24 December 2026: an .mp4 with closed captions (mkvmerge cannot take them) was refused each
// time it was put together, and a track of another mix could not be aligned with the one that stays.
func TestCaptionsAndAnotherMixDoNotFailTheCheck(t *testing.T) {
	needTools(t)
	c, dir := newTestCtx(t)
	answeringRadarr(t, c, "radarr", nil)
	_ = c.Cfg.Update(config.Map{"clean": config.Map{"subtitles": true, "subtitle_languages": []any{"eng", "fra"}}})
	target, rel, donor := filepath.Join(dir, "lib", "F", "F.mkv"), filepath.Join(dir, "dl", "rel.mp4"), filepath.Join(dir, "dl", "donor.mkv")
	_ = os.MkdirAll(filepath.Dir(rel), 0o755)
	makeFilm(t, target, "400", "1")
	srt := filepath.Join(dir, "a.srt")
	write(t, srt, "1\n00:00:01,000 --> 00:00:03,000\nhello\n\n")
	sh(t, "ffmpeg", "-v", "error", "-i", target, "-i", srt, "-i", srt, "-map", "0:v", "-map", "0:a", "-map", "1", "-map", "2", "-c:v", "copy", "-c:a", "copy", "-c:s", "mov_text",
		"-metadata:s:a:0", "language=eng", "-metadata:s:s:0", "language=eng", "-metadata:s:s:1", "language=eng", rel)
	b, _ := os.ReadFile(rel)
	i := bytes.LastIndex(b, []byte("tx3g"))
	copy(b[i:], "c608")
	_ = os.WriteFile(rel, b, 0o644)
	sh(t, "ffmpeg", "-v", "error", "-i", target, "-f", "lavfi", "-i", "anoisesrc=r=48000:a=0.3:seed=99:d=400", "-map", "0:v", "-map", "0:a", "-map", "1", "-c:v", "copy", "-c:a:0", "copy", "-c:a:1", "flac",
		"-metadata:s:a:0", "language=eng", "-metadata:s:a:1", "language=eng", donor)
	if mi, err := media.Probe(rel, media.DefaultOptions); err != nil || mi.NSub != 2 {
		t.Fatalf("%+v %v", mi, err)
	}
	sp := &StoredPlan{Keep: []int{0}, Donors: []PlanDonor{{ID: "d", Path: donor, Ref: [2]int{0, 0}, Tracks: []PlanTrack{{Ordinal: 1, Lang: "eng", Cls: "flac", Name: "English FLAC 1.0"}}}}}
	sp.Base.ID, sp.Base.Path = "g", rel
	storePlan(t, c, "radarr-1", "radarr", target, sp)
	if err := c.Finalize("radarr-1"); err != nil {
		t.Fatal(err, c.DB.Logs("radarr-1", 0, 20))
	}
	mi, err := media.Probe(c.Local(c.DB.GetItem("radarr-1").Path), media.DefaultOptions)
	if err != nil || mi.NSub != 1 || len(mi.Audio) != 2 {
		t.Fatalf("%+v %v", mi, err)
	}
}

func TestDownloadsForNothing(t *testing.T) {
	// a DVD copy or a stereo track hides no Atmos
	P := planner.Prefs{Audio: planner.AudioPrefs{Languages: []string{"eng"}}}
	vs := []huntVersion{{Rel{Title: "Earth (2007) DVDRip XVID NoGroup", Protocol: "usenet", Languages: []string{"English"}}, nil, 0},
		{Rel{Title: "Earth.2007.1080p.BluRay.DDP2.0.x264-A", Protocol: "usenet"}, []media.AudioTrack{{Lang: "eng", Cls: "ddp", Channels: 2}}, 0},
		{Rel{Title: "Earth.2007.1080p.BluRay.DDP5.1.x264-A", Protocol: "usenet"}, []media.AudioTrack{{Lang: "eng", Cls: "ddp", Channels: 6}}, 0},
		{Rel{Title: "Earth.2007.1080p.BluRay.x264-B", Protocol: "usenet", Languages: []string{"English"}}, nil, 0},
		{Rel{Title: "Earth.2007.ITA.Atmos.1080p", Protocol: "usenet"}, []media.AudioTrack{{Lang: "ita", Cls: "truehd_atmos", Channels: 8}}, 0}}
	if got := huntOrder(nil, vs, P, "eng"); len(got) != 2 || got[0] != 2 || got[1] != 3 {
		t.Errorf("%v", got)
	}
	// and the journal says what became of the downloads
	c, _ := newTestCtx(t)
	c.noteFate("too slow: about 12.5 h left", 40)
	c.noteFate("too slow: about 3 h left", 10)
	if s := c.DownloadsText(7); !strings.Contains(s, "2 left the disk, 50 GB") || !strings.Contains(s, "2 · 50 GB · too slow: about N h left") {
		t.Error(s)
	}
}

// "Earth (2007) DVDRip XVID NoGroup" was fetched three times in a row, each time another post with nothing usable in it.
func TestNamesMadeUpByAnIndexer(t *testing.T) {
	n := "Earth (2007) DVDRip XVID NoGroup"
	if sameFiles(n, 3.5, n, 3.2) || !sameFiles(n, 3.5, n, 3.5) || !sameFiles("Earth.2007.1080p-GRP", 3.5, "Earth 2007 1080p-GRP", 3.2) {
		t.Error("the same files?")
	}
	for title, want := range map[string]bool{n: true, "Film.FRENCH.DVDRip.XviD-GRP": true, "Film.2007.DVDRip.XviD.AC3-GRP": false, "Film.2007.1080p.BluRay.x264-GRP": false} {
		if oldCopy(title) != want {
			t.Error(title)
		}
	}
}
