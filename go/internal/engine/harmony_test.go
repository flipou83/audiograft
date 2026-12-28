//go:build cgo

package engine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
)

// fakeArr keeps what it is sent, like Radarr and Prowlarr do.
type fakeArr struct {
	*httptest.Server
	rows   map[string][]map[string]any
	online bool // the qBittorrent behind it
	next   int
	calls  []string
}

func newFakeArr(t *testing.T) *fakeArr {
	f := &fakeArr{rows: map[string][]map[string]any{}, online: true, next: 100}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/api/v3/"), "/api/v1/")
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		out := func(x any) { _ = json.NewEncoder(w).Encode(x) }
		if strings.HasSuffix(p, "transfer/info") {
			out(map[string]any{"connection_status": map[bool]string{true: "connected", false: "disconnected"}[f.online]})
			return
		}
		if r.Method != "GET" {
			f.calls = append(f.calls, r.Method+" "+p)
		}
		if kind, ok := strings.CutSuffix(p, "/editor"); ok {
			for _, x := range f.rows[kind] {
				for _, id := range append(body["movieIds"].([]any), []any{}...) {
					if jint(x, "id") == int(id.(float64)) {
						have, _ := x["tags"].([]any)
						x["tags"] = append(have, body["tags"].([]any)...)
					}
				}
			}
			return
		}
		if p == "importlist/testall" {
			res, code := []any{}, 200
			for _, x := range f.rows["importlist"] {
				fails := []any{}
				if x["implementation"] == "IMDbListImport" || x["name"] == "Gone" {
					fails, code = append(fails, map[string]any{"errorMessage": "Unable to connect to import list"}), 400
				} else if x["name"] == "Hollow" {
					fails, code = append(fails, map[string]any{"errorMessage": "No results were returned", "isWarning": true}), 400
				}
				res = append(res, map[string]any{"id": x["id"], "validationFailures": fails})
			}
			w.WriteHeader(code)
			out(res)
			return
		}
		kind, id := p, ""
		if i := strings.LastIndex(p, "/"); i > 0 && strings.Trim(p[i+1:], "0123456789") == "" {
			kind, id = p[:i], p[i+1:]
		}
		at := slices.IndexFunc(f.rows[kind], func(x map[string]any) bool { return fmt.Sprint(jint(x, "id")) == id })
		switch {
		case r.Method == "GET" && id == "" && strings.HasPrefix(kind, "config/"):
			out(f.rows[kind][0])
		case r.Method == "GET" && id == "":
			out(append([]map[string]any{}, f.rows[kind]...))
		case r.Method == "POST":
			if u, _ := fieldValue(body, "url").(string); kind == "importlist" && strings.Contains(u, "/api/list/") {
				if resp, err := http.Get(u); err != nil || resp.StatusCode != 200 {
					w.WriteHeader(400)
					return
				}
			}
			if u, _ := fieldValue(body, "baseUrl").(string); u != "" {
				_, _ = http.Get(u)
			}
			if kind == "notification" { // it tries the address first
				u, _ := fieldValue(body, "url").(string)
				resp, err := http.Post(u, "application/json", strings.NewReader(`{"eventType":"Test"}`))
				if err != nil || resp.StatusCode != 200 {
					w.WriteHeader(400)
					return
				}
			}
			f.next++
			body["id"] = float64(f.next)
			f.rows[kind] = append(f.rows[kind], body)
			out(body)
		case at < 0:
			w.WriteHeader(404)
		case r.Method == "GET":
			out(f.rows[kind][at])
		case r.Method == "PUT":
			f.rows[kind][at] = body
			out(body)
		case r.Method == "DELETE":
			f.rows[kind] = slices.Delete(f.rows[kind], at, at+1)
		}
	}))
	t.Cleanup(f.Close)
	return f
}

func fields(kv ...any) (l []any) {
	for i := 0; i < len(kv); i += 2 {
		l = append(l, map[string]any{"name": kv[i], "value": kv[i+1]})
	}
	return
}

func accord(c *Ctx, id string) Accord {
	for _, a := range c.Harmony() {
		if a.ID == id {
			return a
		}
	}
	return Accord{}
}

