package engine

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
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
		if strings.Contains(strings.ToLower(c.Item.Note), "verification failed") {
			continue // handled on its own since the Python version: see TestVerificationFailuresRetryByThemselves
		}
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

func TestVerificationFailuresRetryByThemselves(t *testing.T) {
	if VerifyCause("sound is not aligned: 340 ms") != "sync" || VerifyCause("video data differs") != "video" || VerifyCause("audio track missing") != "audio" {
		t.Fatal("causes")
	}
	msg := "verification failed (video data differs) - your original file was NOT touched"
	if fx := Classify("failed", msg); fx == nil || fx.Kind != "verify" || !fx.Auto {
		t.Fatalf("%+v", fx)
	}
	it := Item{Status: "failed", Note: msg, FailCount: 4, Updated: 1000}
	if got := NextTry(it, 1000); got != 1000+21600 {
		t.Fatalf("first wait after the quick tries: %v", got)
	}
	it.FailCount = 6
	if got := NextTry(it, 1000); got != 1000+21600*4 {
		t.Fatalf("the wait doubles: %v", got)
	}
	it.FailCount = 8
	if NextTry(it, 1000) != 0 {
		t.Fatal("gives up after the last try")
	}
}
