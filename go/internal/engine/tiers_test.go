//go:build cgo

package engine

import (
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/arr"
	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/planner"
)

func TestOtherTitlesPutFrenchFirstAndDropOtherAlphabets(t *testing.T) {
	m := &arr.Meta{Title: "The Shawshank Redemption", OrigTitle: "The Shawshank Redemption",
		Alt: []string{"the shawshank redemption", "Cadena perpetua", "Les Évadés", "ショーシャンクの空に", "Die Verurteilten", "Chain"}}
	got := otherTitles(m, 3)
	if len(got) != 3 || got[0] != "Les Évadés" {
		t.Fatalf("%v", got)
	}
	for _, g := range got {
		if g == "ショーシャンクの空に" {
			t.Fatal("another alphabet kept")
		}
	}
}

func TestLanguageTiersOrder(t *testing.T) {
	m := &arr.Meta{TmdbID: 278, ImdbID: "tt0111161", Year: 1994, Title: "The Shawshank Redemption", Alt: []string{"Les Évadés"}}
	ts := languageTiers(Item{App: "radarr", Title: "The Shawshank Redemption (1994)"}, m)
	if len(ts) != 3 || ts[0].queries[0] != "{TmdbId:278}" || ts[0].queries[1] != "{ImdbId:tt0111161}" {
		t.Fatalf("by id: %v", ts[0].queries)
	}
	if ts[1].queries[0] != "Les Évadés 1994" {
		t.Fatalf("by title: %v", ts[1].queries)
	}
	if !strings.HasSuffix(ts[2].queries[0], "1994 MULTI") || len(ts[2].queries) != 6 {
		t.Fatalf("words: %v", ts[2].queries)
	}
	s := 2
	tv := languageTiers(Item{App: "sonarr", Title: "Show S02E03", Season: &s}, &arr.Meta{TvdbID: 71663, Title: "Show"})
	if tv[0].queries[0] != "{TvdbId:71663} {Season:2}" {
		t.Fatalf("tv: %v", tv[0].queries)
	}
}

func TestNeededLanguagesAndDonors(t *testing.T) {
	P := planner.Prefs{Audio: planner.AudioPrefs{Languages: []string{"eng", "fra"}}}
	cur := &media.Info{Audio: []media.AudioTrack{{Lang: "eng"}}}
	need := NeededLanguages(P, cur, "eng")
	if len(need) != 1 || need[0] != "fra" {
		t.Fatalf("%v", need)
	}
	if !HasNeededLanguage(Rel{Title: "Les.Evades.1994.MULTi.1080p.BluRay.x264"}, "eng", need) {
		t.Fatal("MULTI should count")
	}
	if !HasNeededLanguage(Rel{Title: "Film.2020.TRUEFRENCH.720p"}, "eng", need) {
		t.Fatal("TRUEFRENCH should count")
	}
	if HasNeededLanguage(Rel{Title: "The.Shawshank.Redemption.1994.2160p.UHD.BluRay.x265-GRP"}, "eng", need) {
		t.Fatal("an English-only release must not count")
	}
	if len(NeededLanguages(P, &media.Info{Audio: []media.AudioTrack{{Lang: "eng"}, {Lang: "fra"}}}, "eng")) != 0 {
		t.Fatal("nothing is missing")
	}
}

func TestMergeRelsKeepsOneOfEach(t *testing.T) {
	got := mergeRels([]Rel{{GUID: "a"}, {GUID: "b"}}, []Rel{{GUID: "b"}, {GUID: "c"}})
	if len(got) != 3 {
		t.Fatalf("%d", len(got))
	}
}

func TestRetryForLanguagesRequeuesOnlyFilesLackingALanguage(t *testing.T) {
	c, _ := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"preferences": config.Map{"audio": config.Map{"languages": []any{"eng", "fra"}}}})
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "No French", "path": "/x.mkv", "status": "no_source", "current": `{"audio":[{"lang":"eng"}]}`})
	c.DB.UpsertItem("radarr:2", F{"app": "radarr", "title": "Has both", "path": "/x.mkv", "status": "up_to_date", "current": `{"audio":[{"lang":"eng"},{"lang":"fra"}]}`})
	c.DB.UpsertItem("radarr:3", F{"app": "radarr", "title": "Failed", "path": "/x.mkv", "status": "failed", "current": `{"audio":[{"lang":"eng"}]}`})
	if n := c.RetryForLanguages(); n != 2 {
		t.Fatalf("%d put back, want 2", n)
	}
	if c.DB.GetItem("radarr:1").Status != "wanted" || c.DB.GetItem("radarr:3").Status != "wanted" || c.DB.GetItem("radarr:2").Status != "up_to_date" {
		t.Fatal("wrong files put back")
	}
	c.retryLanguagesOnce()
	c.retryLanguagesOnce() // the second time does nothing
}