func harmonyCtx(t *testing.T) (*Ctx, *fakeArr) {
	c, _ := newTestCtx(t)
	f := newFakeArr(t)
	f.rows["qualityprofile"] = []map[string]any{{"id": 1.0, "name": "4K", "upgradeAllowed": true}, {"id": 2.0, "name": "Old", "upgradeAllowed": false}}
	f.rows["config/mediamanagement"] = []map[string]any{{"id": 1.0, "downloadPropersAndRepacks": "preferAndUpgrade"}}
	f.rows["config/importlist"] = []map[string]any{{"id": 1.0, "listSyncLevel": "keepAndUnmonitor"}}
	if err := c.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": f.URL, "api_key": "k"}, "sonarr": config.Map{"enabled": false}, "prowlarr": config.Map{"enabled": true, "url": f.URL, "api_key": "k"},
		"qbittorrent": config.Map{"enabled": true, "url": f.URL}, "qbittorrent2": config.Map{"url": ""}}); err != nil {
		t.Fatal(err)
	}
	return c, f
}

func TestTheReplacementsAreBlockedAndPutBack(t *testing.T) {
	c, f := harmonyCtx(t)
	const id = "upgrades_radarr"
	if a := accord(c, id); a.State != "todo" || fmt.Sprint(a.Lines) != "[4K Propers and Repacks]" || c.Sealed("radarr") || len(f.calls) != 0 {
		t.Fatal(a, f.calls)
	}
	if err := c.SetAccord(id, true, ""); err != nil {
		t.Fatal(err)
	}
	if a := accord(c, id); a.State != "done" || !a.Back || !c.Sealed("radarr") || f.rows["qualityprofile"][0]["upgradeAllowed"] != false || f.rows["config/mediamanagement"][0]["downloadPropersAndRepacks"] != "doNotPrefer" {
		t.Fatal(a, f.rows)
	}
	// the points have nothing to protect any more
	if n, _, _ := c.pointedName(Item{App: "radarr", ProfileID: 1}, "Film.2020.AudioGraft", nil, 0); n != "" {
		t.Fatal(n)
	}
	// Profilarr ticks the box again: said, not forced, and the points come back
	f.rows["qualityprofile"][0]["upgradeAllowed"] = true
	n := len(f.calls)
	if a := accord(c, id); a.State != "undone" || c.Sealed("radarr") || c.stillSealed("radarr") || len(f.calls) != n {
		t.Fatal(a, f.calls)
	}
	c.DB.KVSet(counselKey, c.harmonyAdvice())
	said := func() bool {
		return slices.ContainsFunc(c.Advices(), func(f Finding) bool { return f.ID == "advice_undone_"+id })
	}
	if !said() {
		t.Fatal("no alert", c.Advices())
	}
	if err := c.SetAccord(id, true, ""); err != nil || said() || !c.stillSealed("radarr") {
		t.Fatal("not done again", err)
	}
	if err := c.SetAccord(id, false, ""); err != nil {
		t.Fatal(err)
	}
	p := f.rows["qualityprofile"]
	if a := accord(c, id); a.State != "todo" || !a.No || c.Sealed("radarr") || p[0]["upgradeAllowed"] != true || p[1]["upgradeAllowed"] != false || f.rows["config/mediamanagement"][0]["downloadPropersAndRepacks"] != "preferAndUpgrade" {
		t.Fatal(a, f.rows)
	}
	// left as the other program wants it
	_ = c.SetAccord(id, true, "")
	f.rows["qualityprofile"][0]["upgradeAllowed"] = true
	c.HideAdvice("advice_undone_" + id)
	if a := accord(c, id); a.State != "todo" || !a.No {
		t.Fatal(a)
	}
}

func TestTheDeadListsAreReplaced(t *testing.T) {
	c, f := harmonyCtx(t)
	list := func(id float64, name, impl string, fl []any) map[string]any {
		return map[string]any{"id": id, "name": name, "implementation": impl, "enabled": true, "enableAuto": true, "rootFolderPath": "/films", "qualityProfileId": 35.0, "tags": []any{168.0}, "minimumAvailability": "released", "fields": fl}
	}
	f.rows["importlist"] = []map[string]any{list(1, "IMDb Top 250", "IMDbListImport", fields("listId", "top250")), list(2, "Trending", "TraktPopularImport", nil), list(3, "Gone", "TraktListImport", nil), list(4, "Hollow", "TraktListImport", nil)}
	if a := accord(c, "lists_radarr"); a.ID != "" {
		t.Fatal("not tried yet", a)
	}
	c.tryLists("radarr")
	if a := accord(c, "lists_radarr"); a.State != "done" { // one failure may be a passing one
		t.Fatal(a)
	}
	var chk listCheck
	c.DB.KVGet("listcheck|radarr", &chk)
	chk.At -= 1600
	c.DB.KVSet("listcheck|radarr", chk)
	c.tryLists("radarr")
	a := accord(c, "lists_radarr")
	if a.State != "todo" || len(a.Lines) != 4 || !strings.Contains(a.Lines[0], "living copy") || !strings.Contains(a.Lines[1], "'Gone'") || !strings.Contains(a.Lines[2], "empty") || !strings.Contains(a.Lines[3], "Clean Library") {
		t.Fatal(a)
	}
	f.calls = nil
	if err := c.SetAccord("lists_radarr", true, ""); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(f.calls) != "[POST importlist DELETE importlist/1]" {
		t.Fatal(f.calls)
	}
	l := f.rows["importlist"]
	n := l[len(l)-1]
	if len(l) != 4 || n["name"] != "IMDb Top 250 (MDBList)" || n["rootFolderPath"] != "/films" || n["qualityProfileId"] != 35.0 || fmt.Sprint(n["tags"]) != "[168]" || fieldValue(n, "url") != listTwins["top250"] {
		t.Fatal(n)
	}
	if a := accord(c, "lists_radarr"); a.State != "done" || len(a.Lines) != 2 {
		t.Fatal(a)
	}
}

