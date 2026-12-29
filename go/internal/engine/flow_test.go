//go:build cgo

package engine

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/planner"
)

func TestTheBoxesOfTheTreatment(t *testing.T) {
	c, _ := newTestCtx(t)
	l := []media.AudioTrack{{Lang: "eng", Cls: "truehd_atmos", Channels: 8}, {Ordinal: 1, Lang: "fra", Cls: "ac3", Channels: 6, Title: "VFQ"}, {Ordinal: 2, Lang: "fra", Cls: "dtshd_ma", Channels: 6, Title: "VFF"},
		{Ordinal: 3, Lang: "jpn", Cls: "aac", Channels: 2}, {Ordinal: 4, Lang: "eng", Cls: "aac", Channels: 2, Title: "Director commentary", Comment: true}, {Ordinal: 5, Lang: "und", Cls: "aac", Channels: 2}}
	keep := func() string { return fmt.Sprint(FlowOf(c.Config(), "movies").arrange(l, "eng")) }
	if keep() != "[0 1 2 3 4 5]" {
		t.Fatal("nothing was chosen", keep())
	}
	save := func(kind, box, body string) {
		t.Helper()
		if err := c.SaveFlow(kind, box, []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	save("movies", "talk", `{"on":true}`)
	if keep() != "[0 1 2 3 5]" || !config.Bool(c.Config(), "clean.commentary") {
		t.Fatal(keep())
	}
	save("movies", "audio", `{"on":true,"langs":[{"code":"fra-qc","on":true},{"code":"fra","on":false},{"code":"eng","on":true}],"others":false,"order":"language","default":"first","names":"standard"}`)
	if keep() != "[1 0 5]" {
		t.Fatal(keep())
	}
	P := c.EffectivePrefs(Item{App: "radarr", Key: "x"})
	if !P.Audio.PreferVFQ || P.Audio.KeepBetterVFF || !P.Audio.DropOtherLanguages {
		t.Fatal(P.Audio)
	}
	if p := c.EffectivePrefs(Item{App: "sonarr", Key: "y"}); !p.Audio.KeepBetterVFF {
		t.Fatal("the series have their own boxes")
	}
	save("movies", "audio", `{"on":true,"langs":[{"code":"fra-qc","on":true},{"code":"fra","on":true},{"code":"eng","on":true}],"others":true,"order":"quality"}`)
	if keep() != "[0 2 1 5 3]" {
		t.Fatal(keep())
	}
	save("movies", "audio", `{"on":true,"langs":[{"code":"fra","on":false},{"code":"eng","on":false},{"code":"jpn","on":false},{"code":"fra-qc","on":false},{"code":"original","on":false}],"others":false,"order":"file"}`)
	if got := FlowOf(c.Config(), "movies").arrange(l[:4], "eng"); len(got) != 4 {
		t.Fatal("a film never loses all its sound", got)
	}
	save("movies", "audio", `{"on":false,"langs":[{"code":"eng","on":false}],"order":"quality"}`)
	if keep() != "[0 1 2 3 5]" {
		t.Fatal("off: nothing is touched", keep())
	}
	// the older switches and the boxes stay in step
	save("series", "clean", `{"on":true,"posters":true,"fonts":true,"title":true,"tags":true}`)
	old := c.Config()
	_ = c.Cfg.Update(config.Map{"clean": config.Map{"commentary": false, "posters": true}})
	c.FlowFollows(old)
	if FlowOf(c.Config(), "movies").Talk.On || !FlowOf(c.Config(), "series").Clean.Fonts {
		t.Fatal(c.Config()["flow"])
	}
	if f := FlowOf(config.Defaults(), "movies").Clean; f.On || !f.Posters || !f.Fonts || !f.Title || !f.Tags {
		t.Fatal("off, but all ticked for the day it is switched on", f)
	}
	if c.SaveFlow("films", "talk", []byte(`{}`)) == nil || c.SaveFlow("movies", "x", []byte(`{}`)) == nil {
		t.Fatal("unknown box")
	}
}

func TestThePlanFollowsTheBoxes(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "arr_id": 1, "title": "F", "path": "/m/f.mkv", "orig_lang": "eng", "status": "wanted"})
	_ = c.SaveFlow("movies", "audio", []byte(`{"on":true,"langs":[{"code":"fra","on":true},{"code":"eng","on":true},{"code":"deu","on":false}],"others":false,"order":"language","default":"first","names":"standard"}`))
	mk := func() *assembly {
		a := &assembly{c: c, cfg: c.Config(), key: "radarr-1", item: *c.DB.GetItem("radarr-1"), target: "/m/f.mkv", basePath: "/m/f.mkv", donorCh: [][]int{{6, 6}, {2}},
			baseInfo: &media.Info{Audio: []media.AudioTrack{{Lang: "eng", Cls: "truehd", Channels: 8}, {Ordinal: 1, Lang: "ger", Cls: "ac3", Channels: 6}}}}
		a.plan.Base.ID, a.plan.Keep = "existing", []int{0, 1}
		a.plan.Donors = []PlanDonor{{ID: "d", Tracks: []PlanTrack{{Ordinal: 0, Lang: "deu", Cls: "ac3"}, {Ordinal: 1, Lang: "fra", Cls: "ac3"}}}, {ID: "e", Tracks: []PlanTrack{{Ordinal: 0, Lang: "deu", Cls: "aac"}}}}
		a.plan.Order = []planner.OrderItem{{Src: "existing", Ordinal: 0}, {Src: "existing", Ordinal: 1}, {Src: "d", Ordinal: 0}, {Src: "d", Ordinal: 1}, {Src: "e", Ordinal: 0}}
		return a
	}
	a := mk()
	a.treat()
	if fmt.Sprint(a.plan.Keep, a.plan.Order, len(a.plan.Donors), a.donorCh) != "[0] [{d 1} {existing 0}] 1 [[6 6]]" || len(a.plan.Donors[0].Tracks) != 1 {
		t.Fatal(a.plan.Keep, a.plan.Order, a.plan.Donors, a.donorCh)
	}
	_, pos := outputPositions(a.plan)
	if pos[0][0] != 0 {
		t.Fatal(pos)
	}
}

