package engine

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func TestFixesMatchPython(t *testing.T) {
	b, err := os.ReadFile("testdata/golden_fixes.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Item struct {
			Status    string   `json:"status"`
			Note      string   `json:"note"`
			FailCount int      `json:"fail_count"`
			Updated   *float64 `json:"updated"`
		} `json:"item"`
		Now      float64  `json:"now"`
		Classify *Fix     `json:"classify"`
		Next     *float64 `json:"next"`
	}
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	for i, c := range cases {
		it := Item{Status: c.Item.Status, Note: c.Item.Note, FailCount: c.Item.FailCount}
		if c.Item.Updated != nil {
			it.Updated = *c.Item.Updated
		}
		got := Classify(it.Status, it.Note)
		if !reflect.DeepEqual(got, c.Classify) {
			t.Fatalf("case %d (%q %q): got %+v want %+v", i, it.Status, it.Note, got, c.Classify)
		}
		want := 0.0
		if c.Next != nil {
			want = *c.Next
		}
		if n := NextTry(it, c.Now); n != want {
			t.Fatalf("case %d: next try %v want %v", i, n, want)
		}
	}
}