func TestAQbittorrentWithoutItsVPNIsSetAside(t *testing.T) {
	c, f := harmonyCtx(t)
	at := strings.Split(strings.TrimPrefix(f.URL, "http://"), ":")
	f.rows["downloadclient"] = []map[string]any{{"id": 7.0, "name": "Main", "implementation": "QBittorrent", "enable": true, "fields": fields("host", at[0], "port", json.Number(at[1]))},
		{"id": 8.0, "name": "Other", "implementation": "QBittorrent", "enable": true, "fields": fields("host", "10.0.0.9", "port", 1)}, {"id": 9.0, "name": "Sab", "implementation": "Sabnzbd", "enable": true}}
	on := func() string {
		return fmt.Sprint(f.rows["downloadclient"][0]["enable"], f.rows["downloadclient"][1]["enable"], f.rows["downloadclient"][2]["enable"])
	}
	cut := map[string]bool{}
	f.online = false
	c.guardVPN(cut)
	c.guardVPN(cut)
	if on() != "true true true" || accord(c, "vpn").State != "todo" {
		t.Fatal("nobody agreed", on())
	}
	if err := c.SetAccord("vpn", true, ""); err != nil {
		t.Fatal(err)
	}
	if c.guardVPN(cut); on() != "true true true" {
		t.Fatal("one look is not enough")
	}
	if c.guardVPN(cut); on() != "false true true" {
		t.Fatal(on())
	}
	if a := accord(c, "vpn"); a.State != "done" || fmt.Sprint(a.Lines) != "[Radarr: 'Main' is set aside]" {
		t.Fatal(a)
	}
	f.online = true
	if c.guardVPN(cut); on() != "true true true" || len(accord(c, "vpn").Lines) != 0 {
		t.Fatal("not put back", on())
	}
	// switched off by the person: never switched on
	f.rows["downloadclient"][0]["enable"] = false
	f.online = false
	c.guardVPN(cut)
	c.guardVPN(cut)
	f.online = true
	if c.guardVPN(cut); on() != "false true true" {
		t.Fatal(on())
	}
	f.rows["downloadclient"][0]["enable"] = true
	f.online = false
	c.guardVPN(cut)
	c.guardVPN(cut)
	if on() != "false true true" {
		t.Fatal(on())
	}
	if err := c.SetAccord("vpn", false, ""); err != nil || on() != "true true true" {
		t.Fatal("stopping the rule puts it back", err, on())
	}
}

func TestRadarrWarnsAtOnce(t *testing.T) {
	c, f := harmonyCtx(t)
	w := NewWorker(c, Hooks{})
	me := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if !c.HookCalled(strings.TrimPrefix(r.URL.Path, "/api/hook/"), b) {
			rw.WriteHeader(404)
		}
	}))
	defer me.Close()
	t.Setenv("AUDIOGRAFT_PORT", "1")
	f.rows["notification"] = []map[string]any{{"id": 1.0, "name": "audiograft", "implementation": "Webhook", "fields": fields("url", "http://else")}}
	if err := c.SetAccord("hook_radarr", true, "http://127.0.0.1:1"); err == nil {
		t.Fatal("nobody is there")
	}
	if a := accord(c, "hook_radarr"); a.State != "todo" {
		t.Fatal(a)
	}
	if err := c.SetAccord("hook_radarr", true, me.URL); err != nil {
		t.Fatal(err)
	}
	l := f.rows["notification"]
	if a := accord(c, "hook_radarr"); a.State != "done" || !a.Back || len(l) != 2 || l[1]["name"] != "Audiograft 2" || l[1]["onMovieFileDelete"] != true {
		t.Fatal(a, l)
	}
	if w.scanSoon.Load() != 0 {
		t.Fatal("a test is no news")
	}
	resp, err := http.Post(fieldValue(l[1], "url").(string), "application/json", bytes.NewBufferString(`{"eventType":"Download"}`))
	if err != nil || resp.StatusCode != 200 || w.scanSoon.Load() < time.Now().UnixNano() {
		t.Fatal("not noted", err)
	}
	if c.HookCalled("wrong", nil) {
		t.Fatal("anyone could call")
	}
	if err := c.SetAccord("hook_radarr", false, ""); err != nil || len(f.rows["notification"]) != 1 {
		t.Fatal(err, f.rows["notification"])
	}
}

