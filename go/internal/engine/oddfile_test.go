//go:build cgo

package engine

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/releases"
)

const oddSecs, oddFPS = 340, 5

// part of a film: from and to are seconds of the original; seed != 1 is another film.
type part struct {
	from, to float64
	seed     uint64
}

type oddRel struct {
	name  string
	size  string   // 1280x720
	parts []part   // nil = the film as it is
	langs []string // of its sounds
	subs  string   // language of its subtitles
	speed string   // of the sound and the picture
}

var oddMade = map[string][]byte{} // (the same few films serve again and again)

func partsOf(parts []part) []part {
	if parts == nil {
		return []part{{0, oddSecs, 1}}
	}
	return parts
}

// makeOdd makes a film whose pictures change every two seconds and never come back.
func makeOdd(t *testing.T, path string, r oddRel) {
	t.Helper()
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	same := r
	same.name = ""
	if b := oddMade[fmt.Sprint(same)]; b != nil {
		_ = os.WriteFile(path, b, 0o644)
		return
	}
	defer func() { oddMade[fmt.Sprint(same)], _ = os.ReadFile(path) }()
	pcm, gray := filepath.Join(t.TempDir(), "s"), filepath.Join(t.TempDir(), "v")
	var snd []int16
	var pic []byte
	for _, p := range partsOf(r.parts) {
		snd = append(snd, filmSound(p.to, p.seed)[int(p.from*SR):]...)
		for i := 0; i < int((p.to-p.from)*oddFPS+0.5); i++ {
			scene := int((p.from + float64(i)/oddFPS) / 2)
			for k := 0; k < 16*9; k++ {
				pic = append(pic, byte(128+110*float64(noiseAt(p.seed*1000003+uint64(scene), k))/0.3))
			}
		}
	}
	f, _ := os.Create(pcm)
	_ = binary.Write(f, binary.LittleEndian, snd)
	f.Close()
	_ = os.WriteFile(gray, pic, 0o644)
	args := []string{"-v", "error", "-y", "-f", "rawvideo", "-pix_fmt", "gray", "-s", "16x9", "-r", fmt.Sprint(oddFPS), "-i", gray, "-f", "s16le", "-ar", fmt.Sprint(SR), "-ac", "1", "-i", pcm}
	if r.subs != "" {
		srt := filepath.Join(t.TempDir(), "s.srt")
		_ = os.WriteFile(srt, []byte("1\n00:00:10,000 --> 00:00:12,000\nBonjour\n"), 0o644)
		args = append(args, "-i", srt)
	}
	vf, af := "scale="+strings.Replace(r.size, "x", ":", 1), "anull"
	if r.speed != "" {
		vf += ",setpts=PTS/" + r.speed
		af = "asetrate=8000*" + r.speed + ",aresample=48000"
	}
	args = append(args, "-map", "0:v")
	for range r.langs {
		args = append(args, "-map", "1:a")
	}
	if r.subs != "" {
		args = append(args, "-map", "2:s", "-c:s", "srt", "-metadata:s:s:0", "language="+r.subs)
	}
	args = append(args, "-vf", vf, "-af", af, "-c:v", "libx264", "-preset", "ultrafast", "-threads", "1", "-g", "10", "-c:a", "ac3", "-ar", "48000", "-ac", "2", "-b:a", "192k")
	for i, l := range r.langs {
		args = append(args, fmt.Sprintf("-metadata:s:a:%d", i), "language="+l)
	}
	if b, err := exec.Command("ffmpeg", append(args, path)...).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, b)
	}
}

