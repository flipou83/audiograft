package config

import (
	"path/filepath"
	"testing"
)

func TestKeysOfDirectIndexersAreHidden(t *testing.T) {
	s := Open(filepath.Join(t.TempDir(), "s.json"))
	ix := func(u, k string) Map {
		return Map{"indexers": []any{Map{"name": "a", "url": u, "api_key": k}}}
	}
	_ = s.Update(ix("http://a", "secret"))
	m := direct(s.Masked())
	if m[0]["api_key"] != Mask || direct(s.Get())[0]["api_key"] != "secret" {
		t.Fatal(m)
	}
	_ = s.Update(ix("http://a", Mask))
	if direct(s.Get())[0]["api_key"] != "secret" {
		t.Fatal("an unchanged key must stay")
	}
	_ = s.Update(ix("http://elsewhere", Mask))
	if direct(s.Get())[0]["api_key"] != "" {
		t.Fatal("the key must never follow to another address")
	}
}
