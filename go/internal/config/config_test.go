package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestMatchesPythonSettings(t *testing.T) {
	b, err := os.ReadFile("../../testdata/golden_config.json")
	if err != nil {
		t.Skip("no golden file")
	}
	var cases []json.RawMessage
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	for i, raw := range cases[:len(cases)-1] {
		var c struct {
			File     Map `json:"file"`
			Settings Map `json:"settings"`
		}
		if err := json.Unmarshal(raw, &c); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(t.TempDir(), "s.json")
		fb, _ := json.Marshal(c.File)
		os.WriteFile(p, fb, 0o600)
		got := Open(p).Get()
		// the one intended difference from the Python version: step 8 of migrate (protection is "auto" by default)
		if se, ok := c.Settings["search"].(map[string]any); ok {
			if n, _ := se["_defaults_v"].(float64); n < 8 {
				if af, ok := c.Settings["after"].(map[string]any); ok {
					af["protect"] = "auto"
				}
				se["_defaults_v"] = 8.0
			}
		}
		// added after the Python version: the backup torrent client, the torrent line and its more patient limits (step 9)
		if se, ok := c.Settings["search"].(map[string]any); ok {
			se["_defaults_v"] = defaultsVersion
		}
		if dl, ok := c.Settings["download"].(map[string]any); ok {
			if dl["torrent_start_minutes"] == 5.0 {
				dl["torrent_start_minutes"] = 15.0
			}
			delete(dl, "torrent_max_minutes")
			for _, k := range []string{"torrent_slots", "torrent_stall_hours", "torrent_max_days", "torrent_keep_free_gb", "keep_free_gb", "torrent_order", "torrent_share", "usenet_order", "usenet_share", "trials"} {
				dl[k] = got["download"].(map[string]any)[k]
			}
		}
		if rc, ok := At(c.Settings, "preferences.video.remux_cap").(map[string]any); ok { // 2.58: the least and the most by resolution and codec
			rc["shares"] = At(got, "preferences.video.remux_cap.shares")
		}
		if c.Settings["search_order"] == "worst_video" { // step 11
			c.Settings["search_order"] = "worth"
		}
		if c.Settings["recheck_days"] == 30.0 {
			c.Settings["recheck_days"] = 90.0
		}
		c.Settings["qbittorrent2"], c.Settings["surveillance"] = got["qbittorrent2"], got["surveillance"]
		c.Settings["usenet"], c.Settings["clients"] = got["usenet"], got["clients"]
		for sec, l := range map[string][]string{"qbittorrent": {"kind", "name", "rest"}, "sabnzbd": {"kind", "name", "rest", "username", "password"}} { // 2.82
			for _, k := range l {
				section(c.Settings, sec)[k] = at(got, sec+"."+k)
			}
		}
		c.Settings["chapters"] = got["chapters"] // came later
		c.Settings["after"].(map[string]any)["zero_formats"] = got["after"].(map[string]any)["zero_formats"]
		c.Settings["integrity"], c.Settings["clean"] = got["integrity"], got["clean"] // step 10
		for _, k := range Automations {                                               // step 14
			if at(got, k) == nil {
				t.Errorf("case %d: %s is not said", i, k)
			}
			sec, x, _ := strings.Cut(k, ".")
			section(c.Settings, sec)[x] = at(got, k)
		}
		if !reflect.DeepEqual(got, c.Settings) {
			for k := range c.Settings {
				if !reflect.DeepEqual(got[k], c.Settings[k]) {
					t.Errorf("case %d key %q:\n go: %v\n py: %v", i, k, got[k], c.Settings[k])
				}
			}
		}
	}
}

func TestMapPathMatchesPython(t *testing.T) {
	b, err := os.ReadFile("../../testdata/golden_config.json")
	if err != nil {
		t.Skip("no golden file")
	}
	var cases []json.RawMessage
	json.Unmarshal(b, &cases)
	var last struct {
		Paths []struct{ In, Out string } `json:"map_paths"`
		Maps  []any                      `json:"maps"`
	}
	json.Unmarshal(cases[len(cases)-1], &last)
	for _, p := range last.Paths {
		if got := MapPath(p.In, last.Maps); got != p.Out {
			t.Errorf("MapPath(%q) = %q, python %q", p.In, got, p.Out)
		}
	}
}