func TestTheReasonSaysThatTheVideoIsTooHeavy(t *testing.T) {
	c, _ := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"preferences": config.Map{"video": config.Map{"remux_cap": config.Map{"enabled": true, "percent": 50.0}}}})
	it := Item{Key: "radarr-1", App: "radarr"}
	was, now := &media.Video{Codec: "h264", Res: "1080p", Kbps: 13000}, &media.Video{Codec: "h264", Res: "1080p", Kbps: 3000}
	if s := c.tooHeavyNote(it, was, now, 5280); s != "" {
		t.Fatal("no Remux is known", s)
	}
	c.DB.SaveRelease("radarr-1", Rel{GUID: "g", Title: "Film.2019.1080p.BluRay.REMUX.AVC.DTS-HD.MA.5.1-X", Size: 17_000_000_000})
	s := c.tooHeavyNote(it, was, now, 5280)
	if !strings.HasPrefix(s, "Your video was refused: at 13.0 Mbps") || !strings.Contains(s, "worked out from the size") || !strings.Contains(s, "The new one is at") {
		t.Fatal(s)
	}
	if s = c.tooHeavyNote(it, now, was, 5280); !strings.HasPrefix(s, "Your video was too light: at 3.0 Mbps it is at 14 % of the Remux, under your minimum of 35 %") {
		t.Fatal(s)
	}
	fine := &media.Video{Codec: "h264", Res: "1080p", Kbps: 8000}
	if s = c.tooHeavyNote(it, fine, was, 5280); s != "" {
		t.Fatal(s)
	}
}

// A real film goes through all the boxes, then a second look finds nothing more to do.
func TestAFilmGoesThroughTheBoxes(t *testing.T) {
	c, dir := newTestCtx(t)
	answeringRadarr(t, c, "radarr", nil)
	tmp := t.TempDir()
	bare, srt, font := filepath.Join(tmp, "bare.mkv"), filepath.Join(tmp, "s.srt"), filepath.Join(tmp, "a.ttf")
	target := filepath.Join(dir, "lib", "Film (2000).mkv")
	makeFilm(t, bare, "10", "1")
	write(t, srt, "1\n00:00:01,000 --> 00:00:02,000\nbonjour\n")
	write(t, font, "not really a font")
	write(t, target, "")
	if out, err := exec.Command("mkvmerge", "-q", "-o", target, "--title", "www.site.com", "--attachment-mime-type", "font/ttf", "--attach-file", font, "--language", "1:eng", bare, "--no-video", "--language", "1:fre", bare,
		"--language", "0:spa", srt, "--language", "0:eng", srt, "--language", "0:fre", srt).CombinedOutput(); err != nil && !strings.Contains(string(out), "UID") {
		t.Fatalf("%v %s", err, out)
	}
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film (2000)", "path": target, "status": "done", "orig_lang": "eng"})
	it := func() Item { return *c.DB.GetItem("radarr-1") }
	if p, err := c.planCleaning(it(), target); p != nil || err != nil {
		t.Fatal("nothing was asked", p, err)
	}
	for box, body := range map[string]string{"audio": `{"on":true,"langs":[{"code":"fra","on":true},{"code":"eng","on":true}],"order":"language","default":"first","names":"standard"}`,
		"subs": `{"on":true,"langs":[{"code":"fra","on":true},{"code":"eng","on":true}],"sdh":true,"forced":true,"images":true,"srt":true}`, "clean": `{"on":true}`} {
		if err := c.SaveFlow("movies", box, []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	plan, err := c.planCleaning(it(), target)
	if err != nil || plan == nil {
		t.Fatal(plan, err)
	}
	storePlan(t, c, "radarr-1", "radarr", target, plan)
	if err := c.Finalize("radarr-1"); err != nil {
		t.Fatal(err)
	}
	mi, err := media.Probe(target, media.DefaultOptions)
	if err != nil || len(mi.Audio) != 2 || mi.Audio[0].Lang != "fra" || !mi.Audio[0].Default || mi.Audio[1].Default || mi.NSub != 2 || mi.NAttach != 0 {
		id, _ := fileCareID(target)
		t.Fatalf("%v %+v %d %d %+v", err, mi.Audio, mi.NSub, mi.NAttach, c.DB.CareGet(id))
	}
	raw, _ := exec.Command("mkvmerge", "-J", target).Output()
	if strings.Contains(string(raw), "www.site.com") || strings.Index(string(raw), `"language": "fre"`) < 0 {
		t.Fatal(string(raw))
	}
	for _, l := range []string{"fr", "en"} {
		if b, err := os.ReadFile(strings.TrimSuffix(target, ".mkv") + "." + l + ".srt"); err != nil || !strings.Contains(string(b), "bonjour") {
			t.Fatal(l, err)
		}
	}
	if p, err := c.planCleaning(it(), target); p != nil || err != nil {
		t.Fatal("again and again", p.Explain, err)
	}
	if err := media.Untitle(target); err != nil {
		t.Fatal("no title to take out is no error", err)
	}
}