// oddLab searches the film for real, with these versions already on the disk, and says what became of it.
func oddLab(t *testing.T, home oddRel, movie string, set config.Map, rels ...oddRel) (c *Ctx, target, journal string, err error) {
	t.Helper()
	needTools(t)
	c, dir := newTestCtx(t)
	target = filepath.Join(dir, "lib", "The Film (2007)", home.name+".mkv")
	makeOdd(t, target, home)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch p := r.URL.Path; {
		case strings.HasSuffix(p, "/movie/1"):
			_, _ = io.WriteString(w, movie)
		case strings.HasSuffix(p, "/moviefile"):
			_, _ = io.WriteString(w, `[{"id":1,"customFormatScore":10}]`)
		case strings.HasSuffix(p, "/parse"):
			_, _ = io.WriteString(w, `{"customFormatScore":10,"customFormats":[],"movie":{"id":1}}`)
		case strings.Contains(p, "/command/"):
			_, _ = io.WriteString(w, `{"status":"completed"}`)
		case strings.HasSuffix(p, "/customformat"), strings.HasSuffix(p, "/qualitydefinition"), strings.HasSuffix(p, "/qualityprofile"):
			_, _ = io.WriteString(w, `[]`)
		default:
			_, _ = io.WriteString(w, `{"id":1}`)
		}
	}))
	t.Cleanup(srv.Close)
	if e := c.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}, "sabnzbd": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"},
		"after": config.Map{"tag_manage": false}, "integrity": config.Map{"new": true}, "search": config.Map{"hunt_best_sound": false}}); e != nil {
		t.Fatal(e)
	}
	if set != nil {
		_ = c.Cfg.Update(set)
	}
	fi, _ := os.Stat(target)
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "The Film", "path": target, "arr_id": 1, "search_id": 1, "orig_lang": "eng", "status": "queued",
		"size": fi.Size(), "mtime": float64(fi.ModTime().UnixNano()) / 1e9, "last_names": Now()})
	for i, r := range rels {
		p, id := filepath.Join(dir, "dl", r.name, r.name+".mkv"), fmt.Sprintf("g%d", i+1)
		makeOdd(t, p, r)
		mi, e := media.Probe(p, media.DefaultOptions)
		if e != nil {
			t.Fatal(e)
		}
		c.DB.SaveRelease("radarr-1", Rel{GUID: id, Title: r.name, Size: mi.Size, Protocol: "usenet", DownloadURL: "http://127.0.0.1:1/" + id, Indexer: "x"})
		v := releases.ApplyProbe(releases.ParseTitle(r.name, nil, "eng", nil), mi, true)
		v.Cache = &releases.Cache{Path: p, Handle: json.RawMessage(`{}`)}
		c.DB.SetReleaseInfo("radarr-1", id, v, 2)
	}
	err = c.processItem("radarr-1", false)
	var l []string
	for _, r := range c.DB.q("SELECT msg FROM logs ORDER BY id") {
		l = append(l, r.Str(0))
	}
	return c, target, strings.Join(l, "\n"), err
}

func film2007(minutes float64, edition string) string {
	return fmt.Sprintf(`{"id":1,"title":"The Film","year":2007,"runtime":%.0f,"movieFile":{"edition":%q}}`, minutes, edition)
}

var (
	enFr     = []string{"eng", "fra"}
	lateHome = []part{{0, 170, 1}, {170.268, oddSecs, 1}} // 268 ms are missing in the middle
)

func planOf(t *testing.T, c *Ctx) *StoredPlan {
	t.Helper()
	it := c.DB.GetItem("radarr-1")
	if it.Plan == "" {
		return nil
	}
	p := &StoredPlan{}
	if err := json.Unmarshal([]byte(it.Plan), p); err != nil {
		t.Fatal(err)
	}
	return p
}

