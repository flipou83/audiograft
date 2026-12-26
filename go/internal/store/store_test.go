//go:build cgo

package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/arr"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/sqlite"
)

func open(t *testing.T) (*Store, string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "a.db")
	s, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, p
}

func item(app string, i int) arr.Item {
	sc := i - 5
	return arr.Item{Key: fmt.Sprintf("%s:%d", app, i), App: app, ArrID: i, Title: fmt.Sprintf("Film %03d", i), Path: fmt.Sprintf("/m/%d.mkv", i),
		Size: int64(1000 + i), ProfileID: 1 + i%2, ArrScore: &sc}
}

func TestSyncAddRemoveChange(t *testing.T) {
	s, _ := open(t)
	var items []arr.Item
	for i := 0; i < 10; i++ {
		items = append(items, item("radarr", i))
	}
	a, r, c := s.Sync("radarr", items)
	if a != 10 || r != 0 || c != 0 {
		t.Fatalf("first sync %d %d %d", a, r, c)
	}
	// radarr item 3 changes size (changed), item 4 leaves (removed), a new one arrives (added); sonarr untouched
	s.Sync("sonarr", []arr.Item{item("sonarr", 1)})
	items[3].Size = 99999
	items = append(items[:4], items[5:]...)
	items = append(items, item("radarr", 50))
	a, r, c = s.Sync("radarr", items)
	if a != 1 || r != 1 || c != 1 {
		t.Fatalf("second sync %d %d %d", a, r, c)
	}
	if _, ok := s.Get("sonarr:1"); !ok {
		t.Fatal("sync of one app removed another app's entry")
	}
	if _, ok := s.Get("radarr:4"); ok {
		t.Fatal("removed item still there")
	}
	if e, _ := s.Get("radarr:3"); e.Status != "new" || e.Size != 99999 {
		t.Fatalf("changed file not marked new: %+v", e)
	}
	total, by := s.Counts()
	if total != 11 || by["new"] != 11 {
		t.Fatalf("counts %d %v", total, by)
	}
}

