//go:build cgo

package engine

import (
	"os"
	"path/filepath"
	"testing"
)

// Radarr renames its files at night: the points of a file made here stay with it (27 December 2026: 84 files had lost theirs).
func TestThePointsSurviveARename(t *testing.T) {
	c, f := rating(t)
	tagged := filepath.Join(f.dir, "Film (2020) [tmdbid-1] - [WEBDL-2160p][DDP 5.1].AudioGraft4000-GRP.mkv")
	makeVideo(t, tagged)
	st, _ := os.Stat(tagged)
	if err := c.EnsureBonus("radarr"); err != nil {
		t.Fatal(err)
	}
	score := f.score(filepath.Base(tagged))
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "arr_id": 1, "title": "Film (2020)", "path": tagged, "profile_id": 1, "orig_lang": "eng", "status": "done", "arr_score": score, "size": st.Size()})
	size := st.Size()
	c.DB.AddChange("radarr:1", "applied", Change{SizeAfter: &size})
	ready := map[string]bool{"radarr": true}
	c.anchorAll(c.DB.ListItems(), ready)
	if got := f.scene[tagged]; got != "Film.(2020).[tmdbid-1].-.[WEBDL-2160p][DDP.5.1].AudioGraft4000-GRP" {
		t.Fatal(got)
	}
	// the rename of Radarr: another name on the disk, the same line in its books
	plain := filepath.Join(f.dir, "Film (2020) [tmdbid-1] - [WEBDL-2160p][DDP 5.1]-GRP.mkv")
	_ = os.Rename(tagged, plain)
	f.scene[plain] = f.scene[tagged]
	it := *c.DB.GetItem("radarr:1")
	fs := c.Arr("radarr").FileScoreOf(it.Arr(), plain)
	if fs.Score == nil || *fs.Score != score {
		t.Fatal("the points are gone", fs.Score, score)
	}
	c.DB.UpdateItem("radarr:1", F{"path": plain, "arr_score": *fs.Score})
	it = *c.DB.GetItem("radarr:1")
	if !c.noTag(it) || c.lostTag(it) || c.needsPoints(it) {
		t.Fatal("nothing to repair")
	}
	// a better version was judged since: the points go up again
	c.DB.SaveRelease("radarr:1", Rel{GUID: "g", Title: "Film.2020.2160p.NEW", CFScore: score + 100})
	w := NewWorker(c, Hooks{})
	if !c.needsPoints(it) || !w.retag("radarr:1") {
		t.Fatal("not raised")
	}
	if it = *c.DB.GetItem("radarr:1"); !pointed(c.Config(), it.Path) || *it.ArrScore <= score+100 {
		t.Fatal(it.Path, *it.ArrScore)
	}
	// and without that second place, a lost tag is repaired as before
	c.DB.KVDel(anchorKey + "radarr:1")
	it.Path = plain
	if !c.lostTag(it) {
		t.Fatal("lost")
	}
}