func TestTheNewsOfTheBestIndexers(t *testing.T) {
	c, f := harmonyCtx(t)
	f.rows["appprofile"] = []map[string]any{{"id": 3.0, "enableRss": false}, {"id": 1.0, "enableRss": true}}
	f.rows["indexer"] = []map[string]any{{"id": 5.0, "name": "Good", "enable": true, "supportsRss": true, "appProfileId": 3.0}, {"id": 6.0, "name": "Poor", "enable": true, "supportsRss": true, "appProfileId": 3.0}}
	if a := accord(c, "rss"); a.ID != "" {
		t.Fatal("nothing is known yet", a)
	}
	c.DB.AddSource("radarr:1", "Film", "Film.2020.1080p", "Good", "usenet", 8, nil, "applied", "")
	if a := accord(c, "rss"); a.State != "todo" || fmt.Sprint(a.Lines) != "[Good]" {
		t.Fatal(a)
	}
	if err := c.SetAccord("rss", true, ""); err != nil || jint(f.rows["indexer"][0], "appProfileId") != 1 || jint(f.rows["indexer"][1], "appProfileId") != 3 {
		t.Fatal(err, f.rows["indexer"])
	}
	if a := accord(c, "rss"); a.State != "done" || !a.Back {
		t.Fatal(a)
	}
	if err := c.SetAccord("rss", false, ""); err != nil || jint(f.rows["indexer"][0], "appProfileId") != 3 {
		t.Fatal(err)
	}
	if c.SetAccord("rss_x", true, "") == nil || c.SetAccord("hook_sonarr", true, "") == nil {
		t.Fatal("unknown")
	}
}

func TestTheClassicsAreAdded(t *testing.T) {
	c, f := harmonyCtx(t)
	if a := accord(c, classicsID); a.ID != "" {
		t.Fatal("no list to follow", a)
	}
	list := func(id float64, name, root string, on bool, fl []any) map[string]any {
		return map[string]any{"id": id, "name": name, "implementation": "TraktListImport", "enabled": on, "enableAuto": true, "searchOnAdd": true, "monitor": "movieOnly", "rootFolderPath": root, "qualityProfileId": 35.0, "tags": []any{168.0}, "minimumAvailability": "released", "fields": fl}
	}
	f.rows["importlist"] = []map[string]any{list(1, "Odd", "/odd", true, nil), list(2, "A", "/films", true, nil), list(3, "B", "/films", true, nil), list(4, "mine", "/films", false, fields("url", classicLists[0].url))}
	if a := accord(c, classicsID); a.State != "todo" || len(a.Lines) != 4 || a.Lines[3] != "Folder: /films" {
		t.Fatal(a)
	}
	for _, x := range c.harmonyAdvice() {
		for _, l := range x.Examples {
			if x.ID == "advice_harmony" && !strings.HasPrefix(l, "1 ") && !strings.HasPrefix(l, "2 ") && !strings.HasPrefix(l, "3 ") {
				t.Fatal(x)
			}
		}
	}
	if err := c.SetAccord(classicsID, true, ""); err != nil {
		t.Fatal(err)
	}
	l := f.rows["importlist"]
	if n := l[len(l)-1]; len(l) != 7 || n["name"] != "Classics 1990s" || n["rootFolderPath"] != "/films" || n["qualityProfileId"] != 35.0 || n["searchOnAdd"] != true || fmt.Sprint(n["tags"]) != fmt.Sprintf("[%v]", f.rows["tag"][len(f.rows["tag"])-1]["id"]) || f.rows["tag"][0]["label"] != "list-classics-1970s" {
		t.Fatal(l)
	}
	if a := accord(c, classicsID); a.State != "done" || !a.Back {
		t.Fatal(a)
	}
	if err := c.SetAccord(classicsID, true, ""); err != nil || len(f.rows["importlist"]) != 7 {
		t.Fatal("twice", err)
	}
	if err := c.SetAccord(classicsID, false, ""); err != nil || len(f.rows["importlist"]) != 4 {
		t.Fatal("only those added here go", err, f.rows["importlist"])
	}
}