// "Taare Zameen Par", 25 December 2026: seven versions refused, all with the same 268 ms.
func TestTheOddOneIsTheLibraryFile(t *testing.T) {
	home := oddRel{name: "The.Film.2007.720p.WEB.x264-OLD", size: "1280x720", parts: lateHome, langs: enFr}
	one := oddRel{name: "The.Film.2007.1080p.BluRay.x264-ONE", size: "1920x1080", langs: enFr}
	two := oddRel{name: "The.Film.2007.720p.BluRay.x264-TWO", size: "1280x720", langs: enFr}
	c, target, log, err := oddLab(t, home, film2007(oddSecs/60.0, ""), nil, one, two)
	p := planOf(t, c)
	if err != nil || p == nil || p.Whole == nil || p.Base.ID != "g1" || p.Whole.Witness != "g2" || !strings.Contains(log, "Your file is the odd one") {
		t.Fatalf("%v %+v\n%s", err, p, log)
	}
	srt := strings.TrimSuffix(target, ".mkv") + ".fr.srt"
	write(t, srt, "1\n00:00:10,000 --> 00:00:12,000\nA\n\n2\n00:05:00,000 --> 00:05:01,500\nB\n")
	if err := c.Finalize("radarr-1"); err != nil {
		t.Fatalf("%v", err)
	}
	it := c.DB.GetItem("radarr-1")
	mi, err := media.Probe(it.Path, media.DefaultOptions)
	if err != nil || mi.Video.Height != 1080 || len(mi.Audio) != 2 || math.Abs(mi.Duration-oddSecs) > 0.3 || it.Status != "done" {
		t.Fatalf("%v %+v %s", err, mi, it.Status)
	}
	ents, _ := os.ReadDir(filepath.Dir(it.Path))
	subs := ""
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".srt") {
			subs = read(t, filepath.Join(filepath.Dir(it.Path), e.Name()))
		}
	}
	if len(ents) != 2 || !strings.Contains(subs, "00:00:10,000 --> 00:00:12,000") || !strings.Contains(subs, "00:05:00,268 --> 00:05:01,768") {
		t.Fatalf("%s\n%s", lsDir(t, filepath.Dir(it.Path)), subs)
	}
}

// "Tokyo Godfathers": 72 s are missing in the file. The best picture has no French: it comes from the other version that agrees.
func TestTheSoundsComeFromTheVersionsThatAgree(t *testing.T) {
	home := oddRel{name: "The.Film.2007.720p.WEB.x264-OLD", size: "1280x720", parts: []part{{0, 170, 1}, {242, oddSecs, 1}}, langs: enFr}
	one := oddRel{name: "The.Film.2007.1080p.BluRay.x264-ONE", size: "1920x1080", langs: []string{"eng"}}
	two := oddRel{name: "The.Film.2007.MULTi.720p.BluRay.x264-TWO", size: "1280x720", langs: enFr}
	c, _, log, err := oddLab(t, home, film2007(oddSecs/60.0, ""), nil, one, two)
	p := planOf(t, c)
	if err != nil || p == nil || p.Whole == nil || p.Base.ID != "g1" || len(p.Donors) != 1 || p.Donors[0].ID != "g2" {
		t.Fatalf("%v %+v\n%s", err, p, log)
	}
	if err := c.Finalize("radarr-1"); err != nil {
		t.Fatal(err)
	}
	mi, err := media.Probe(c.DB.GetItem("radarr-1").Path, media.DefaultOptions)
	if err != nil || mi.Video.Height != 1080 || len(mi.Audio) != 2 || mi.Audio[0].Lang == mi.Audio[1].Lang || math.Abs(mi.Duration-oddSecs) > 0.3 {
		t.Fatalf("%v %+v", err, mi)
	}
}

