//go:build cgo

package engine

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/planner"
)

// The track that is lent is the one that is compared, before the assembly and not only after it: two hours of work were
// thrown away each time ("added track is 72 ms out of sync", four times for the same film).
func TestTheTrackThatIsLentIsTheOneCompared(t *testing.T) {
	needTools(t)
	c, dir := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"checks": config.Map{"sync_every_min": 1}})
	film, rel := filepath.Join(dir, "film.mkv"), filepath.Join(dir, "rel.mkv")
	sh(t, "ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc=s=160x90:r=5:d=900", "-f", "lavfi", "-i", "anoisesrc=d=900:c=pink:seed=3:r=16000",
		"-map", "0", "-map", "1", "-c:v", "libx264", "-preset", "ultrafast", "-c:a", "aac", "-b:a", "96k", "-metadata:s:a:0", "language=eng", film)
	// in the other version: the same sound moved by 50 ms from two thirds on; one that is 45 ms late besides; one that leaves the film
	sh(t, "ffmpeg", "-v", "error", "-y", "-i", film, "-filter_complex",
		"[0:a]asplit=6[a][b][c][d][e][f];[b]atrim=0:600,asetpts=N/SR/TB[b1];[a]atrim=600,asetpts=N/SR/TB,adelay=50[a1];[b1][a1]concat=n=2:v=0:a=1,asplit=2[fine][x];[x]adelay=45[late];"+
			"[c]atrim=0:300,asetpts=N/SR/TB[c1];[d]atrim=300,asetpts=N/SR/TB,adelay=140[d1];[c1][d1]concat=n=2:v=0:a=1[lost];[e]anullsink;[f]anullsink",
		"-map", "0:v", "-map", "[fine]", "-map", "[late]", "-map", "[lost]", "-c:v", "copy", "-c:a", "aac", "-b:a", "96k", "-metadata:s:a", "language=eng", rel)
	cur, _ := media.Probe(film, media.DefaultOptions)
	mi, err := media.Probe(rel, media.DefaultOptions)
	if err != nil || len(mi.Audio) != 3 {
		t.Fatal(err)
	}
	base := soundOf{film, 0, cur.Duration}
	res := c.sameSound(base, soundOf{rel, 0, mi.Duration}, nil)
	if !res.OK {
		t.Fatal(res.Reason)
	}
	at := func(o int) (float64, string) { return c.placeOf("k", base, soundOf{rel, o, mi.Duration}, 0, res) }
	if d, why := at(0); d != res.DelayMS || why != "" {
		t.Error("the track that was compared keeps its delay", d, why)
	}
	if d, why := at(1); why != "" || d > res.DelayMS-35 || d < res.DelayMS-55 {
		t.Error("45 ms late: brought back", d, res.DelayMS, why)
	}
	if _, why := at(2); !strings.Contains(why, "drifts") {
		t.Error("it leaves the film:", why)
	}

	// the whole way: the late track goes in and passes the check of the finished file, the lost one is left out before
	answeringRadarr(t, c, "radarr", nil)
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "F", "path": film, "arr_id": 1})
	src := SourceFromMedia("g", "release", "F.2000.1080p.BluRay.x264-GRP", mi)
	make := func(tracks ...int) (*StoredPlan, bool) {
		sp, retry, err := c.alignAndPlan("radarr-1", *c.DB.GetItem("radarr-1"), &planner.Combo{VideoSource: "existing", KeepBase: []int{0}, Donors: []planner.Donor{{Source: "g", Tracks: tracks}}},
			cur, SourceFromMedia("existing", "existing", "F", cur), []*Cand{{S: src}}, map[string]*Real{"g": {Path: rel, MI: mi, Src: src}}, "eng", film, nil)
		if err != nil {
			t.Fatal(err)
		}
		return sp, retry
	}
	if _, retry := make(1, 2); !retry || len(src.Tracks) != 2 || len(c.DB.TriedGuids("radarr-1")) != 0 {
		t.Error("only the lost track is left out:", len(src.Tracks), c.DB.TriedGuids("radarr-1"))
	}
	sp, retry := make(1)
	if retry {
		t.Fatal("the late track is good")
	}
	storePlan(t, c, "radarr-1", "radarr", film, sp)
	c.RunGuarded("radarr-1", c.Finalize)
	if it := c.DB.GetItem("radarr-1"); it.Status != "done" {
		t.Error(it.Status, it.Note)
	}
	if _, retry := make(2); !retry || len(c.DB.TriedGuids("radarr-1")) != 1 {
		t.Error("a version that only lends a lost track is set aside")
	}
}
