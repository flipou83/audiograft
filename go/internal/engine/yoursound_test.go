package engine

import (
	"path/filepath"
	"testing"

	"github.com/flipou83/audiograft/internal/media"
)

// "Anatomy of a Fall", 29 December 2026: the picture of another version was to receive the sound of your own file, which does
// not follow it. Only "your file" was blamed, so nothing was set aside and the same pair was downloaded and built again.
func TestThePictureYourSoundDoesNotFollowIsSetAside(t *testing.T) {
	needTools(t)
	c, dir := newTestCtx(t)
	answeringRadarr(t, c, "radarr", nil)
	base, late, tmp := filepath.Join(dir, "base.mkv"), filepath.Join(dir, "yours.mkv"), filepath.Join(dir, "new.mkv")
	makeFilm(t, base, "300", "1")
	sh(t, "ffmpeg", "-v", "error", "-y", "-i", base, "-map", "0:a", "-af", "adelay=300", "-t", "300", "-c:a", "ac3", "-metadata:s:a:0", "language=ita", late)
	sh(t, "ffmpeg", "-v", "error", "-y", "-i", base, "-i", late, "-map", "0", "-map", "1:a", "-c", "copy", tmp)
	sp := &StoredPlan{Keep: []int{0}}
	sp.Base.ID, sp.Base.Path = "picture", base
	sp.Donors = []PlanDonor{{ID: "existing", Path: late, Tracks: []PlanTrack{{Lang: "ita", Cls: "ac3", Name: "ita"}}}}
	storePlan(t, c, "radarr-1", "radarr", base, sp)
	bi, _ := media.Probe(base, media.DefaultOptions)
	_, err := c.verify("radarr-1", *sp, bi, base, tmp, c.Config())
	if got := c.DB.TriedGuids("radarr-1"); err == nil || !got["picture"] || got["existing"] {
		t.Fatal(err, got)
	}
}