func TestAnalysedKeepsDataAndFlags(t *testing.T) {
	s, _ := open(t)
	s.Sync("radarr", []arr.Item{item("radarr", 1), item("radarr", 2), item("radarr", 3)})
	s.Analysed("radarr:1", &media.Info{Video: &media.Video{Codec: "h264", Res: "1080p", HDR: "sdr"},
		Audio: []media.AudioTrack{{Cls: "ac3", Channels: 6, Lang: "eng"}}}, 7, "")
	s.Analysed("radarr:2", &media.Info{Video: &media.Video{Codec: "hevc", HDR: "hdr10"},
		Audio: []media.AudioTrack{{Cls: "truehd", Channels: 8}, {Cls: "ac3", Channels: 6}}}, 7, "")
	s.Analysed("radarr:3", nil, 7, "unreadable")
	e, _ := s.Get("radarr:1")
	if e.Status != "analysed" || e.Video.Codec != "h264" || len(e.Audio) != 1 || e.MTime != 7 || e.Checked == 0 {
		t.Fatalf("%+v", e)
	}
	e3, _ := s.Get("radarr:3")
	if e3.Status != "error" || e3.Error != "unreadable" {
		t.Fatalf("%+v", e3)
	}
	cases := map[string]int{"all": 3, "lossy": 1, "h264": 1, "sdr": 1, "error": 1, "new": 0}
	p, err := s.Page("radarr", "all", "", 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range cases {
		if p.Counts[k] != want {
			t.Errorf("count %s = %d, want %d", k, p.Counts[k], want)
		}
		pf, _ := s.Page("radarr", k, "", 0, 50)
		if pf.Total != want || len(pf.Items) != want {
			t.Errorf("filter %s gave %d items (total %d), want %d", k, len(pf.Items), pf.Total, want)
		}
	}
	if len(s.Pending()) != 0 {
		t.Fatal("pending should be empty")
	}
}

func TestPagingOrderSearchAndEscaping(t *testing.T) {
	s, _ := open(t)
	var items []arr.Item
	for i := 0; i < 130; i++ {
		items = append(items, item("radarr", i))
	}
	odd := item("radarr", 500)
	odd.Title = "100% Wolf_Pack"
	items = append(items, odd)
	s.Sync("radarr", items)
	p1, _ := s.Page("radarr", "all", "", 0, 60)
	p2, _ := s.Page("radarr", "all", "", 60, 60)
	p3, _ := s.Page("radarr", "all", "", 120, 60)
	if p1.Total != 131 || len(p1.Items) != 60 || len(p2.Items) != 60 || len(p3.Items) != 11 {
		t.Fatalf("paging %d %d %d %d", p1.Total, len(p1.Items), len(p2.Items), len(p3.Items))
	}
	seen := map[string]bool{}
	prev := -1 << 30
	for _, pg := range []PageResult{p1, p2, p3} {
		for _, e := range pg.Items {
			if seen[e.Key] {
				t.Fatalf("duplicate across pages: %s", e.Key)
			}
			seen[e.Key] = true
			if *e.ArrScore < prev {
				t.Fatalf("not sorted worst-first")
			}
			prev = *e.ArrScore
		}
	}
	if len(seen) != 131 {
		t.Fatalf("pages covered %d of 131", len(seen))
	}
	for q, want := range map[string]int{"100%": 1, "wolf_pack": 1, "_": 1, "%": 1, "film 01": 10, "nothing": 0, "FILM 129": 1, "' OR 1=1 --": 0} {
		p, err := s.Page("radarr", "all", q, 0, 500)
		if err != nil || p.Total != want {
			t.Errorf("search %q: total %d (err %v), want %d", q, p.Total, err, want)
		}
	}
	if p, _ := s.Page("radarr", "no-such-filter", "", 0, 500); p.Total != 131 || len(p.Items) != 131 {
		t.Fatal("unknown filter should act as all")
	}
	if p, _ := s.Page("radarr", "all", "", -5, 100000); len(p.Items) != 131 {
		t.Fatalf("negative offset / huge limit: %d", len(p.Items))
	}
	if p, _ := s.Page("sonarr", "all", "", 0, 50); p.Total != 0 || p.Items == nil {
		t.Fatal("empty page must be an empty list, not null")
	}
}

func TestSeenIsBoundedAndSampled(t *testing.T) {
	s, _ := open(t)
	var rs []Seen
	for i := 0; i < maxSeen+500; i++ {
		rs = append(rs, Seen{App: "radarr", Title: fmt.Sprintf("r%d", i), Score: i, ProfileID: 1})
	}
	rs = append(rs, Seen{App: "radarr", Title: "noprofile"}, Seen{App: "sonarr", Title: "other", ProfileID: 1})
	s.AddSeen(rs)
	rows, _ := s.db.Query("SELECT COUNT(*) FROM seen")
	if n := rows[0].Int(0); n != maxSeen {
		t.Fatalf("seen holds %d, want %d", n, maxSeen)
	}
	sm := s.SampleReleases("radarr", 100)
	if len(sm) != 100 {
		t.Fatalf("sample %d", len(sm))
	}
	for _, x := range sm {
		if x.Title == "noprofile" || x.Title == "other" || x.ProfileID == 0 {
			t.Fatalf("bad sample %+v", x)
		}
	}
	if pc := s.ProfileCounts(); pc["radarr"] == nil {
		t.Fatal("ProfileCounts missing apps")
	}
}

func TestPersistsAndImportsLegacyJSON(t *testing.T) {
	dir := t.TempDir()
	legacy := map[string]any{"entries": map[string]Entry{
		"radarr:1": {Item: item("radarr", 1), Status: "analysed", Audio: []media.AudioTrack{{Cls: "flac"}}},
		"radarr:2": {Item: item("radarr", 2), Status: "new"},
	}, "seen": []Seen{{App: "radarr", Title: "x", ProfileID: 1}}}
	b, _ := json.Marshal(legacy)
	_ = os.WriteFile(filepath.Join(dir, "inventory.json"), b, 0o600)
	p := filepath.Join(dir, "audiograft-go.db")
	s, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if total, _ := s.Counts(); total != 2 {
		t.Fatalf("legacy import gave %d", total)
	}
	if _, err := os.Stat(filepath.Join(dir, "inventory.json.imported")); err != nil {
		t.Fatal("old file not renamed")
	}
	s.Close()
	s2, _ := Open(p) // reopening must not import again nor lose anything
	defer s2.Close()
	if total, _ := s2.Counts(); total != 2 {
		t.Fatalf("after reopen %d", total)
	}
	if e, _ := s2.Get("radarr:1"); len(e.Audio) != 1 || e.Audio[0].Cls != "flac" {
		t.Fatalf("%+v", e)
	}
}

func TestRefusesNewerSchemaAndCorruptFile(t *testing.T) {
	s, p := open(t)
	_ = s.db.Exec("UPDATE meta SET v='99' WHERE k='schema'")
	s.Close()
	if _, err := Open(p); err == nil || !strings.Contains(err.Error(), "newer") {
		t.Fatalf("newer schema accepted: %v", err)
	}
	bad := filepath.Join(t.TempDir(), "bad.db")
	_ = os.WriteFile(bad, []byte("this is not a database, not at all, definitely not 16 bytes of header"), 0o600)
	if _, err := Open(bad); err == nil {
		t.Fatal("garbage file accepted")
	}
}

func TestStats(t *testing.T) {
	s, _ := open(t)
	s.Sync("radarr", []arr.Item{item("radarr", 1), item("radarr", 2), item("radarr", 3), item("radarr", 4)})
	s.Sync("sonarr", []arr.Item{item("sonarr", 1)})
	s.Analysed("radarr:1", &media.Info{Video: &media.Video{Codec: "h264"}}, 1, "")
	s.Analysed("radarr:2", &media.Info{Video: &media.Video{Codec: "h264"}}, 1, "")
	s.Analysed("radarr:3", &media.Info{Video: &media.Video{Codec: "av1"}}, 1, "")
	st, err := s.Stats("radarr")
	if err != nil || st.Total != 4 || st.Codecs["h264"] != 2 || st.Codecs["av1"] != 1 || st.Codecs["unknown"] != 1 || st.Status["new"] != 1 || st.Status["analysed"] != 3 {
		t.Fatalf("%+v %v", st, err)
	}
	if all, _ := s.Stats(""); all.Total != 5 {
		t.Fatalf("all apps: %+v", all)
	}
}

func TestPageAllAppsTogether(t *testing.T) {
	s, _ := open(t)
	s.Sync("radarr", []arr.Item{item("radarr", 1)})
	s.Sync("sonarr", []arr.Item{item("sonarr", 1), item("sonarr", 2)})
	for app, want := range map[string]int{"all": 3, "radarr": 1, "sonarr": 2} {
		p, err := s.Page(app, "all", "", 0, 10)
		if err != nil || p.Total != want || len(p.Items) != want || p.Counts["all"] != want {
			t.Fatalf("%s: %v %+v", app, err, p)
		}
	}
}

func TestResetAnalysisPutsEverythingBackToNew(t *testing.T) {
	s, _ := open(t)
	s.Sync("radarr", []arr.Item{item("radarr", 1), item("radarr", 2)})
	s.Analysed("radarr:1", &media.Info{Duration: 5}, 1, "")
	s.Analysed("radarr:2", nil, 1, "boom")
	if _, by := s.Counts(); by["new"] != 0 {
		t.Fatalf("setup: %v", by)
	}
	if n := s.ResetAnalysis(); n != 2 {
		t.Fatalf("reset %d", n)
	}
	if _, by := s.Counts(); by["new"] != 2 {
		t.Fatalf("after reset: %v", by)
	}
}

func TestSearchWithAccentsAndAPhone(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for i, title := range []string{"Être et avoir (2002)", "L'Été meurtrier (1983)", "Cœurs (2006)", "100% loup (2020)", "Utah (2000)"} {
		_ = s.Put(Entry{Item: arr.Item{Key: fmt.Sprint(i), App: "radarr", Title: title}, Status: "new"})
	}
	for q, want := range map[string]string{"Être": "0", "être": "0", "etre": "0", "ÊTRE": "0", "l’été": "1", "L'ETE": "1", "coeurs": "2", "Cœurs": "2", "100%": "3", "_tah": "", "utah": "4"} {
		p, err := s.Page("radarr", "all", q, 0, 10)
		got := ""
		for _, e := range p.Items {
			got += e.Key
		}
		if err != nil || got != want || p.Total != len(want) {
			t.Errorf("%q: %q (%d), wanted %q %v", q, got, p.Total, want, err)
		}
	}
}

func BenchmarkSearch(b *testing.B) {
	s, _ := Open(filepath.Join(b.TempDir(), "a.db"))
	defer s.Close()
	_ = s.db.Tx(func(tx *sqlite.Tx) error {
		for i := range 5800 {
			_ = putTx(tx, Entry{Item: arr.Item{Key: fmt.Sprint(i), App: "sonarr", Title: fmt.Sprintf("Une série à épisodes - S01E%d - L'été", i)}, Status: "new"})
		}
		return nil
	})
	b.ResetTimer()
	for range b.N {
		_, _ = s.Page("all", "all", "ete", 0, 60)
	}
}
