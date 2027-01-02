//go:build cgo

package engine

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/mux"
	"github.com/flipou83/audiograft/internal/planner"
)

// A version that is downloaded only for its sound is a very large file of which a few GB are wanted. Right after it is
// read, the wanted audio tracks are copied (no re-encoding, the timing is kept) into a small .mka file in the work
// folder, and the big download is deleted. The rest of the pipeline then sees a normal source that only has audio.
// Nothing is deleted unless the small file has been read back and has the same number of tracks and the same length.

const stashClient = "stash" // Handle.Client of a file that lives in the stash folder

var stashName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// stashDir is the folder of the extracted audio files ("" = no work folder is set, so nothing can be extracted).
func (c *Ctx) stashDir() string {
	work := strings.TrimSpace(config.Str(c.Config(), "after.work_dir"))
	if work == "" {
		return ""
	}
	return filepath.Join(work, "audiograft-stash")
}

// removeStash deletes one extracted file; only files inside the stash folder can be removed this way.
func (c *Ctx) removeStash(path string) error {
	dir := c.stashDir()
	if dir == "" || !strings.HasPrefix(filepath.Clean(path), filepath.Clean(dir)+string(os.PathSeparator)) {
		return fmt.Errorf("not a stash file: %s", path)
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// audioToKeep is the position of the audio tracks worth keeping from a version: the wanted languages, and always the
// track that is used to measure the synchronisation (the one in the original language).
func audioToKeep(P planner.Prefs, orig string, tracks []media.AudioTrack) []int {
	unwanted := planner.UnwantedLanguages(P, orig, tracks)
	ref, _ := pickRef(tracks, tracks, orig)
	var keep []int
	for i, t := range tracks {
		drop := false
		for _, u := range unwanted {
			if t.Lang == u {
				drop = true
			}
		}
		if !drop || (ref != nil && ref.Ordinal == t.Ordinal) {
			keep = append(keep, i)
		}
	}
	return keep
}

// extractAudio replaces a downloaded version by its sound only. It returns the version unchanged when the setting is
// off, when there is nothing to gain, or when anything goes wrong: the full download is then kept as before.
func (c *Ctx) extractAudio(key string, cd *Cand, rl *Real, P planner.Prefs, orig string, need []int) *Real {
	cfg := c.Config()
	if !config.Bool(cfg, "download.extract_audio") || rl == nil || rl.MI == nil || rl.MI.Video == nil || len(rl.MI.Audio) == 0 {
		return rl
	}
	dir := c.stashDir()
	if dir == "" {
		c.Log(key, "The sound could be extracted from this version, but no work folder is set (Settings > After the download): the whole version is kept")
		return rl
	}
	keep := mergeKeep(audioToKeep(P, orig, rl.MI.Audio), need, len(rl.MI.Audio))
	if len(keep) == 0 {
		return rl
	}
	ids, err := mux.AudioIDs(rl.Path)
	if err != nil || len(ids) != len(rl.MI.Audio) {
		c.Log(key, "The sound of this version could not be extracted (track numbers do not match): the whole version is kept")
		return rl
	}
	var sel []string
	for _, i := range keep {
		sel = append(sel, strconv.Itoa(ids[i]))
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return rl
	}
	out := filepath.Join(dir, stashName.ReplaceAllString(key, "_")+"-"+strconv.Itoa(hashOf(cd.S.ID))+".mka")
	c.Step(key, fmt.Sprintf("Keeping only the sound (%s)", short(cd.S.Title, 40)), 0)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Hour)
	defer cancel()
	cmd := exec.CommandContext(ctx, media.Exe("mkvmerge"), "-o", out, "--no-video", "--no-chapters", "--no-attachments",
		"--no-global-tags", "--audio-tracks", strings.Join(sel, ","))
	for _, i := range keep { // what was heard in a track without a language goes along
		if l := rl.MI.Audio[i].Lang; l != "" && l != "und" {
			cmd.Args = append(cmd.Args, "--language", strconv.Itoa(ids[i])+":"+l)
		}
	}
	cmd.Args = append(cmd.Args, c.signsArgs(rl.Path)...)
	cmd.Args = append(cmd.Args, rl.Path)
	if b, err := cmd.CombinedOutput(); err != nil {
		if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 1 { // 1 = warnings only
			c.Log(key, "The sound could not be extracted ("+short(strings.TrimSpace(string(b)), 120)+"): the whole version is kept")
			_ = os.Remove(out)
			return rl
		}
	}
	nmi, err := media.Probe(out, media.Options{MediaInfo: true, ScanFrames: true, Exact: true})
	if err != nil || len(nmi.Audio) != len(keep) || (rl.MI.Duration > 0 && absf(nmi.Duration-rl.MI.Duration) > 3) {
		c.Log(key, "The extracted sound did not pass the check (tracks or length differ): the whole version is kept")
		_ = os.Remove(out)
		return rl
	}
	src := SourceFromMedia(cd.S.ID, "release", cd.S.Title, nmi)
	// the version keeps its description (resolution, edition, size) so the planner judges it as before, but its video is gone:
	// the "video refused" mark keeps it from ever being chosen as the video, while its sound stays usable
	src.Video, src.SizeGB, src.Penalty, src.CFScore = rl.Src.Video, rl.Src.SizeGB, rl.Src.Penalty, rl.Src.CFScore
	src.VideoBlocked = append(append([]string{}, rl.Src.VideoBlocked...), "only the sound of this version was kept")
	before := float64(rl.MI.Size) / GB
	c.DeleteDownloads([]Handle{rl.Handle}, "the sound was extracted, the big version is no longer needed")
	c.Log(key, fmt.Sprintf("Kept only the sound of '%s': %d of %d tracks, %.1f GB instead of %.1f GB", short(cd.S.Title, 60), len(keep), len(rl.MI.Audio), float64(nmi.Size)/GB, before))
	c.filmFile(key, out)
	om := map[int]int{}
	for n, i := range keep {
		om[i] = n
	}
	return &Real{Path: out, Handle: Handle{Client: stashClient, ID: out}, MI: nmi, Src: src, OrdMap: om}
}

// sweepStash removes extracted files that nothing has used for a long time (an abandoned file's leftovers).
func (c *Ctx) sweepStash(maxAge time.Duration, busy map[string]bool) []string {
	dir := c.stashDir()
	if dir == "" {
		return nil
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var done []string
	var inUse []string
	for k := range busy {
		inUse = append(inUse, stashName.ReplaceAllString(k, "_")+"-")
	}
	for _, e := range ents {
		if slices.ContainsFunc(inUse, func(p string) bool { return strings.HasPrefix(e.Name(), p) }) {
			continue
		}
		fi, err := e.Info()
		if err != nil || e.IsDir() || !strings.HasSuffix(e.Name(), ".mka") || time.Since(fi.ModTime()) < maxAge {
			continue
		}
		if os.Remove(filepath.Join(dir, e.Name())) == nil {
			done = append(done, "stash: "+short(e.Name(), 60))
		}
	}
	return done
}

// mergeKeep adds the tracks the plan really uses to the ones worth keeping (sorted, no duplicates, only real tracks).
func mergeKeep(keep, need []int, n int) []int {
	seen := map[int]bool{}
	var out []int
	for _, l := range [][]int{keep, need} {
		for _, i := range l {
			if i >= 0 && i < n && !seen[i] {
				seen[i] = true
				out = append(out, i)
			}
		}
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}
