//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/store"
)

// The whole engine, with real (small) films, in a program of its own that is killed again and again, while Radarr and
// SABnzbd come and go, downloads fail, films are replaced from outside, and work is cancelled. Afterwards everything must
// come to rest by itself, and not one film may be missing or cut. SCHED_CHAOS=300 runs it for 300 seconds.

const chaosFilms = 6

var reChaos = regexp.MustCompile(`Film[ .](\d+)[ .]`)

// chaosPath is where the film really is, whatever its name.
func chaosPath(dir string, i int) string {
	l, _ := filepath.Glob(filepath.Join(dir, "lib", fmt.Sprintf("Film %d", i), "*.mkv"))
	for _, p := range l {
		if !strings.Contains(p, ".audiograft-") {
			return p
		}
	}
	return ""
}

func TestChaosEngine(t *testing.T) { // the program that is killed
	dir := os.Getenv("SCHED_CHILD")
	if dir == "" {
		t.Skip("only started by TestChaos")
	}
	seed, _ := strconv.ParseInt(os.Getenv("SCHED_SEED"), 10, 64)
	calm := os.Getenv("SCHED_CALM") != ""
	rnd := rand.New(rand.NewSource(seed))
	checkTick, careTick = 50*time.Millisecond, 50*time.Millisecond
	db, err := OpenDB(filepath.Join(dir, "e.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.ResetStale()
	c := NewCtx(config.Open(filepath.Join(dir, "settings.json")), db, nil)
	c.Sleep = func(d time.Duration) { time.Sleep(max(d/50, 10*time.Millisecond)) }
	w := NewWorker(c, Hooks{Scan: func() error { return nil }, Entries: func(string) (out []store.Entry) {
		for i := 1; i <= chaosFilms; i++ {
			p := chaosPath(dir, i)
			mi, err := media.Probe(p, media.DefaultOptions)
			if p == "" || err != nil {
				continue
			}
			e := store.Entry{Video: mi.Video, Audio: mi.Audio, Duration: mi.Duration, Status: "analysed"}
			e.Key, e.App, e.ArrID, e.SearchID, e.Title, e.Path, e.Size, e.OrigLang = fmt.Sprintf("radarr-%d", i), "radarr", i, i, fmt.Sprintf("Film %d (2000)", i), p, mi.Size, "eng"
			out = append(out, e)
		}
		return out
	}})
	w.tick = 200 * time.Millisecond
	w.Start()
	for {
		time.Sleep(time.Second)
		_ = db.x("UPDATE items SET updated=updated-3600 WHERE status IN ('failed','no_source')") // the hours go by faster
		w.mu.Lock()
		if n := w.lastRetry; !n.IsZero() {
			w.lastRetry = n.Add(-20 * time.Second) // (read by the scheduler alone, a test may be a little rude)
		}
		w.mu.Unlock()
		if calm {
			continue
		}
		k := fmt.Sprintf("radarr-%d", 1+rnd.Intn(chaosFilms))
		switch rnd.Intn(14) {
		case 0, 1:
			if it := db.GetItem(k); it != nil && (it.Status == "running" || it.Status == "queued") {
				c.Cancel(k, rnd.Intn(3) > 0)
			}
		case 2:
			w.Submit("scan", "")
		case 3:
			c.WantAgain(k, "again")
		case 4:
			w.SetDraining(true)
			time.AfterFunc(2*time.Second, func() { w.SetDraining(false) })
		}
	}
}

// chaosWorld is everything around the engine: it survives the kills.
type chaosWorld struct {
	mu            sync.Mutex
	dir           string
	rnd           *rand.Rand
	jobs          map[string]*chaosJob
	n             int
	radarr, sab   atomic.Bool // away
	twice, served atomic.Int32
}

type chaosJob struct {
	id, name, path, cat string
	film                int
	bad                 bool
	at                  time.Time
	done                bool
}

func (x *chaosWorld) serveRadarr(w http.ResponseWriter, r *http.Request) {
	if x.radarr.Load() {
		http.Error(w, "restarting", 503)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	p := strings.TrimPrefix(r.URL.Path, "/api/v3/")
	switch {
	case p == "parse":
		id := 0
		if m := reChaos.FindStringSubmatch(r.URL.Query().Get("title")); m != nil {
			id, _ = strconv.Atoi(m[1])
		}
		fmt.Fprintf(w, `{"customFormatScore":100,"movie":{"id":%d},"customFormats":[],"languages":[{"name":"English"},{"name":"French"}]}`, id)
	case p == "release":
		i := r.URL.Query().Get("movieId")
		var l []map[string]any
		for k, v := range []string{"MULTi.TrueHD.Atmos.7.1.x264-BAD", "MULTi.TrueHD.7.1.x264-GOOD", "MULTi.DTS-HD.MA.5.1.x264-OTHER"} {
			l = append(l, map[string]any{"guid": "g" + i + v[len(v)-3:], "title": "Film." + i + ".2000.1080p.BluRay." + v, "protocol": "usenet", "indexer": "Idx", "size": float64(2<<30 - k),
				"downloadUrl": "http://x.invalid/" + i + "/" + v[len(v)-3:], "customFormatScore": float64(300 - k), "rejections": []any{},
				"languages": []any{map[string]any{"name": "English"}, map[string]any{"name": "French"}}})
		}
		_ = json.NewEncoder(w).Encode(l)
	case strings.HasPrefix(p, "command/"):
		_, _ = w.Write([]byte(`{"status":"completed"}`))
	case p == "moviefile":
		i, _ := strconv.Atoi(r.URL.Query().Get("movieId"))
		q := chaosPath(x.dir, i)
		_ = json.NewEncoder(w).Encode([]map[string]any{{"id": 1, "movieId": i, "customFormatScore": 100, "path": q, "relativePath": filepath.Base(q)}})
	case p == "customformat", p == "qualitydefinition", p == "qualityprofile", p == "queue", p == "command" && r.Method == "GET":
		_, _ = w.Write([]byte(`[]`))
	case strings.HasPrefix(p, "movie/"):
		fmt.Fprintf(w, `{"id":%s,"hasFile":true}`, strings.TrimPrefix(p, "movie/"))
	default:
		_, _ = w.Write([]byte(`{"id":1,"version":"5"}`))
	}
}

func (x *chaosWorld) serveSab(w http.ResponseWriter, r *http.Request) {
	if x.sab.Load() {
		http.Error(w, "restarting", 503)
		return
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	q := r.URL.Query()
	queue, hist := []map[string]any{}, []map[string]any{}
	for _, j := range x.jobs {
		age := time.Since(j.at)
		switch {
		case age < 1500*time.Millisecond:
			queue = append(queue, map[string]any{"nzo_id": j.id, "filename": j.name, "status": "Downloading", "percentage": "40", "mb": "2000", "cat": j.cat})
		case j.bad:
			hist = append(hist, map[string]any{"nzo_id": j.id, "name": j.name, "status": "Failed", "fail_message": "Aborted, cannot be completed", "category": j.cat, "completed": float64(j.at.Unix() + 2)})
		default:
			if !j.done {
				j.done = true
				_ = os.MkdirAll(filepath.Dir(j.path), 0o755)
				chaosCopy(filepath.Join(x.dir, "master", fmt.Sprintf("%d%s.mkv", j.film, j.name[len(j.name)-3:])), j.path)
			}
			hist = append(hist, map[string]any{"nzo_id": j.id, "name": j.name, "status": "Completed", "storage": filepath.Dir(j.path), "category": j.cat, "completed": float64(j.at.Unix() + 2)})
		}
	}
	var out any = map[string]any{"status": true}
	switch {
	case q.Get("mode") == "version":
		out = map[string]any{"version": "4.5"}
	case q.Get("mode") == "addurl":
		x.n++
		link := strings.Split(q.Get("name"), "/")
		film, _ := strconv.Atoi(link[len(link)-2])
		kind := link[len(link)-1]
		j := &chaosJob{id: fmt.Sprintf("SAB_%d", x.n), name: q.Get("nzbname") + "." + kind, cat: q.Get("cat"), film: film, at: time.Now(), bad: kind == "BAD" || x.rnd.Intn(5) == 0}
		j.path = filepath.Join(x.dir, "dl", "audiograft", fmt.Sprintf("Film.%d.2000.%s.%d", film, kind, x.n), fmt.Sprintf("Film.%d.2000.1080p.%s.mkv", film, kind))
		x.jobs[j.id] = j
		x.served.Add(1)
		out = map[string]any{"status": true, "nzo_ids": []string{j.id}}
	case q.Get("name") == "delete":
		if j := x.jobs[q.Get("value")]; j != nil {
			_ = os.RemoveAll(filepath.Dir(j.path))
			delete(x.jobs, j.id)
		}
	case q.Get("mode") == "queue":
		out = map[string]any{"queue": map[string]any{"slots": queue, "paused": false, "status": "Downloading", "kbpersec": "5000"}}
	case q.Get("mode") == "history":
		out = map[string]any{"history": map[string]any{"slots": hist}}
	case q.Get("mode") == "get_config":
		out = map[string]any{"config": map[string]any{}}
	}
	_ = json.NewEncoder(w).Encode(out)
}

func chaosCopy(from, to string) {
	in, err := os.Open(from)
	if err != nil {
		panic(err)
	}
	defer in.Close()
	out, err := os.Create(to + ".new")
	if err != nil {
		panic(err)
	}
	_, _ = io.Copy(out, in)
	_ = out.Close()
	_ = os.Rename(to+".new", to)
}

func TestChaos(t *testing.T) {
	secs, _ := strconv.Atoi(os.Getenv("SCHED_CHAOS"))
	if secs == 0 {
		t.Skip("SCHED_CHAOS = how many seconds")
	}
	needTools(t)
	seed := time.Now().UnixNano()
	if s, err := strconv.ParseInt(os.Getenv("SCHED_SEED"), 10, 64); err == nil {
		seed = s
	}
	t.Logf("SCHED_SEED=%d", seed)
	dir := t.TempDir()
	x := &chaosWorld{dir: dir, rnd: rand.New(rand.NewSource(seed)), jobs: map[string]*chaosJob{}}
	rnd := rand.New(rand.NewSource(seed + 1))
	_ = os.MkdirAll(filepath.Join(dir, "master"), 0o755)
	for i := 1; i <= chaosFilms; i++ {
		_ = os.MkdirAll(filepath.Join(dir, "lib", fmt.Sprintf("Film %d", i)), 0o755)
		for _, k := range []struct{ name, seed string }{{"OOD", fmt.Sprint(i)}, {"HER", fmt.Sprint(i + 50)}} {
			sh(t, "ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc=size=1920x1080:rate=5:duration=120", "-f", "lavfi", "-i", "anoisesrc=r=48000:a=0.4:seed="+k.seed+":duration=120",
				"-f", "lavfi", "-i", "anoisesrc=r=48000:a=0.4:seed="+fmt.Sprint(i+90)+":duration=120", "-map", "0:v", "-map", "1:a", "-map", "2:a", "-c:v", "libx264", "-preset", "ultrafast", "-c:a", "ac3",
				"-metadata:s:a:0", "language=eng", "-metadata:s:a:1", "language=fre", filepath.Join(dir, "master", fmt.Sprintf("%d%s.mkv", i, k.name)))
		}
		makeFilm(t, filepath.Join(dir, "master", fmt.Sprintf("%dold.mkv", i)), "120", fmt.Sprint(i))
		chaosCopy(filepath.Join(dir, "master", fmt.Sprintf("%dold.mkv", i)), filepath.Join(dir, "lib", fmt.Sprintf("Film %d", i), fmt.Sprintf("Film %d (2000).mkv", i)))
	}
	radarr, sab := httptest.NewServer(http.HandlerFunc(x.serveRadarr)), httptest.NewServer(http.HandlerFunc(x.serveSab))
	defer radarr.Close()
	defer sab.Close()
	if err := config.Open(filepath.Join(dir, "settings.json")).Update(config.Map{
		"radarr":      config.Map{"enabled": true, "url": radarr.URL, "api_key": "k"},
		"sabnzbd":     config.Map{"enabled": true, "url": sab.URL, "api_key": "k", "category": "audiograft"},
		"search":      config.Map{"protocol_priority": "usenet_only", "probe_mode": "none"},
		"preferences": config.Map{"audio": config.Map{"languages": []any{"eng", "fre"}}},
		"mode":        "auto", "auto_search": true, "search_confirmed": true, "after": config.Map{"tag_manage": false}, "download": config.Map{"keep_free_gb": float64(1)}, "integrity": config.Map{"new": true, "library": false},
	}); err != nil {
		t.Fatal(err)
	}
	start := func(calm string) *exec.Cmd {
		cmd := exec.Command(os.Args[0], "-test.run", "^TestChaosEngine$", "-test.timeout", "2h")
		cmd.Env = append(os.Environ(), "SCHED_CHILD="+dir, "SCHED_CALM="+calm, fmt.Sprintf("SCHED_SEED=%d", rnd.Int63()))
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
		out, _ := os.OpenFile(filepath.Join(dir, "out.txt"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		cmd.Stdout, cmd.Stderr = out, out
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		return cmd
	}
	kill := func(cmd *exec.Cmd) {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // with its ffmpeg and mkvmerge, like a container
		_ = cmd.Wait()
	}
	whole := func(when string) { // each film is there, whole, under its name or as the backup of a swap under way
		for i := 1; i <= chaosFilms; i++ {
			l, _ := filepath.Glob(filepath.Join(dir, "lib", fmt.Sprintf("Film %d", i), "*"))
			ok := false
			for _, p := range l {
				if strings.Contains(p, ".audiograft-tmp") {
					continue
				}
				mi, err := media.Probe(p, media.Options{})
				ok = ok || err == nil && mi.Duration > 119
			}
			if !ok {
				all, _ := filepath.Glob(filepath.Join(dir, "*", "*", "*"))
				said, _ := os.ReadFile(filepath.Join(dir, "out.txt"))
				t.Fatalf("%s: film %d is missing or cut: %v\nall there is: %v\n%s", when, i, l, all, said[max(0, len(said)-3000):])
			}
		}
	}
	kills, replaced := 0, 0
	for end := time.Now().Add(time.Duration(secs) * time.Second); time.Now().Before(end); kills++ {
		cmd := start("")
		for stop := time.Now().Add(time.Duration(2000+rnd.Intn(28000)) * time.Millisecond); time.Now().Before(stop); time.Sleep(500 * time.Millisecond) {
			x.radarr.Store(rnd.Intn(12) == 0)
			x.sab.Store(rnd.Intn(12) == 0)
			if i := 1 + rnd.Intn(chaosFilms); rnd.Intn(60) == 0 { // Radarr takes another version
				if p := chaosPath(dir, i); p != "" {
					chaosCopy(filepath.Join(dir, "master", fmt.Sprintf("%dold.mkv", i)), p)
					replaced++
				}
			}
		}
		kill(cmd)
		whole(fmt.Sprintf("after kill %d", kills+1))
	}
	x.radarr.Store(false)
	x.sab.Store(false)
	cmd := start("1")
	db, err := OpenDB(filepath.Join(dir, "e.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	quiet, left := 0, ""
	for moved := time.Now(); quiet < 20 && time.Since(moved) < 4*time.Minute; time.Sleep(time.Second) { // (a slow machine takes its time)
		was := left
		left = ""
		for _, it := range db.ListItems() {
			if busyStatus(it.Status) || it.Status == "wanted" {
				left += fmt.Sprintf("%s %s '%s' (%s) checked %.0f; ", it.Key, it.Status, it.Step, it.Note, it.Checked)
			}
		}
		if left != was {
			moved = time.Now()
		}
		if quiet++; left != "" || len(db.JobsOpen()) > 0 {
			quiet = 0
		}
	}
	kill(cmd)
	how := map[string]int{}
	for _, it := range db.ListItems() {
		how[it.Status]++
		if !exists(it.Path) {
			t.Errorf("%s: the database says %s, which is not there", it.Key, it.Path)
		}
	}
	warned := db.q("SELECT msg FROM logs WHERE msg LIKE 'Nothing was working%' OR msg LIKE '%failed: runtime%' OR msg LIKE 'scheduler:%'")
	t.Logf("%d kills, %d films replaced from outside, %d downloads, %d changes applied; at the end %v; odd: %d", kills, replaced, x.served.Load(), db.ChangeCounts()["applied"], how, len(warned))
	for _, r := range warned {
		t.Logf("odd: %s", r.Str(0))
	}
	if left != "" || len(db.JobsOpen()) > 0 {
		t.Errorf("not at rest: %s jobs %v", left, db.JobsOpen())
	}
	whole("at the end")
	_ = filepath.Walk(filepath.Join(dir, "lib"), func(p string, fi os.FileInfo, err error) error {
		if err == nil && strings.Contains(p, ".audiograft-") {
			t.Errorf("left behind: %s (%d bytes)", p, fi.Size())
		}
		return nil
	})
	if b, _ := os.ReadFile(filepath.Join(dir, "out.txt")); strings.Contains(string(b), "panic:") || strings.Contains(string(b), "fatal error") {
		t.Errorf("the program crashed: %s", string(b)[strings.Index(string(b), "panic:")+0:][:1500])
	}
	if t.Failed() {
		for _, l := range db.Logs("", 0, 80) {
			t.Logf("%s [%s] %s: %.200s", time.Unix(int64(l.TS), 0).Format("15:04:05"), l.Level, l.Key, l.Msg)
		}
	}
}