func TestSecretsAreMaskedAndKept(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.json")
	s := Open(p)
	if err := s.Update(Map{"radarr": Map{"enabled": true, "api_key": "secret"}}); err != nil {
		t.Fatal(err)
	}
	if s.Masked()["radarr"].(Map)["api_key"] != Mask {
		t.Error("api key should be masked for the browser")
	}
	// the browser sends the mask back untouched: the real key stays
	if err := s.Update(Map{"radarr": Map{"api_key": Mask, "url": "http://x:1"}}); err != nil {
		t.Fatal(err)
	}
	if s.Get()["radarr"].(Map)["api_key"] != "secret" {
		t.Error("a masked value coming back must mean 'unchanged'")
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Errorf("settings file mode %v, want 0600", st.Mode().Perm())
	}
	if !Bool(Open(p).Get(), "radarr.enabled") {
		t.Error("saved settings must survive a restart")
	}
}

func TestNumbersSetByTheProgramAreReadBack(t *testing.T) {
	m := Map{"a": 4, "b": int64(3), "c": 2.0, "d": Map{"e": 7}}
	if Int(m, "a") != 4 || Int(m, "b") != 3 || Int(m, "c") != 2 || Int(m, "d.e") != 7 {
		t.Fatal("an int set in memory must be read as a number")
	}
}

