//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/penalties"
	"github.com/flipou83/audiograft/internal/planner"
	"github.com/flipou83/audiograft/internal/releases"
)

func TestDiskGuard(t *testing.T) {
	c, dir := newTestCtx(t)
	dl := filepath.Join(dir, "downloads", "audiograft")
	_ = os.MkdirAll(dl, 0o755)
	free, total := 900.0, 1800.0
	c.disk.stat = func(string) (float64, float64, bool) { return free, total, true }
	if c.checkDisk() || c.Disk() != nil {
		t.Fatal("no known folder: no opinion")
	}
	_ = c.Cfg.Update(config.Map{"after": config.Map{"cleanup_dirs": []any{dl}}, "auto_search": true, "search_confirmed": true})
	if c.checkDisk() || c.diskLow() || c.Disk().KeepGB != 200 {
		t.Fatalf("%+v", c.Disk())
	}
	free = 190
	if !c.checkDisk() || !c.diskLow() {
		t.Fatal("must stop and clean")
	}
	if c.checkDisk() {
		t.Fatal("one cleanup a minute")
	}
	free = 210
	if c.checkDisk(); !c.diskLow() {
		t.Fatal("it must not start again right at the limit")
	}
	// a file only prepared gives its kept versions up when the cleanup was not enough; one waiting for approval does not
	for i, st := range []string{"ready", "ready", "awaiting_approval"} {
		k := fmt.Sprintf("radarr:%d", i)
		c.DB.UpsertItem(k, F{"app": "radarr", "title": k, "status": st})
		c.DB.SaveRelease(k, Rel{GUID: "g", Title: "R", Protocol: "usenet", Size: int64(i+1) * 1e10})
		h, _ := json.Marshal(Handle{Client: "sab", ID: k})
		c.DB.SetReleaseInfo(k, "g", releases.View{Cache: &releases.Cache{Handle: h}}, 2)
	}
	c.disk.st.Since = Now() - 600
	c.checkDisk()
	left := ""
	for i := 0; i < 3; i++ {
		if viewOf(c.DB.ListReleases(fmt.Sprintf("radarr:%d", i))[0]).Cache != nil {
			left += fmt.Sprint(i)
		}
	}
	if left != "02" {
		t.Fatalf("still kept: %s (only the biggest of the prepared ones goes)", left)
	}
	free = 260
	if c.checkDisk(); c.diskLow() {
		t.Fatal("must start again")
	}
	total = 400
	if c.checkDisk(); c.Disk().KeepGB != 60 {
		t.Fatalf("a small drive keeps 15 %%: %+v", c.Disk())
	}
	_ = c.Cfg.Update(config.Map{"download": config.Map{"keep_free_gb": 0}})
	free = 5
	if c.checkDisk(); c.diskLow() {
		t.Fatal("switched off")
	}
}

func TestZeroFormatsOnceInTheProfiles(t *testing.T) {
	c, _ := newTestCtx(t)
	score, puts := -10000.0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PUT" {
			puts++
			var p map[string]any
			_ = json.NewDecoder(r.Body).Decode(&p)
			l := p["formatItems"].([]any)
			score = l[0].(map[string]any)["score"].(float64)
			if l[1].(map[string]any)["score"].(float64) != -5000 || p["cutoff"].(float64) != 7 || !strings.HasSuffix(r.URL.Path, "/qualityprofile/4") {
				t.Errorf("something else changed: %v", p)
			}
			return
		}
		fmt.Fprintf(w, `[{"id":4,"name":"4K","cutoff":7,"formatItems":[{"format":1,"name":"No Audio","score":%v},{"format":2,"name":"LQ","score":-5000}]}]`, score)
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}, "after": config.Map{"zero_formats": []any{"no audio"}}})
	c.ZeroFormats()
	if score != 0 || puts != 1 {
		t.Fatalf("score %v, %d changes", score, puts)
	}
	score = -50 // the owner changed his mind
	c.ZeroFormats()
	if score != -50 || puts != 1 {
		t.Fatal("his choice must stay")
	}
	ps := penaltySettings(c.Config())
	total := -9000.0
	rel := penalties.Release{Title: "F.2020.1080p-G", CustomFormats: []string{"No Audio"}, Score: &total}
	if w := penalties.VideoBlockReasons(ps, rel, releases.View{}, map[string]int{"No Audio": -10000}); len(w) != 0 {
		t.Fatal(w)
	}
	rel.CustomFormats = append(rel.CustomFormats, "LQ")
	if w := penalties.VideoBlockReasons(ps, rel, releases.View{}, map[string]int{"No Audio": -10000, "LQ": -5000}); len(w) != 1 {
		t.Fatal(w)
	}
}

func TestOffTopicIndexers(t *testing.T) {
	c, _ := newTestCtx(t)
	all := []clients.Indexer{{ID: 1, Name: "Good", Movies: true, TV: true}, {ID: 2, Name: "Linux", Movies: false, TV: false}, {ID: 3, Name: "Empty", Movies: true, TV: true}}
	names := func(tv bool) string {
		out, _ := c.offTopic("", all, tv)
		s := ""
		for _, x := range out {
			s += x.Name + " "
		}
		return s
	}
	if names(false) != "Good Empty " {
		t.Fatal(names(false))
	}
	for i := 0; i < uselessAfter; i++ {
		c.yielded(map[string]int{yieldName(all[2], false): 0}) // nobody had this film: it says nothing
	}
	if names(false) != "Good Empty " {
		t.Fatal("blamed for films nobody has")
	}
	for i := 0; i < uselessAfter; i++ {
		c.yielded(map[string]int{yieldName(all[0], false): 5, yieldName(all[2], false): 0})
	}
	if names(false) != "Good " || names(true) != "Good Empty " {
		t.Fatal(names(false), names(true))
	}
	c.health.yields = nil // a restart
	if names(false) != "Good " {
		t.Fatal("forgotten at the restart")
	}
	c.yields()[yieldName(all[2], false)].Rest = Now() - 1 // a week later it is asked again, and has something
	c.yielded(map[string]int{yieldName(all[2], false): 2})
	if names(false) != "Good Empty " {
		t.Fatal("must come back")
	}
	only := []clients.Indexer{{ID: 9, Name: "X"}}
	if out, _ := c.offTopic("", only, false); len(out) != 1 {
		t.Fatal("never without any indexer")
	}
}

func TestCommentaryByItsMarkAndNewWishes(t *testing.T) {
	if !planner.IsCommentary(&media.AudioTrack{Title: "Stereo", Comment: true}) || planner.IsCommentary(&media.AudioTrack{Title: "English DD 5.1"}) {
		t.Fatal("commentary")
	}
	c, _ := newTestCtx(t)
	c.cleanWishes()
	c.DB.CareSet(CareRow{ID: "a", Key: "k", State: "ok", Cleaned: 1})
	c.cleanWishes()
	if c.DB.CareGet("a").Cleaned != 1 {
		t.Fatal("nothing changed: not done again")
	}
	_ = c.Cfg.Update(cleanAll)
	c.cleanWishes()
	if r := c.DB.CareGet("a"); r.Cleaned != 0 || r.State != "ok" {
		t.Fatalf("%+v", r)
	}
}
