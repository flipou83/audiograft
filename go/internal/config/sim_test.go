package config

import (
	"os"
	"testing"
)

func TestSimulationMapPath(t *testing.T) {
	maps := []any{
		Map{"from": "/movies", "to": "/mnt/tank/movies"},
		Map{"from": "/movies/4k", "to": "/mnt/fast/4k"},
		Map{"from": `D:\Films`, "to": "/mnt/d"},
		Map{"from": "/tv/", "to": "/mnt/tank/tv/"},
	}
	cases := map[string]string{
		"/movies/Frozen (2013)/Frozen.mkv":      "/mnt/tank/movies/Frozen (2013)/Frozen.mkv",
		"/movies/4k/Up (2009)/Up.mkv":           "/mnt/fast/4k/Up (2009)/Up.mkv", // the longest rule wins
		"/movies2/Other/o.mkv":                  "/movies2/Other/o.mkv",          // a sibling with the same beginning is not touched
		"/movies":                               "/mnt/tank/movies",
		`D:\Films\WALL·E (2008)\WALL·E.mkv`:     "/mnt/d/WALL·E (2008)/WALL·E.mkv",
		"/tv/Show/Season 01/Show - S01E01.mkv":  "/mnt/tank/tv/Show/Season 01/Show - S01E01.mkv",
		"/other/x.mkv":                          "/other/x.mkv",
		"":                                      "",
		"/movies/Tom, Jerry & Co. (2021)/t.mkv": "/mnt/tank/movies/Tom, Jerry & Co. (2021)/t.mkv",
	}
	for in, want := range cases {
		if got := MapPath(in, maps); got != want {
			t.Errorf("%q -> %q, wanted %q", in, got, want)
		}
	}
}

// Protection is "auto" by default, on a new installation and on an old settings file, whatever it said before.
func TestProtectIsAutoByDefault(t *testing.T) {
	dir := t.TempDir()
	if v := Str(Open(dir+"/new.json").Get(), "after.protect"); v != "auto" {
		t.Fatalf("new installation: %q", v)
	}
	old := dir + "/old.json"
	_ = os.WriteFile(old, []byte(`{"after":{"protect":"never"},"search":{"_defaults_v":7}}`), 0o600)
	if v := Str(Open(old).Get(), "after.protect"); v != "auto" {
		t.Fatalf("old file: %q", v)
	}
	// once the user chose something after the upgrade, it is respected
	mine := dir + "/mine.json"
	_ = os.WriteFile(mine, []byte(`{"after":{"protect":"never"},"search":{"_defaults_v":8}}`), 0o600)
	if v := Str(Open(mine).Get(), "after.protect"); v != "never" {
		t.Fatalf("user choice lost: %q", v)
	}
}

func TestUpdateSwitchCanBeSaved(t *testing.T) {
	s := Open(t.TempDir() + "/c.json")
	if At(s.Get(), "update.auto") != nil {
		t.Fatal("not in the defaults: the code treats a missing value as on")
	}
	if err := s.Update(Map{"update": Map{"auto": false, "check_minutes": 45}}); err != nil {
		t.Fatal(err)
	}
	if At(s.Get(), "update.auto") != false || Int(s.Get(), "update.check_minutes") != 45 {
		t.Fatalf("%v", s.Get()["update"])
	}
}