func TestRetryFalseFailuresForgivesOnlyTheWrongRefusals(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "Refused by mistake", "path": "/x.mkv", "status": "failed"})
	c.DB.UpsertItem("radarr:2", F{"app": "radarr", "title": "Really broken", "path": "/x.mkv", "status": "failed"})
	c.DB.AddAttempt("radarr:1", "a", "a", "failed", "added audio 'English TrueHD Atmos 7.1' is not identical to the source (moved 2 ms earlier)")
	c.DB.AddAttempt("radarr:1", "b", "b", "failed", "video data is not identical (; the pictures differ at 5 % of the film)")
	c.DB.AddAttempt("radarr:2", "c", "c", "failed", "added track is 71 ms out of sync")
	if n := c.RetryFalseFailures(); n != 1 {
		t.Fatalf("%d put back, want 1", n)
	}
	if c.DB.GetItem("radarr:1").Status != "wanted" || c.DB.GetItem("radarr:2").Status != "failed" {
		t.Fatal("wrong files put back")
	}
	if len(c.DB.TriedGuids("radarr:1")) != 0 || !c.DB.TriedGuids("radarr:2")["c"] {
		t.Fatal("wrong versions forgiven")
	}
}

func TestStageTimesAreKeptPerFile(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.SetStage("a", "prepare", 8)
	c.DB.SetStage("a", "download", 120)
	c.DB.SetStage("b", "prepare", 3)
	if got := c.DB.StageTimes("a"); len(got) != 2 || got["download"] != 120 {
		t.Fatalf("%v", got)
	}
	c.DB.ClearStages("a")
	if len(c.DB.StageTimes("a")) != 0 || len(c.DB.StageTimes("b")) != 1 {
		t.Fatal("clear must only touch one file")
	}
}

func TestFailedVerificationIsRetriedAtOnceThenWaits(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "Film", "path": "/x.mkv", "status": "running"})
	skip := func(string) error {
		return &Skip{Msg: "verification failed (video data differs) - your original file was NOT touched"}
	}
	for try := 1; try < VerifyQuick; try++ {
		c.RunGuarded("radarr:1", skip)
		it := c.DB.GetItem("radarr:1")
		if it.Status != "wanted" || it.Checked != 0 || it.FailCount != try {
			t.Fatalf("try %d: status %s checked %v fails %d", try, it.Status, it.Checked, it.FailCount)
		}
	}
	c.RunGuarded("radarr:1", skip)
	if it := c.DB.GetItem("radarr:1"); it.Status != "failed" || it.FailCount != VerifyQuick {
		t.Fatalf("after the quick tries: %s %d", it.Status, it.FailCount)
	}
}

func TestBilanAndRepairs(t *testing.T) {
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "Film", "path": "/x.mkv", "status": "running"})
	b, a := int64(7e9), int64(5e9)
	c.DB.AddChange("radarr:1", "applied", Change{SizeBefore: &b, SizeAfter: &a, VideoBefore: "H264 1080p", VideoAfter: "AV1 1080p", Added: []string{"DD+ fr"}})
	bl := c.DB.Bilan(0)
	if bl.Files != 1 || bl.Gained != 2e9 || bl.VideoTo["AV1"] != 1 || bl.AudioKinds["DD+"] != 1 || bl.Languages["fr"] != 1 {
		t.Fatalf("%+v", bl)
	}
	if c.DB.Bilan(Now()+100).Files != 0 {
		t.Fatal("period")
	}
	c.RunGuarded("radarr:1", func(string) error { return &Skip{Msg: "verification failed (video data differs) - x"} })
	r := c.VerifyRepairs()
	if len(r) != 1 || r[0].Cause != "video" || r[0].Tries != 1 {
		t.Fatalf("%+v", r)
	}
	if c.RetryVerifications() != 1 || c.DB.GetItem("radarr:1").FailCount != 0 {
		t.Fatal("retry")
	}
}

func TestFrenchTitleWithoutAccentComesFirst(t *testing.T) {
	m := &arr.Meta{Title: "Frozen", OrigTitle: "Frozen", Alt: []string{"Die Eiskönigin", "Frozen Ice", "La Reine des neiges"}}
	got := otherTitles(m, 4)
	if len(got) == 0 || got[0] != "La Reine des neiges" {
		t.Fatalf("got %v", got)
	}
}