func TestAWrongRequestNeverErasesAGroupOfSettings(t *testing.T) {
	s := Open(filepath.Join(t.TempDir(), "settings.json"))
	if err := s.Update(Map{"radarr": Map{"url": "http://radarr:1"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(Map{"radarr": "x", "preferences": Map{"audio": nil}}); err != nil {
		t.Fatal(err)
	}
	c := s.Get()
	if Str(c, "radarr.url") != "http://radarr:1" {
		t.Fatalf("the Radarr connection was lost: %v", c["radarr"])
	}
	if _, ok := At(c, "preferences.audio").(Map); !ok {
		t.Fatal("the audio preferences were lost")
	}
}

func TestStepTenAndFirstChoices(t *testing.T) {
	p := filepath.Join(t.TempDir(), "settings.json")
	s := Open(p)
	if err := s.Update(Map{"auto_search": false, "after": Map{"protect": "never"}}); err != nil {
		t.Fatal(err)
	}
	c := Open(p).Get()
	if Bool(c, "auto_search") || Str(c, "after.protect") != "never" || Bool(c, "clean.library") {
		t.Error("the first choices were undone by the first restart")
	}
	// someone who used 1.82
	os.WriteFile(p, []byte(`{"auto_search":false,"surveillance":{"enabled":true},"search":{"_defaults_v":9}}`), 0o600)
	c = Open(p).Get()
	if l, _ := At(c, "after.zero_formats").([]any); len(l) != 3 || l[0] != "No Audio" || l[1] != "x265" {
		t.Errorf("zero_formats: %v", l)
	}
	if !Bool(c, "integrity.new") || !Bool(c, "integrity.library") || !Bool(c, "clean.subtitles") || !Bool(c, "clean.posters") || !Bool(c, "clean.commentary") || Bool(c, "auto_search") {
		t.Errorf("step 10: %v %v", c["integrity"], c["clean"])
	}
}

// A value of the wrong kind never takes the place of a setting: {"radarr":{"url":{}}} made the address impossible to
// save ever again, since a group of settings is not replaced by a text.
func TestAValueOfTheWrongKindChangesNothing(t *testing.T) {
	s := Open(filepath.Join(t.TempDir(), "settings.json"))
	send := func(js string) {
		t.Helper()
		var m Map
		if err := json.Unmarshal([]byte(js), &m); err != nil {
			t.Fatal(err)
		}
		if err := s.Update(m); err != nil {
			t.Fatal(js, err)
		}
	}
	send(`{"radarr":{"url":"http://a:1","api_key":"K","enabled":true},"auth":{"password":"P"},"path_maps":{"arr":[{"from":"/a","to":"/b"}]},"search":{"probe_mb":9}}`)
	want, _ := json.Marshal(s.Get())
	for _, js := range []string{`{"radarr":{"url":{},"api_key":null,"enabled":"yes"}}`, `{"auth":{"password":null}}`, `{"auth":{"password":12345678}}`, `{"path_maps":{"arr":"x"}}`,
		`{"search":{"probe_mb":{"a":1}}}`, `{"search":{"probe_mb":"NaN"}}`, `{"search":{"probe_mb":true}}`, `{"after":{"points_aac":{"a":1}}}`, `{"concurrency":[2]}`, `{"mode":["auto"]}`, `{"search":{"penalty_block_at":"x"},"preferences":{"arr_score_weight":"y"}}`} {
		send(js)
		if got, _ := json.Marshal(s.Get()); string(got) != string(want) {
			t.Errorf("%s changed the settings", js)
		}
	}
	send(`{"search":{"probe_mb":"12,5"},"path_maps":{"arr":[]},"radarr":{"url":"http://c:1","enabled":false},"preferences":{"audio":{"kinds":{"fr":["lossless"]}}}}`)
	if c := s.Get(); Float(c, "search.probe_mb") != 12.5 || Str(c, "radarr.url") != "http://c:1" || Bool(c, "radarr.enabled") || At(c, "preferences.audio.kinds.fr") == nil {
		t.Fatal(c)
	}
}

// What an older version let through is repaired by typing the value again.
func TestABrokenValueCanBeTypedAgain(t *testing.T) {
	p := filepath.Join(t.TempDir(), "settings.json")
	_ = os.WriteFile(p, []byte(`{"radarr":{"url":{}},"search":{"_defaults_v":12}}`), 0o600)
	s := Open(p)
	if _ = s.Update(Map{"radarr": Map{"url": "http://a:1"}}); Str(s.Get(), "radarr.url") != "http://a:1" {
		t.Fatal(At(s.Get(), "radarr"))
	}
}

// A damaged settings file must not open the page to everybody nor forget Radarr when a good copy is beside.
func TestADamagedFileComesBackFromTheLatestCopy(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "settings.json")
	_ = os.MkdirAll(filepath.Join(d, "backups"), 0o755)
	for n, js := range map[string]string{"20261220-040000": `{"auth":{"password":"old"}}`, "20261221-040000": `{"auth":{"password":"P"},"radarr":{"url":"http://a:1"}}`, "20261222-040000": `{"auth":{`} {
		_ = os.WriteFile(filepath.Join(d, "backups", "audiograft-"+n+".settings.json"), []byte(js), 0o600)
	}
	_ = os.WriteFile(p, []byte(`{"auth":{"passw`), 0o600)
	c := Open(p).Get()
	if Str(c, "auth.password") != "P" || Str(c, "radarr.url") != "http://a:1" {
		t.Fatal(At(c, "auth"), At(c, "radarr"))
	}
	if b, _ := os.ReadFile(p + ".damaged"); len(b) == 0 {
		t.Fatal("the damaged file must be kept aside")
	}
}

// The automations of an installation that never chose stay on; a new one starts with all of them off. The indexers asked
// without Prowlarr are a list: they are never lost.
func TestTheAutomationsAreChosen(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "settings.json")
	for _, k := range Automations {
		if at(Open(p).Get(), k) != false {
			t.Errorf("new installation: %s is on", k)
		}
	}
	_ = os.WriteFile(p, []byte(`{"search":{"_defaults_v":13},"seek":{"on":false},"indexers":[{"name":"mine","url":"http://x","api_key":"k"}]}`), 0o600)
	s := Open(p)
	for _, k := range Automations {
		if want := k != "seek.on"; at(s.Get(), k) != want {
			t.Errorf("%s: %v", k, at(s.Get(), k))
		}
	}
	if l, _ := s.Get()["indexers"].([]any); len(l) != 1 {
		t.Fatal("the direct indexers were lost")
	}
	if err := s.Update(Map{"queue": Map{"on": false}}); err != nil {
		t.Fatal(err)
	}
	if s = Open(p); at(s.Get(), "queue.on") != false || at(s.Get(), "bazarr.sync") != true || len(s.Get()["indexers"].([]any)) != 1 {
		t.Fatal("not kept")
	}
	_ = os.WriteFile(p, []byte(`{"search":{"_defaults_v":13},"indexers":{"care":true,"delete_dead":false}}`), 0o600)
	if s = Open(p); at(s.Get(), "prowlarr.delete_dead") != false || at(s.Get(), "prowlarr.care") != true || at(s.Get(), "prowlarr.offers") != true {
		t.Fatal("the choices about the indexers were lost")
	}
}