// Every doubt leaves the file alone: nothing is planned, and it is still there, byte for byte.
func TestADoubtKeepsTheLibraryFile(t *testing.T) {
	home := oddRel{name: "The.Film.2007.720p.WEB.x264-OLD", size: "1280x720", parts: lateHome, langs: enFr}
	one := oddRel{name: "The.Film.2007.1080p.BluRay.x264-ONE", size: "1920x1080", langs: enFr}
	two := oddRel{name: "The.Film.2007.720p.BluRay.x264-TWO", size: "1280x720", langs: enFr}
	with := func(r oddRel, f func(*oddRel)) oddRel { f(&r); return r }
	right := film2007(oddSecs/60.0, "")
	longer := []part{{0, 150, 1}, {0, 30, 9}, {150, oddSecs, 1}} // a scene that the theatrical cut has not
	shorter := []part{{0, 170, 1}, {230, oddSecs, 1}}
	for _, x := range []struct {
		name  string
		home  oddRel
		movie string
		rels  []oddRel
		set   config.Map
		why   string
	}{
		{"the setting is off", home, right, []oddRel{one, two}, config.Map{"checks": config.Map{"odd_file": false}}, "drifts by"},
		{"Radarr says that yours is a director's cut", home, film2007(oddSecs/60.0, "Director's Cut"), []oddRel{one, two}, nil, "not the same edition"},
		{"the name of yours says extended", with(home, func(r *oddRel) { r.name = "The.Film.2007.Extended.720p.WEB.x264-OLD" }), right, []oddRel{one, two}, nil, "DECISION: no improvement"},
		{"yours has a scene more, and nothing says so", with(home, func(r *oddRel) { r.parts = longer }), film2007((oddSecs+30)/60.0, ""), []oddRel{one, two}, nil, ""},
		{"yours has another scene of the same length", with(home, func(r *oddRel) { r.parts = []part{{0, 100, 1}, {100, 120, 9}, {120, 170, 1}, {170.268, oddSecs, 1}} }), right, []oddRel{one, two}, nil, "another scene at 0:01:4"},
		{"another film of the same year", with(home, func(r *oddRel) { r.parts = []part{{0, oddSecs, 3}} }), right, []oddRel{one, two}, nil, ""},
		{"yours runs at 25 images per second", with(home, func(r *oddRel) { r.parts, r.speed = nil, "1.0416667" }), right, []oddRel{one, two}, nil, ""},
		{"no version has your French", home, right, []oddRel{with(one, func(r *oddRel) { r.langs = []string{"eng"} }), with(two, func(r *oddRel) { r.langs = []string{"eng"} })}, nil, ""},
		{"only one group", home, right, []oddRel{one, with(two, func(r *oddRel) { r.name = "The.Film.2007.720p.BluRay.x264-ONE" })}, nil, "no version of another group"},
		{"the two do not agree with each other", home, right, []oddRel{one, with(two, func(r *oddRel) { r.parts = []part{{0, 90, 1}, {90.7, oddSecs, 1}} })}, nil, "no version of another group"},
		{"as many versions last like yours", with(home, func(r *oddRel) { r.parts = shorter }), right, []oddRel{one, two,
			{name: "The.Film.2007.720p.WEB.x264-THREE", size: "1280x720", parts: shorter, langs: enFr}, {name: "The.Film.2007.720p.WEB.x264-FOUR", size: "1280x720", parts: shorter, langs: enFr}}, nil, "two editions"},
		{"your subtitles would be lost", with(home, func(r *oddRel) { r.parts, r.subs = []part{{0, 170, 1}, {172.5, oddSecs, 1}}, "fra" }), right, []oddRel{one, two}, nil, "the subtitles that are in your file"},
		{"another length than Radarr announces", home, film2007(20, ""), []oddRel{one, two}, nil, "what Radarr announces"},
		{"another year", home, strings.Replace(right, "2007", "1999", 1), []oddRel{one, two}, nil, "the year"},
	} {
		t.Run(x.name, func(t *testing.T) {
			c, target, log, err := oddLab(t, x.home, x.movie, x.set, x.rels...)
			if p := planOf(t, c); p != nil {
				t.Fatalf("planned: %+v\n%s", p, log)
			}
			if err == nil || !strings.Contains(log, x.why) || !exists(target) {
				t.Fatalf("%v, wanted %q\n%s", err, x.why, log)
			}
			if x.why == "" {
				t.Logf("%v\n%s", err, log)
			}
		})
	}
}

func TestTheWordsOfAnEdition(t *testing.T) {
	for _, x := range [][3]string{{"The.Film.2007.Directors.Cut.1080p-A", "The Film", "directors"}, {"The.Film.2007.1080p-A", "The Film", ""},
		{"The.Film.2007.Theatrical.Cut.1080p-A", "The Film", ""}, {"Special.Forces.2011.1080p-A", "Special Forces", ""}, {"Alien (1979) {edition-Director's Cut}", "Alien", "director s"},
		{"Kill.Bill.Vol.1.2003-A", "Kill Bill: Vol. 1", ""}, {"The.Film.2007.UNRATED.EXTENDED-A", "The Film", "extended unrated"}, {"The.Film.2007.IMAX-A", "The Film", "imax"}} {
		if got := cutWords(x[0], x[1]); got != x[2] {
			t.Errorf("%s: %q", x[0], got)
		}
	}
}
