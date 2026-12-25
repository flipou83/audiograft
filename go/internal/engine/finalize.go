//go:build cgo

package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/flipou83/audiograft/internal/planner"
	"github.com/flipou83/audiograft/internal/titles"
	"hash/crc32"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/flipou83/audiograft/internal/arr"
	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/mux"
)

func freeBytes(dir string) float64 {
	var s syscall.Statfs_t
	if syscall.Statfs(dir, &s) != nil {
		return 1e18
	}
	return float64(s.Bavail) * float64(s.Bsize)
}

// roomWait is how long an assembly waits for room on the library's drive: giving up would throw its downloads away.
var roomWait = 6 * time.Hour

const stepRoom = "Waiting for room on the drive of the library"

func (c *Ctx) waitRoom(key string, need float64, dirs ...string) (full string) {
	for end := time.Now().Add(roomWait); ; {
		others := c.building.start(key, need) // the assemblies already under way will fill their part of the same drive
		full = ""
		for _, d := range dirs {
			if freeBytes(d) < need+others {
				full = d
			}
		}
		if full == "" {
			return ""
		}
		c.building.end(key) // one that waits takes no room from the others
		if time.Now().After(end) {
			return full
		}
		c.Step(key, stepRoom, 0)
		c.TouchStep(key)
		c.sleep(30 * time.Second)
	}
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func removeQuiet(p string) {
	if p != "" && exists(p) {
		_ = os.Remove(p)
	}
}

// moveFile renames, or, across two disks, copies then removes the source. The copy is made under a temporary name, so
// that an interrupted move never leaves a half file under the real name.
func moveFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	part := dst + ".audiograft-part"
	err := copyFile(src, part)
	if err == nil {
		err = os.Rename(part, dst)
	}
	if err != nil {
		removeQuiet(part)
		return err
	}
	return os.Remove(src)
}

// copyFile copies a film with its permissions and owner (Radarr/Sonarr must still be able to touch it), and only
// reports success once the bytes are really on the disk: the source is often deleted right after.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if fi, err := os.Stat(src); err == nil {
		_ = os.Chmod(dst, fi.Mode())
		if sys, ok := fi.Sys().(*syscall.Stat_t); ok {
			_ = os.Chown(dst, int(sys.Uid), int(sys.Gid)) // refused when not running as root: the copy keeps our owner
		}
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func (c *Ctx) arrView(item Item) arr.FileScore {
	return c.Arr(item.App).FileScoreOf(item.Arr(), "")
}

func labTrack(t media.AudioTrack) string {
	ch := map[int]string{1: "1.0", 2: "2.0", 6: "5.1", 8: "7.1"}[t.Channels]
	if ch == "" && t.Channels != 0 {
		ch = fmt.Sprint(t.Channels)
	}
	return strings.TrimSpace(fmt.Sprintf("%s %s %s", or(t.Lang, "?"), or(t.Cls, "?"), ch))
}

func labVideo(v *media.Video) string {
	if v == nil {
		return ""
	}
	var p []string
	for _, x := range []string{v.Codec, v.Res, v.HDR} {
		if x != "" {
			p = append(p, x)
		}
	}
	if v.Kbps > 0 {
		p = append(p, fmt.Sprintf("~%.1f Mbps", float64(v.Kbps)/1000))
	}
	return strings.Join(p, " ")
}

func intPtr(i int64) *int64 { return &i }

// Finalize builds the new file from the approved plan, checks it, swaps it in, tells Radarr/Sonarr, and deletes the
// downloads. Nothing touches the original until the new file is assembled AND verified; the original is kept as a
// backup during the swap and put back if Radarr/Sonarr rate the new file lower.
func (c *Ctx) Finalize(key string) (err error) {
	finalizing.Add(1)
	defer finalizing.Add(-1)
	if it := c.DB.GetItem(key); it != nil && it.Plan != "" {
		var p StoredPlan
		if json.Unmarshal([]byte(it.Plan), &p) == nil && p.CleanOnly {
			return c.cleanItem(key, *it, p)
		}
	}
	cfg := c.Config()
	it := c.DB.GetItem(key)
	if it == nil || it.Plan == "" {
		return skipf("there is no plan to apply")
	}
	item := *it
	var plan StoredPlan
	if e := json.Unmarshal([]byte(item.Plan), &plan); e != nil {
		return skipf("the stored plan is unreadable: %v", e)
	}
	target := LocalPath(cfg, item.Path, "arr")
	st, e := os.Stat(target)
	if e != nil {
		return skipf("file not found - check path mapping")
	}
	// stopped while it waited for its video check, when its downloads were already removed: nothing failed
	var early bool
	if c.DB.KVGet("early:"+key, &early) {
		c.DB.KVDel("early:" + key)
		if _, e := os.Stat(plan.Base.Path); e != nil && plan.Base.ID != "existing" {
			return skipf(restarted)
		}
		for _, d := range plan.Donors {
			if _, e := os.Stat(d.Path); e != nil && d.ID != "existing" {
				return skipf(restarted)
			}
		}
	}
	defer func() { // (a program that is stopped does not come here: that is what the note is for)
		c.DB.KVDel("early:" + key)
	}()
	if st.Size() != plan.TargetSize || absf(float64(st.ModTime().UnixNano())/1e9-plan.TargetMTime) > 1 {
		return skipf("the file changed since the plan was made - search again")
	}
	c.DB.UpdateItem(key, F{"status": "running", "progress": 0})
	before := c.arrView(item)
	requireNotLower := config.At(cfg, "after.require_score_not_lower") != false && !c.Damaged(item) // a damaged file is never put back for its rating
	if requireNotLower && FrankensteinScoring(cfg) && plan.NewTitle != "" && before.Score != nil {
		if p := c.Parse(item.App, plan.NewTitle); p != nil && p.Score != nil && *p.Score < *before.Score {
			return skipf("the new file would be rated %d by %s, lower than the current %d: nothing was changed", *p.Score, capital(item.App), *before.Score)
		}
	}
	localTmp := beside(target, ".audiograft-tmp")
	tmp := localTmp
	work := strings.TrimSpace(config.Str(cfg, "after.work_dir"))
	if work != "" {
		_ = os.MkdirAll(work, 0o755)
		tmp = filepath.Join(work, key+".audiograft-tmp.mkv")
	}
	handles := func() []Handle {
		var hs []Handle
		for _, d := range plan.Downloads {
			hs = append(hs, d.Handle)
		}
		return hs
	}
	// The new file holds an exact copy of everything that was taken from the downloads: once that is proved, they only
	// fill the drive while the film waits for its video check. (A damaged version would be downloaded elsewhere anyway.)
	c.mu.Lock()
	if c.early == nil {
		c.early = map[string]func(){}
	}
	c.early[key] = func() {
		if hs := handles(); len(hs) > 0 {
			c.DB.KVSet("early:"+key, true)
			c.Log(key, "The new file is identical to its sources: the downloads are removed now, before the video check")
			c.Cleanup(hs)
		}
	}
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.early, key); c.mu.Unlock() }()
	basePath := plan.Base.Path
	var finalPath string
	var built *media.Info // what the new file contains, read while verifying it
	nameNote := ""
	defer func() {
		for _, p := range []string{tmp, localTmp} {
			removeQuiet(p)
		}
	}()
	runErr := func() (err error) {
		bi, e := os.Stat(basePath)
		if e != nil {
			return e
		}
		need := float64(bi.Size())*1.05 + float64(1<<30)
		if len(plan.Donors) > 0 { // the sound that is added has its own weight
			if mi, e := media.Probe(basePath, media.Options{}); e == nil {
				for _, d := range plan.Donors {
					for _, t := range d.Tracks {
						need += mi.Duration * float64(media.GuessBps(t.Cls)) / 8 * 1.3
					}
				}
			}
		}
		dirs := []string{filepath.Dir(target)}
		if work != "" {
			dirs = append(dirs, work)
		}
		defer c.building.end(key)
		switch full := c.waitRoom(key, need, dirs...); full {
		case "":
		case work:
			return skipf("not enough free disk space in the work folder %s", work)
		default:
			return skipf("not enough free disk space next to the file")
		}
		donorCh := make([][]int, len(plan.Donors)) // channels of the lent tracks, read once per file
		for k, d := range plan.Donors {
			donorCh[k] = channelCounts(d.Path)
		}
		// read once, used three times (progress bar, assembly, verification): each reading costs ffprobe, mediainfo and a
		// look at frames
		baseInfo, e := media.Probe(basePath, media.DefaultOptions)
		if e != nil {
			return e
		}
		if plan.Base.ID != "existing" { // a plan may be old (made before a restart, or by an earlier version of Audiograft)
			cur, e := c.readCurrent(item, target, media.Options{})
			if e != nil {
				return e
			}
			if cur.Approx {
				if why := aboutTheLength(cur.Duration, baseInfo.Duration); why != "" {
					c.failPlanBase(key, plan, why)
					return skipf("%s", why)
				}
			} else if d, _ := lengthGap(cur.Duration, baseInfo.Duration); cur.Duration <= 0 || d < -c.lengthTolerance() || d > 60 {
				c.failPlanBase(key, plan, "another length than your file")
				return skipf("durations too different (%.0fs vs %.0fs): another cut?", cur.Duration, baseInfo.Duration)
			}
		}
		c.startParts(key, plan, baseInfo, donorCh)
		c.Step(key, "Assembling the new file", c.partsMean(key))
		spec := mux.Spec{Out: tmp, Base: basePath}
		spec.Clean = c.cleanFor(key, basePath) // the file is rebuilt anyway: what is not wanted leaves at the same time
		var donorIDs [][]int
		for k, d := range plan.Donors {
			ids, e := mux.AudioIDs(d.Path)
			if e != nil {
				return e
			}
			var sel []int
			var delay []float64
			var lang, name []string
			for _, t := range d.Tracks {
				if t.Ordinal < 0 || t.Ordinal >= len(ids) {
					return skipf("a donor file has no audio track number %d", t.Ordinal)
				}
				sel = append(sel, ids[t.Ordinal])
				delay = append(delay, t.DelayMS)
				lang = append(lang, t.Lang)
				name = append(name, media.AudioTrack{Lang: t.Lang, Cls: t.Cls, Channels: at(donorCh[k], t.Ordinal), Title: t.Name}.StandardName())
			}
			donorIDs = append(donorIDs, sel)
			dn := mux.Donor{Path: d.Path, IDs: sel, DelayMs: delay, Lang: lang, Name: name}
			if len(d.Tracks) > 0 {
				dn.Scale = d.Tracks[0].Scale
			}
			spec.Donors = append(spec.Donors, dn)
		}
		total := len(baseInfo.Audio)
		all := len(plan.Keep) == total
		for i, o := range plan.Keep {
			if o != i {
				all = false
			}
		}
		spec.KeepAll, spec.BaseKeep = all, plan.Keep
		if len(plan.Order) > 0 {
			bids, e := mux.AudioIDs(basePath)
			if e != nil {
				return e
			}
			dpos := map[string]int{}
			dtr := map[string]map[int]int{}
			for n, d := range plan.Donors {
				dpos[d.ID] = n
				dtr[d.ID] = map[int]int{}
				for i, t := range d.Tracks {
					dtr[d.ID][t.Ordinal] = donorIDs[n][i]
				}
			}
			for _, o := range plan.Order {
				switch {
				case o.Src == plan.Base.ID && o.Ordinal < len(bids):
					spec.Order = append(spec.Order, [2]int{0, bids[o.Ordinal]})
				default:
					if n, ok := dpos[o.Src]; ok {
						spec.Order = append(spec.Order, [2]int{n + 1, dtr[o.Src][o.Ordinal]})
					}
				}
			}
		}
		spec.BaseNames = map[int]string{}
		heard := *baseInfo
		heard.Audio = slices.Clone(baseInfo.Audio)
		baseName := strings.TrimSuffix(filepath.Base(target), filepath.Ext(target))
		if plan.Base.ID != "existing" {
			baseName = ""
			for _, s := range plan.Sources {
				if s.GUID == plan.Base.ID {
					baseName = s.Release
				}
			}
		}
		c.applyHeard(basePath, &heard)
		spec.BaseLangs = map[int]string{}
		for i, t := range media.MarkFrench(baseName, heard.Audio) {
			spec.BaseNames[t.Ordinal] = t.StandardName()
			if t.Lang != baseInfo.Audio[i].Lang { // the new file says what the old one did not
				spec.BaseLangs[t.Ordinal] = t.Lang
			}
		}
		if plan.Subs != nil && plan.Base.ID != "existing" {
			spec.Subs = []mux.SubDonor{{Path: target, IDs: plan.Subs.IDs, DelayMs: plan.Subs.DelayMS, Scale: plan.Subs.Scale}}
			if plan.Subs.Styled {
				spec.Subs[0].Fonts = mux.Fonts(target)
			}
		}
		cmd, e := mux.BuildCommand(spec)
		if e != nil {
			return e
		}
		c.builds.enter(c, key, item.Title, false, c.assembliesAtOnce, func(place, of int) {
			c.part(key, waitText("the assembly", place, of), partFinal, 0, "In the queue")
		})
		defer c.builds.free(key)
		_, warns, e := mux.Run(cmd, func(p int) {
			c.part(key, "Assembling the new file", -1, 0.95*float64(p), "Assembling")
		})
		if e != nil && len(spec.Subs) > 0 && !errors.Is(e, mux.ErrStalled) { // the film matters more than its subtitles
			c.Warn(key, "The subtitles of the present file could not be added, the file is assembled without them: %v", e)
			spec.Subs = nil
			if cmd, e = mux.BuildCommand(spec); e == nil {
				_, warns, e = mux.Run(cmd, func(p int) {
					c.part(key, "Assembling the new file", -1, 0.95*float64(p), "Assembling")
				})
			}
		}
		if e != nil {
			return e
		}
		for _, w := range warns {
			c.Warn(key, "mkvmerge: %s", w)
		}
		expected := *baseInfo // what must be found in the new file, once cleaned
		expected.Audio = slices.Clone(baseInfo.Audio)
		for o, l := range spec.BaseLangs {
			expected.Audio[o].Lang = l
		}
		expected.NSub = spec.Clean.Expected(baseInfo.NSub)
		if spec.Clean.Any() {
			expected.NCover -= spec.Clean.DropPosters
		}
		for _, d := range spec.Subs {
			expected.NSub += len(d.IDs)
			expected.NAttach += len(d.Fonts)
		}
		built, e = c.verify(key, plan, &expected, basePath, tmp, cfg)
		if e != nil {
			return e
		}
		c.part(key, "Replacing the file", -1, 95, "Putting in place")
		newTarget := ""
		if config.At(cfg, "after.rename_to_match") != false {
			title := plan.NewTitle
			if title == "" || !keepsEpisode(item, title, target) {
				title = strings.TrimSuffix(filepath.Base(target), filepath.Ext(target))
			}
			if nm, _, note := c.bestName(item, title, strings.TrimSuffix(filepath.Base(target), filepath.Ext(target)), built.Audio, plan); note != "" {
				title, nameNote = nm, note
				c.Logf(key, "%s", note)
				if nm, _, why := c.pointedName(item, title, built.Audio); nm != "" {
					title, nameNote = nm, note+"\n"+why
					c.Logf(key, "%s", why)
				}
			}
			if !keepsEpisode(item, title, target) {
				title = strings.TrimSuffix(filepath.Base(target), filepath.Ext(target))
			}
			cand := filepath.Join(filepath.Dir(target), title+".mkv")
			if filepath.Base(cand) != filepath.Base(target) && !exists(cand) && len(filepath.Base(cand)) <= 240 {
				newTarget = cand
			}
		}
		if newTarget == "" && !strings.HasSuffix(strings.ToLower(target), ".mkv") { // .mp4/.avi/... become .mkv
			// never write Matroska under an .mp4 name: when "Film.mkv" is already another file, a free name is taken
			newTarget = freeName(strings.TrimSuffix(target, filepath.Ext(target)), ".mkv")
			c.Logf(key, "The file is %s: the improved version is saved as .mkv", filepath.Ext(target))
		}
		// the last look: hours may have passed since the first line of this function
		if now, e := os.Stat(target); e != nil {
			return skipf("file not found - check path mapping")
		} else if now.Size() != st.Size() || !now.ModTime().Equal(st.ModTime()) {
			return skipf("the file changed while the new one was being built - search again")
		}
		finalPath, e = c.replace(key, target, tmp, cfg, newTarget, requireNotLower)
		if e != nil {
			return e
		}
		if finalPath != target {
			c.Logf(key, "New file name: %s", filepath.Base(finalPath))
			// recorded at once: if the program stops during what follows, the start-up recovery must not think the film
			// vanished and put the old one back beside the new one
			c.DB.UpdateItem(key, F{"path": renamedPath(item.Path, finalPath)})
		}
		return nil
	}
	func() {
		defer func() {
			if r := recover(); r != nil {
				c.rememberSources(key, &plan, "failed", fmt.Sprint(r))
				c.Cleanup(handles())
				c.PurgeCache(key, nil)
				panic(r)
			}
		}()
		err = runErr()
	}()
	if err != nil {
		c.rememberSources(key, &plan, "failed", short(err.Error(), 200))
		c.Cleanup(handles())
		c.PurgeCache(key, nil)
		return err
	}
	c.Cleanup(handles()) // the work is done: nothing downloaded is kept
	c.PurgeCache(key, nil)
	arrPath := item.Path
	renamed := ""
	if finalPath != target {
		arrPath = renamedPath(item.Path, finalPath)
		renamed = arrPath
	}
	after := c.notify(key, item, cfg, finalPath, &before, renamed, false)
	c.mu.Lock()
	backup := c.backups[key]
	delete(c.backups, key)
	c.mu.Unlock()
	var b, n *int
	b = before.Score
	if after != nil {
		n = after.Score
	}
	if requireNotLower && backup != "" && b != nil && n != nil && *n < *b {
		if !c.revertSwap(key, item, finalPath, target, backup) {
			return skipf("%s rates the new file %d, lower than the original %d, and the original could not be put back (it is kept here: %s)", capital(item.App), *n, *b, backup)
		}
		return skipf("%s rates the new file %d, lower than the original %d: the original file was put back", capital(item.App), *n, *b)
	}
	if backup != "" && !config.Bool(cfg, "after.keep_backup") {
		if os.Remove(backup) == nil {
			c.DB.DelBackup(backup)
		}
	}
	if after != nil {
		c.protectAfterSwap(key, item, cfg, &before, renamed, after)
	}
	c.archiveCopy(key, finalPath)
	nw := *built // the very file that was verified, now under its final name
	nw.Path = finalPath
	c.rememberSources(key, &plan, "applied", "")
	var bc struct {
		Audio []media.AudioTrack `json:"audio"`
		Video *media.Video       `json:"video"`
	}
	if item.Current != "" {
		_ = json.Unmarshal([]byte(item.Current), &bc)
	}
	kept := map[int]bool{}
	for _, o := range plan.Keep {
		kept[o] = true
	}
	ch := Change{SizeBefore: intPtr(st.Size()), ScoreBefore: b, ScoreAfter: n, VideoBefore: labVideo(bc.Video), VideoAfter: labVideo(nw.Video),
		Note: c.whyLines(item, plan, bc.Video, &nw, target, finalPath, b, n) + or2(nameNote), Sources: plan.Sources, Remux: c.remuxRef(item, nw.Video, nw.Duration)}
	if fi, e := os.Stat(finalPath); e == nil {
		ch.SizeAfter = intPtr(fi.Size())
	}
	for _, t := range bc.Audio {
		ch.AudioBefore = append(ch.AudioBefore, labTrack(t))
	}
	for _, t := range nw.Audio {
		ch.AudioAfter = append(ch.AudioAfter, labTrack(t))
	}
	_, donorPos := outputPositions(plan)
	for n, d := range plan.Donors {
		for i, t := range d.Tracks {
			name := t.Name
			if j := donorPos[n][i]; j < len(nw.Audio) && nw.Audio[j].Title != "" {
				name = nw.Audio[j].Title // the name as it is really written in the file
			}
			ch.Added = append(ch.Added, name)
		}
	}
	if plan.Base.ID == "existing" {
		for o, t := range bc.Audio {
			if !kept[o] {
				ch.Removed = append(ch.Removed, labTrack(t))
			}
		}
	}
	c.DB.AddChange(key, "applied", ch)
	c.remedyResult(key, true)
	expl := strings.Join(plan.Explain[:min(3, len(plan.Explain))], "; ")
	hist := expl
	if b != nil && n != nil {
		hist += fmt.Sprintf(" | score %d -> %d", *b, *n)
	}
	c.DB.AddHistory(key, "modified", hist)
	now := Now()
	c.DB.UpdateItem(key, F{"last_modified": now, "checked": now, "last_detail": now, "available": nil, "fail_count": 0})
	done := F{"status": "done", "step": "Done", "progress": 100, "current": string(nw.Summary()), "plan": nil, "path": arrPath,
		"note": "Updated: " + expl}
	if fi, e := os.Stat(finalPath); e == nil { // Radarr/Sonarr may already have renamed it: the next scan finds it
		done["size"], done["mtime"] = fi.Size(), float64(fi.ModTime().UnixNano())/1e9
	}
	c.DB.UpdateItem(key, done)
	was := CareRow{}
	if plan.Base.ID == "existing" {
		was = c.DB.CareGet(careID(plan.TargetSize, plan.TargetMTime))
	}
	c.careMoved(key, finalPath, was)
	c.DB.ClearAttempts(key)
	c.Log(key, "Done. New file in place and verified.")
	return nil
}

func absf(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}

// outputPositions says where each kept track and each added track ends up in the new file: kept tracks first, then the
// added ones, unless the plan reorders the sound (language order, default track): then the plan's own order is followed.
func outputPositions(plan StoredPlan) (keepPos []int, donorPos [][]int) {
	nAdded := 0
	donorPos = make([][]int, len(plan.Donors))
	for n, d := range plan.Donors {
		nAdded += len(d.Tracks)
		donorPos[n] = make([]int, len(d.Tracks))
	}
	keepPos = make([]int, len(plan.Keep))
	seq := func() {
		j := 0
		for i := range keepPos {
			keepPos[i] = j
			j++
		}
		for n := range donorPos {
			for i := range donorPos[n] {
				donorPos[n][i] = j
				j++
			}
		}
	}
	seq()
	if len(plan.Order) != len(plan.Keep)+nAdded {
		return
	}
	kp := make([]int, len(keepPos))
	dp := make([][]int, len(donorPos))
	for i := range kp {
		kp[i] = -1
	}
	for n := range dp {
		dp[n] = make([]int, len(donorPos[n]))
		for i := range dp[n] {
			dp[n][i] = -1
		}
	}
	for idx, o := range plan.Order {
		found := false
		if o.Src == plan.Base.ID {
			for i, k := range plan.Keep {
				if k == o.Ordinal && kp[i] < 0 {
					kp[i], found = idx, true
					break
				}
			}
		}
		for n, d := range plan.Donors {
			if found || d.ID != o.Src {
				continue
			}
			for i, t := range d.Tracks {
				if t.Ordinal == o.Ordinal && dp[n][i] < 0 {
					dp[n][i], found = idx, true
					break
				}
			}
		}
		if !found {
			return // the order does not match the tracks: keep the plain order
		}
	}
	return kp, dp
}

// verify checks the assembled file BEFORE it replaces anything. Any problem aborts: the original file is untouched.
// base is what the source video file contains; the result is what the new file contains.
func (c *Ctx) verify(key string, plan StoredPlan, base *media.Info, basePath, tmp string, cfg config.Map) (*media.Info, error) {
	c.Step(key, "Verifying the result", c.partsMean(key))
	nw, err := media.Probe(tmp, media.DefaultOptions)
	if err != nil {
		return nil, err
	}
	var problems []string
	if end, why := pictureEnd(nw, tmp); why != "" && !(plan.Base.ID == "existing" && sameEnd(basePath, base.Duration, end)) {
		problems = append(problems, "video data: "+why)
	} else if base.Duration-nw.Duration > c.lengthTolerance() {
		problems = append(problems, fmt.Sprintf("video data: the new file lasts %.0f s, its source %.0f s", nw.Duration, base.Duration))
	}
	if !media.SameVideo(base.Video, nw.Video) {
		problems = append(problems, "video properties changed (Dolby Vision / HDR10+ / format)")
	}
	if nw.NCover > max(0, base.NCover) {
		c.Warn(key, "a poster is still in the new file")
	}
	if base.NSub != nw.NSub || base.NAttach != nw.NAttach || base.NChapters != nw.NChapters {
		problems = append(problems, fmt.Sprintf("subtitles/chapters/attachments differ (%d/%d/%d expected, %d/%d/%d found)",
			base.NSub, base.NChapters, base.NAttach, nw.NSub, nw.NChapters, nw.NAttach))
	}
	keep := plan.Keep
	keepPos, donorPos := outputPositions(plan)
	relabelled := map[int]bool{} // kept tracks described differently in the new file
	nAdded := 0
	for _, d := range plan.Donors {
		nAdded += len(d.Tracks)
	}
	if len(nw.Audio) != len(keep)+nAdded {
		problems = append(problems, fmt.Sprintf("expected %d audio tracks, found %d", len(keep)+nAdded, len(nw.Audio)))
	} else {
		for i, o := range keep {
			if o < len(base.Audio) && (nw.Audio[keepPos[i]].Cls != base.Audio[o].Cls || nw.Audio[keepPos[i]].Lang != base.Audio[o].Lang) {
				// the labels alone (class, language) prove nothing: two programs can describe the same track in other words. Its
				// content decides, below; without that check it stays a problem.
				if config.Bool(cfg, "checks.verify_video_hash") {
					relabelled[i] = true
				} else {
					problems = append(problems, fmt.Sprintf("kept track %d changed", o))
				}
			}
		}
		for n, d := range plan.Donors {
			for i, t := range d.Tracks {
				if j := donorPos[n][i]; nw.Audio[j].Cls != t.Cls && !readsAsCore(t.Cls, nw.Audio[j].Cls) {
					problems = append(problems, fmt.Sprintf("added track '%s' became %s (Atmos/DTS:X lost?)", t.Name, nw.Audio[j].Cls))
				}
			}
		}
	}
	if config.Bool(cfg, "checks.verify_video_hash") && len(problems) == 0 {
		const vs = "Verifying the video is bit-for-bit identical"
		c.part(key, vs, 0, 50, "Verifying")
		// one reading of each file gives the proof for the picture and for every sound track
		old, e1 := media.Digests(basePath, base, c.partRead(key, vs, 0, 50, 65, basePath))
		made, e2 := media.Digests(tmp, nw, c.partRead(key, vs, 0, 65, 80, tmp))
		if e1 != nil || e2 != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", notRead, short(fmt.Sprint(errors.Join(e1, e2)), 100)))
		} else if old.Video != made.Video {
			if same, units, known, e := media.SameVideoData(base.Video.Codec, basePath, tmp, c.partRead(key, vs, 0, 80, 100, basePath)); known && same && e == nil {
				c.Logf(key, "Video identical: the %d pieces of picture data are all there, bit for bit (only headers were written again)", units)
			} else
			// the packets are not byte for byte the same (often a file whose time stamps or packet order mkvmerge tidies up):
			// the pictures themselves are then compared at several places, which is what really matters
			if ok, detail := c.samePictures(key, basePath, tmp, base.Duration, strings.HasSuffix(strings.ToLower(basePath), ".mkv")); ok {
				c.Warn(key, "the video packets are stored differently but the pictures are identical (%s)", detail)
			} else {
				problems = append(problems, "video data is not identical ("+detail+")")
			}
		}
		if e1 == nil && e2 == nil {
			for i, o := range keep { // your own tracks, that nothing should have touched
				j := keepPos[i]
				if o >= len(old.Audio) {
					continue
				}
				if old.Audio[o] == made.Audio[j] {
					if relabelled[i] {
						c.Logf(key, "Kept track %d is bit for bit the same, only its description changed (%s %s, now %s %s)", o,
							base.Audio[o].Lang, base.Audio[o].Cls, nw.Audio[j].Lang, nw.Audio[j].Cls)
					}
					continue
				}
				if relabelled[i] { // other words AND another content
					problems = append(problems, fmt.Sprintf("kept track %d changed", o))
					continue
				}
				was, is := old.Bytes[base.Audio[o].Index], made.Bytes[nw.Audio[j].Index]
				if matroska(basePath) && was > 0 && is > 0 && absf(float64(is-was)) > 0.005*float64(was) {
					problems = append(problems, fmt.Sprintf("kept track %d changed (%d bytes before, %d after)", o, was, is))
				} else {
					c.Warn(key, "kept track %d is stored differently in the new file (usually harmless)", o)
				}
			}
		}
	}
	if len(problems) == 0 {
		const as = "Verifying the added audio is bit-for-bit identical"
		c.part(key, as, 0, 100, "Verified")
		for n, d := range plan.Donors {
			mkvDonor := matroska(d.Path)
			var cuts map[int]cutHash
			if mkvDonor {
				cuts = cutHashes(d.Path, d.Tracks, nw.Duration, c.partRead(key, as, 1+donorPos[n][0], 60, 75, d.Path))
			}
			for i, t := range d.Tracks {
				j := donorPos[n][i]
				c.part(key, as, 1+j, 60, "Verifying")
				b := ""
				made, e2 := media.Digests(tmp, nw, c.partRead(key, as, 1+j, 60, 75, tmp))
				if e2 == nil {
					b = made.Audio[j]
				}
				same, cut, shift, e1 := addedAudioMatches(d.Path, t, b, mkvDonor, nw.Duration, cuts, c.partRead(key, as, 1+j, 75, 90, d.Path))
				c.part(key, as, 1+j, 90, "Waiting for the alignment check")
				if same && cut > 0 {
					c.Logf(key, "Added audio '%s': the first %d packets were left out on purpose (the sound is moved %d ms earlier); the rest is identical", t.Name, cut, -shift)
				}
				if e1 != nil || e2 != nil { // not read to the end (a slow or absent disk): that says nothing against the version
					problems = append(problems, fmt.Sprintf("%s: %v", notRead, short(fmt.Sprint(errors.Join(e1, e2)), 100)))
				} else if !same {
					msg := fmt.Sprintf("added audio '%s' is not identical to the source", t.Name)
					if shift < 0 {
						msg += fmt.Sprintf(" (moved %d ms earlier)", -shift)
					}
					if mkvDonor {
						problems = append(problems, msg)
					} else {
						c.Warn(key, "%s (different container, usually harmless)", msg)
					}
				}
			}
		}
	}
	if len(problems) == 0 {
		const al = "Verifying sound alignment in the new file"
		c.Step(key, al, c.partsMean(key))
		for n, d := range plan.Donors {
			baseRef := -1
			for i, o := range keep {
				if o == d.Ref[0] {
					baseRef = keepPos[i]
				}
			}
			for i := range d.Tracks {
				j := donorPos[n][i]
				c.part(key, al, 1+j, 90, "Checking the alignment")
				tol, every := config.Float(cfg, "checks.sync_tolerance_ms"), config.Float(cfg, "checks.sync_every_min")*60
				ok, msg := false, ""
				if baseRef >= 0 {
					ok, msg = c.syncer().CheckAligned(tmp, baseRef, j, nw.Duration, tol, every)
				}
				if baseRef < 0 || (!ok && strings.HasPrefix(msg, "could not align")) {
					// another language or another mix: it is judged against the very track it comes from, whose place was measured
					ok, msg = c.syncer().alignedLikeItsSource(d.Path, d.Tracks[i], tmp, j, nw.Duration, tol, every)
				}
				if !ok {
					problems = append(problems, msg)
				}
				c.part(key, al, 1+j, 100, "Verified")
			}
		}
	}
	videoCheck := false // the downloads may have been removed on purpose before that check
	if len(problems) == 0 {
		problems = c.checkNew(key, plan, nw, tmp, donorPos)
		videoCheck = len(problems) > 0
	}
	if len(problems) > 0 {
		// whatever was read is read again next time: a disk that answered wrongly once must not count twice
		media.Forget(basePath)
		media.Forget(tmp)
		for _, d := range plan.Donors {
			media.Forget(d.Path)
		}
		// a source that vanished while it was being checked proves nothing against it: it is not set aside
		sources := []string{basePath}
		for _, d := range plan.Donors {
			sources = append(sources, d.Path)
		}
		for _, p := range sources {
			if _, e := os.Stat(p); e != nil && !videoCheck {
				c.Err(key, "A downloaded file disappeared while the new file was being checked: %s", p)
				return nil, skipf("a downloaded file disappeared during the check (%s) - your original file was NOT touched; try this file again", short(filepath.Base(p), 80))
			}
		}
		for _, p := range problems {
			c.Err(key, "VERIFICATION FAILED: %s", p)
		}
		// the sources that caused it are not used again for this file, so the next try builds another combination
		blame := map[string]bool{}
		for _, p := range problems {
			if strings.HasPrefix(p, notRead) {
				continue
			}
			if aboutThePicture(p) {
				if plan.Base.ID != "" && plan.Base.ID != "existing" {
					blame[plan.Base.ID] = true
				}
			} else {
				for _, d := range plan.Donors {
					blame[d.ID] = true
				}
			}
		}
		for g := range blame {
			c.DB.MarkRelease(key, g, "failed")
			c.DB.AddAttempt(key, g, g, "failed", short(problems[0], 120))
		}
		c.verifyForensics(key, plan, basePath, tmp, problems)
		return nil, skipf("verification failed (%s) - your original file was NOT touched", short(strings.Join(problems, "; "), 160))
	}
	c.Log(key, "Verified: video identical, audio identical, sound aligned, Dolby Vision/HDR10+/Atmos flags preserved")
	return nw, nil
}

const notRead = "a file could not be read to the end during the checks"

// aboutThePicture: the problem comes from the version that gives the picture (and the tracks kept with it), so the
// versions that only lend their sound are not set aside for it.
func matroska(p string) bool {
	// only these keep a track byte for byte: from a .ts, mkvmerge removes the wrapping of each AAC packet, for example
	ext := strings.ToLower(filepath.Ext(p))
	return ext == ".mkv" || ext == ".mka"
}

func aboutThePicture(p string) bool {
	return strings.Contains(p, "video data") || strings.HasPrefix(p, "expected") || strings.HasPrefix(p, "video properties") ||
		strings.HasPrefix(p, "subtitles/chapters") || strings.HasPrefix(p, "kept track")
}

// addedAudioMatches tells whether the track written in the new file is the donor's track, bit for bit. When the sound is
// moved earlier (a negative sync) mkvmerge leaves out the first packets, those that would start before zero: they are
// left out of the donor's hash too, otherwise every such sound would look damaged. A packet more or less at the edge of
// the cut is allowed for. cut is the number of packets left out, shift the sync in ms.
func addedAudioMatches(donorPath string, t PlanTrack, newMD5 string, mkvDonor bool, dur float64, cuts map[int]cutHash, cb media.Progress) (same bool, cut, shift int, err error) {
	shift = int(math.RoundToEven(t.DelayMS))
	if shift >= 0 || !mkvDonor {
		mi, e := media.Probe(donorPath, media.Options{})
		if e != nil {
			return false, 0, shift, e
		}
		d, e := media.Digests(donorPath, mi, cb) // (already known: it was read when the download was measured)
		if e != nil {
			return false, 0, shift, e
		}
		return t.Ordinal < len(d.Audio) && d.Audio[t.Ordinal] == newMD5, 0, shift, nil
	}
	known, ok := cuts[t.Ordinal]
	if !ok {
		skips, e := media.CutCandidates(donorPath, t.Ordinal, shift, t.Scale)
		if e != nil {
			return false, 0, shift, e
		}
		sums, e := media.StreamMD5Skips(donorPath, t.Ordinal, skips, 0, dur, cb)
		if e != nil {
			return false, 0, shift, e
		}
		known = cutHash{skips, sums}
	}
	for i, s := range known.sums {
		if s == newMD5 {
			return true, known.skips[i], shift, nil
		}
	}
	return false, known.skips[0], shift, nil
}

// cutHash holds the hashes of one track of a donor, without its first packets, for the likely numbers of packets.
type cutHash struct {
	skips []int
	sums  []string
}

// cutHashes works them out for every track of a donor that is moved earlier, in one reading: the file weighs 30 to 60 GB.
// nil = one track at most, or something went wrong (each track is then read on its own).
func cutHashes(donor string, tracks []PlanTrack, dur float64, cb media.Progress) map[int]cutHash {
	var asks []media.CutAsk
	out := map[int]cutHash{}
	for _, t := range tracks {
		shift := int(math.RoundToEven(t.DelayMS))
		if shift >= 0 {
			continue
		}
		skips, err := media.CutCandidates(donor, t.Ordinal, shift, t.Scale)
		if err != nil {
			return nil
		}
		out[t.Ordinal] = cutHash{skips: skips}
		for _, k := range skips {
			asks = append(asks, media.CutAsk{Ordinal: t.Ordinal, Skip: k})
		}
	}
	if len(out) < 2 {
		return nil
	}
	sums, err := media.StreamMD5Cuts(donor, asks, 0, dur, cb)
	if err != nil {
		return nil
	}
	for i, a := range asks {
		h := out[a.Ordinal]
		h.sums = append(h.sums, sums[i])
		out[a.Ordinal] = h
	}
	return out
}

// onDisk waits until a file is really written on its drive, and no longer only in memory.
func onDisk(p string) error {
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func sameDev(a, b string) bool {
	var x, y syscall.Stat_t
	if syscall.Stat(a, &x) != nil || syscall.Stat(b, &y) != nil {
		return true
	}
	return x.Dev == y.Dev
}

// replace swaps in the new file (the old one becomes a backup). With newTarget the new file gets a different name.
func (c *Ctx) replace(key, target, tmp string, cfg config.Map, newTarget string, forceBackup bool) (_ string, failed error) {
	defer func() { // a failed swap must not leave a whole film's worth of temporary file behind
		if failed != nil {
			removeQuiet(tmp)
		}
	}()
	final := target
	if newTarget != "" {
		final = newTarget
	}
	was, _ := os.Stat(target)
	if fi := was; fi != nil {
		_ = os.Chmod(tmp, fi.Mode())
		if sys, ok := fi.Sys().(*syscall.Stat_t); ok {
			_ = os.Chown(tmp, int(sys.Uid), int(sys.Gid))
		}
	}
	if !sameDev(filepath.Dir(tmp), filepath.Dir(final)) {
		// assembled in a work folder on another disk: copy it next to the target first, then swap with an instant rename
		local := beside(final, ".audiograft-tmp")
		c.DB.KVSet(swapKey+key, swapNote{Tmp: local}) // half a copy of a film: removed at the next start if we are stopped
		if err := copyFile(tmp, local); err != nil {
			removeQuiet(local)
			return "", err
		}
		_ = os.Remove(tmp)
		tmp = local
		// that copy took minutes: Radarr/Sonarr may have put another file there meanwhile
		if now, err := os.Stat(target); was != nil && (err != nil || now.Size() != was.Size() || !now.ModTime().Equal(was.ModTime())) {
			return "", skipf("the file changed while the new one was being built - search again")
		}
	}
	if err := onDisk(tmp); err != nil { // before the old one leaves: a power cut must not find half a film
		return "", err
	}
	keepBackup := config.Bool(cfg, "after.keep_backup")
	backup := ""
	old := beside(target, ".audiograft-old")
	// written down before anything moves: if the program stops in the middle, the next start knows exactly where each
	// file is, instead of guessing from the names in the folder
	note := func(b string) { c.DB.KVSet(swapKey+key, swapNote{Target: target, Final: final, Backup: b, Tmp: tmp}) }
	defer func() { // a roll-back that failed too: the note stays, it is what will repair the film
		if failed == nil || exists(target) {
			c.DB.KVDel(swapKey + key)
		}
	}()
	if keepBackup || forceBackup {
		if bd := config.Str(cfg, "after.backup_dir"); keepBackup && bd != "" {
			_ = os.MkdirAll(bd, 0o755)
			backup = filepath.Join(bd, key+"-"+filepath.Base(target))
		} else {
			backup = beside(target, ".audiograft-bak")
		}
		if err := c.keepOlder(backup); err != nil {
			return "", err
		}
		note(backup)
		if err := moveFile(target, backup); err != nil {
			return "", err
		}
		c.DB.AddBackup(backup)
	} else {
		note(old)
		if err := os.Rename(target, old); err != nil {
			return "", err
		}
	}
	if err := os.Rename(tmp, final); err != nil {
		if backup != "" {
			_ = moveFile(backup, target)
		} else {
			_ = os.Rename(old, target)
		}
		return "", err
	}
	if final != target {
		c.moveCompanions(key, target, final)
	}
	if backup == "" {
		_ = os.Remove(old)
	} else {
		c.mu.Lock()
		c.backups[key] = backup
		c.mu.Unlock()
	}
	return final, nil
}

// extraVideo: a video that goes with a film without being the film.
var extraVideo = regexp.MustCompile(`(?i)[-. _](trailer|sample|featurette|behindthescenes|deleted|interview|scene|short|clip|extra)s?\.[a-z0-9]+$`)

const swapKey = "swap:" // kv entries: a swap under way

// swapNote says where the files of a swap are.
type swapNote struct {
	Target string `json:"target"` // the film before
	Final  string `json:"final"`  // the film after
	Backup string `json:"backup"` // where the film before waits
	Tmp    string `json:"tmp"`    // the new film, before it takes its place
}

// finishSwaps ends the swaps that a stop interrupted, from what was written down. Returns how many originals were put back.
func (c *Ctx) finishSwaps() int {
	back := 0
	for k, v := range c.DB.KVPrefix(swapKey) {
		var n swapNote
		key := strings.TrimPrefix(k, swapKey)
		if it := c.DB.GetItem(key); json.Unmarshal([]byte(v), &n) != nil || (it != nil && it.Status == "running" && c.FinalizeRunning()) {
			continue
		}
		switch {
		case n.Target == "": // stopped during a copy between two disks
			removeQuiet(n.Tmp)
		case n.Backup != "" && exists(n.Backup) && !exists(n.Final) && !exists(n.Target): // between the two renames
			if err := moveFile(n.Backup, n.Target); err != nil {
				c.Warn(key, "Could not check for an interrupted swap: %v", err)
				continue // the note stays: tried again at the next start
			}
			c.DB.DelBackup(n.Backup)
			c.Warn(key, "The previous stop interrupted a file swap: the original file was put back")
			removeQuiet(n.Tmp)
			back++
		case exists(n.Final) && !exists(n.Tmp): // the new film was in place
			if strings.HasSuffix(n.Backup, ".audiograft-old") {
				removeQuiet(n.Backup)
			}
			if it := c.DB.GetItem(key); it != nil && n.Final != n.Target {
				c.moveCompanions(key, n.Target, n.Final)
				c.DB.UpdateItem(key, F{"path": renamedPath(it.Path, n.Final)})
			}
		default: // the original never moved
			if !exists(n.Target) {
				continue // nothing can be seen (share not mounted?): look again later
			}
			removeQuiet(n.Tmp)
		}
		c.DB.KVDel(k)
	}
	return back
}

// filmOfBackup says whether the film a backup belongs to is on the disk (its folder holds a file of the library, or the
// film left the library on purpose while its folder is still there).
func (c *Ctx) filmOfBackup(cfg config.Map, backup string) bool {
	dir, name := filepath.Dir(backup), filepath.Base(backup)
	if bd := strings.TrimSpace(config.Str(cfg, "after.backup_dir")); bd != "" && filepath.Clean(bd) == dir { // "<key>-<name>"
		for _, it := range c.DB.ListItems() {
			if strings.HasPrefix(name, it.Key+"-") {
				return exists(LocalPath(cfg, it.Path, "arr"))
			}
		}
		return true // no longer in the library
	}
	known := false
	stem := strings.TrimSuffix(strings.SplitN(name, ".audiograft-", 2)[0], filepath.Ext(strings.SplitN(name, ".audiograft-", 2)[0]))
	for _, it := range c.DB.ListItems() {
		p := LocalPath(cfg, it.Path, "arr")
		if filepath.Dir(p) != dir {
			continue
		}
		known = true
		if exists(p) && (it.App == "radarr" || strings.HasPrefix(filepath.Base(p), stem) || (it.Season != nil && it.Episode != nil && episodeIn(name, *it.Season, *it.Episode))) {
			return true
		}
	}
	return !known
}

// beside is the name of a working file next to a film: its name and a suffix, shortened when the whole would be longer
// than a file name may be (255 bytes, which accents and Japanese titles reach quickly).
func beside(film, suffix string) string {
	dir, base := filepath.Split(film)
	if len(base)+len(suffix) <= 250 {
		return film + suffix
	}
	cut := base[:150]
	for !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return dir + cut + fmt.Sprintf("~%08x", crc32.ChecksumIEEE([]byte(base))) + suffix
}

var companionExt = map[string]bool{".srt": true, ".ass": true, ".ssa": true, ".sub": true, ".idx": true, ".sup": true, ".vtt": true, ".smi": true,
	".nfo": true, ".jpg": true, ".jpeg": true, ".png": true, ".webp": true, ".bif": true}

// moveCompanions gives the subtitles, the .nfo and the pictures that go with a film ("Film.fr.srt", "Film-poster.jpg") the
// new name of the film. Left behind, the players no longer show them and Radarr removes them.
func (c *Ctx) moveCompanions(key, old, now string) {
	dir := filepath.Dir(old)
	from, to := strings.TrimSuffix(filepath.Base(old), filepath.Ext(old)), strings.TrimSuffix(filepath.Base(now), filepath.Ext(now))
	ents, err := os.ReadDir(dir)
	if err != nil || from == to || from == "" {
		return
	}
	n := 0
	for _, e := range ents {
		rest, ok := strings.CutPrefix(e.Name(), from)
		if !ok || e.IsDir() || rest == "" || (rest[0] != '.' && rest[0] != '-') || !companionExt[strings.ToLower(filepath.Ext(rest))] {
			continue
		}
		dst := filepath.Join(filepath.Dir(now), to+rest)
		if len(to+rest) > 255 || exists(dst) {
			continue
		}
		if os.Rename(filepath.Join(dir, e.Name()), dst) == nil {
			n++
		}
	}
	if n > 0 {
		c.Logf(key, "%d files that go with the film (subtitles, .nfo, pictures) took its new name", n)
	}
}

// keepOlder moves an earlier backup of the same name out of the way. Without this, improving a film a second time
// would overwrite the backup of the real original with the first improved version.
func (c *Ctx) keepOlder(backup string) error {
	if !exists(backup) {
		return nil
	}
	older := backup + ".1"
	for n := 2; exists(older); n++ {
		older = fmt.Sprintf("%s.%d", backup, n)
	}
	if err := os.Rename(backup, older); err != nil {
		return err
	}
	c.DB.DelBackup(backup)
	c.DB.AddBackup(older)
	return nil
}

// freeName is stem+ext, or the first "stem.AudioGraft[.n]+ext" that no file uses.
func freeName(stem, ext string) string {
	name := stem + ext
	for n := 1; exists(name); n++ {
		if n == 1 {
			name = stem + ".AudioGraft" + ext
		} else {
			name = fmt.Sprintf("%s.AudioGraft.%d%s", stem, n, ext)
		}
	}
	return name
}

// renamedPath is the Radarr/Sonarr path of a file that took a new name in the same folder (either separator).
func renamedPath(arrPath, finalPath string) string {
	sep := "/"
	if strings.Contains(arrPath, "\\") && !strings.Contains(arrPath, "/") {
		sep = "\\"
	}
	return arrPath[:strings.LastIndex(arrPath, sep)+1] + filepath.Base(finalPath)
}

// archiveCopy: optional, keeps a copy of the file Audiograft assembled (it does not exist online) on a big disk.
func (c *Ctx) archiveCopy(key, finalPath string) {
	d := strings.TrimSpace(config.Str(c.Config(), "after.archive_dir"))
	if d == "" {
		return
	}
	err := func() error {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
		fi, err := os.Stat(finalPath)
		if err != nil {
			return err
		}
		dest := filepath.Join(d, filepath.Base(finalPath))
		if freeBytes(d) < float64(fi.Size())*1.02+float64(1<<30) {
			return fmt.Errorf("not enough free space in the archive folder")
		}
		if err := copyFile(finalPath, dest+".part"); err != nil {
			removeQuiet(dest + ".part")
			return err
		}
		if err := os.Rename(dest+".part", dest); err != nil {
			return err
		}
		c.DB.AddHistory(key, "archived", dest)
		c.Logf(key, "Copy of the new file kept in the archive folder: %s", dest)
		return nil
	}()
	if err != nil {
		c.Warn(key, "Could not archive a copy of the new file: %v (the new file itself is in place)", err)
	}
}

// notify asks Radarr/Sonarr to rescan; returns their rating of the file afterwards (nil if it cannot be read).
func (c *Ctx) notify(key string, item Item, cfg config.Map, target string, before *arr.FileScore, newArrPath string, protect bool) *arr.FileScore {
	a := c.Arr(item.App)
	var after *arr.FileScore
	func() {
		defer func() {
			if r := recover(); r != nil {
				if IsCancelled(r) {
					panic(r)
				}
				c.Warn(key, "Telling %s about the new file failed: %v", item.App, r)
			}
		}()
		id, err := a.Rescan(item.Arr())
		if err != nil {
			c.Warn(key, "Could not notify %s: %v", item.App, err)
			return
		}
		st := a.WaitCommand(id)
		c.Logf(key, "Asked %s to rescan (%s)", capital(item.App), or(st, "no answer yet"))
		fs := a.FileScoreOf(item.Arr(), newArrPath)
		after = &fs
		if protect {
			c.protectAfterSwap(key, item, cfg, before, newArrPath, after)
		}
	}()
	lib := config.Str(cfg, "tdarr.library_tv")
	if item.App == "radarr" {
		lib = config.Str(cfg, "tdarr.library_movies")
	}
	if lib == "" {
		lib = config.Str(cfg, "tdarr.library_id")
	}
	if config.Bool(cfg, "tdarr.enabled") && config.Str(cfg, "tdarr.url") != "" && lib != "" {
		c.tdarrRequeue(key, cfg, lib, item.Path, newArrPath)
	}
	return after
}

// revertSwap puts the original file back (Radarr/Sonarr rated the new one lower) and tells them. It says whether
// the original is in place again.
func (c *Ctx) revertSwap(key string, item Item, finalPath, target, backup string) bool {
	err := func() error {
		// The original comes back first and the new file is removed only then: at no moment is the film missing.
		// One exception: a backup kept on another disk has to be copied back, and if there is not room for both, the new
		// file goes first (the backup stays until the copy is complete).
		if fi, e := os.Stat(backup); e == nil && !sameDev(filepath.Dir(backup), filepath.Dir(target)) && freeBytes(filepath.Dir(target)) < float64(fi.Size())+float64(1<<30) {
			removeQuiet(finalPath)
		}
		if err := moveFile(backup, target); err != nil {
			return err
		}
		if finalPath != target {
			removeQuiet(finalPath)
			c.moveCompanions(key, finalPath, target)
		}
		c.DB.DelBackup(backup)
		c.Warn(key, "The original file was put back")
		a := c.Arr(item.App)
		id, err := a.Rescan(item.Arr())
		if err == nil {
			a.WaitCommand(id)
		}
		return nil
	}()
	if err != nil {
		c.Err(key, "Could not fully put the original back: %v. Backup: %s", err, backup)
		return false
	}
	c.DB.UpdateItem(key, F{"path": item.Path})
	return true
}

// protectAfterSwap: Sonarr re-rates the file after a rescan. If the new file would be rated worse than the old
// one (or below your profile's minimum), they could search for an "upgrade" and replace it. We stop that by
// un-monitoring the episode. Modes: auto, always, never.
func (c *Ctx) protectAfterSwap(key string, item Item, cfg config.Map, before *arr.FileScore, newArrPath string, after *arr.FileScore) {
	if item.App == "radarr" {
		c.guardMovieScore(key, item, before, newArrPath, after) // films are never un-monitored: the score does the protecting
		return
	}
	mode := or(config.Str(cfg, "after.protect"), "auto")
	if mode == "never" {
		return
	}
	a := c.Arr(item.App)
	if after == nil {
		fs := a.FileScoreOf(item.Arr(), newArrPath)
		after = &fs
	}
	minScore := 0
	if item.ProfileID != 0 {
		minScore = a.MinFormatScore(item.ProfileID)
	}
	cutoff, upgrades := 0, true
	if item.ProfileID != 0 {
		if p, err := c.ProfileSummary(item.App, item.ProfileID); err == nil && p != nil {
			cutoff, upgrades = p.CutoffScore, p.UpgradeAllowed
		}
	}
	var bs, ns *int
	if before != nil {
		bs = before.Score
	}
	ns = after.Score
	reason := ""
	switch {
	case mode == "always":
		reason = "protection set to always"
	case ns == nil:
		reason = "could not read the new rating from " + capital(item.App)
	case bs != nil && *ns < *bs:
		reason = fmt.Sprintf("rating dropped from %d to %d", *bs, *ns)
	case *ns < minScore:
		reason = fmt.Sprintf("rating %d is below your profile's minimum %d", *ns, minScore)
	case upgrades && ((after.CutoffNotMet != nil && *after.CutoffNotMet) || (cutoff != 0 && *ns < cutoff)):
		reason = capital(item.App) + " would keep looking for an upgrade (quality or score cutoff not reached)"
	}
	show := func(p *int) string {
		if p == nil {
			return "None"
		}
		return fmt.Sprint(*p)
	}
	c.Logf(key, "Rating in %s: before %s, after %s", capital(item.App), show(bs), show(ns))
	if reason != "" {
		if err := a.Unmonitor(item.Arr()); err != nil {
			c.Warn(key, "NOT protected from automatic replacement (%s): %v", reason, err)
			return
		}
		c.Warn(key, "Protected from automatic replacement (%s): Sonarr no longer watches this episode", reason)
	}
}

// guardMovieScore protects a film WITHOUT touching its monitored state (you search all your films, monitored or not, and
// keep many un-monitored on purpose). Radarr replaces a file by a release it rates higher, so the tag of Audiograft is
// given enough points to put the new file above the best release found online for this film (as Radarr rated them),
// with a margin.
func (c *Ctx) guardMovieScore(key string, item Item, before *arr.FileScore, newArrPath string, after *arr.FileScore) {
	a := c.Arr(item.App)
	if after == nil {
		fs := a.FileScoreOf(item.Arr(), newArrPath)
		after = &fs
	}
	show := func(p *int) string {
		if p == nil {
			return "None"
		}
		return fmt.Sprint(*p)
	}
	var bs *int
	if before != nil {
		bs = before.Score
	}
	c.Logf(key, "Rating in Radarr: before %s, after %s", show(bs), show(after.Score))
	if after.Score == nil {
		c.Warn(key, "Could not read the new rating from Radarr: cannot check that it beats the best release found online")
		return
	}
	best, bestTitle, have := 0, "", false
	for _, r := range c.DB.ListReleases(key) {
		if !have || r.CFScore > best {
			best, bestTitle, have = r.CFScore, r.Title, true
		}
	}
	if !have || *after.Score > best {
		if have {
			c.Logf(key, "The new file (%d) is rated above the best release found online (%d): Radarr will not replace it", *after.Score, best)
		}
	} else if item.ProfileID != 0 && MarkManaged(c.Config()) && !pointed(c.Config(), newArrPath) {
		pts, err := c.EnsureMark(item.App, item.ProfileID, 0)
		if err == nil {
			need := pts + (best - *after.Score) + 100
			c.Logf(key, "The best release found online ('%s') is rated %d, the new file %d: the Audiograft tag goes from %+d to %+d points", short(bestTitle, 70), best, *after.Score, pts, need)
			if _, err = c.EnsureMark(item.App, item.ProfileID, need); err == nil {
				fs := a.FileScoreOf(item.Arr(), newArrPath)
				if fs.Score != nil {
					after = &fs
					c.Logf(key, "Rating in Radarr now: %d", *fs.Score)
				}
			}
		}
		if err != nil {
			c.Warn(key, "Could not raise the Audiograft tag: %v", err)
		}
	} else {
		c.Warn(key, "A release found online is rated %d, as high as the new file (%d), and the Audiograft tag is not managed: Radarr could replace it", best, *after.Score)
	}
	if after.Score != nil && have && *after.Score <= best {
		c.Warn(key, "Radarr could still replace this file by a release rated %d (the file is rated %d)", best, *after.Score)
	}
	if after.CutoffNotMet != nil && *after.CutoffNotMet {
		c.Warn(key, "The quality cutoff of the profile is not reached: Radarr may still replace this file by a release of a better quality, whatever the points")
	}
}

// Reject: you refused the proposal; forget the plan, delete its downloads, and never propose those versions again.
func (c *Ctx) Reject(key string) {
	it := c.DB.GetItem(key)
	if it != nil && it.Plan != "" {
		var plan StoredPlan
		if json.Unmarshal([]byte(it.Plan), &plan) == nil {
			c.rememberSources(key, &plan, "rejected", "rejected by user")
			var hs []Handle
			for _, d := range plan.Downloads {
				c.DB.AddAttempt(key, d.GUID, "", "rejected", "rejected by user")
				hs = append(hs, d.Handle)
			}
			c.Cleanup(hs)
			c.DB.AddChange(key, "failed", Change{Note: "You refused this proposal", Sources: plan.Sources})
		}
	}
	c.PurgeCache(key, nil)
	c.DB.UpdateItem(key, F{"status": "wanted", "plan": nil, "note": "Rejected - you can search again", "progress": 0})
	c.Log(key, "Plan rejected; those versions will not be proposed again")
}

func (c *Ctx) recordChange(key, outcome, note string) {
	c.remedyResult(key, outcome != "failed")
	c.DB.AddChange(key, outcome, Change{Note: short(note, 300)})
}

// rememberSources is the long-term memory of which release gave what (name, indexer, what it provided): never the file.
func (c *Ctx) rememberSources(key string, plan *StoredPlan, outcome, note string) {
	if plan == nil {
		return
	}
	it := c.DB.GetItem(key)
	title := ""
	if it != nil {
		title = it.Title
	}
	for _, s := range plan.Sources {
		c.DB.AddSource(key, title, s.Release, s.Indexer, s.Protocol, s.SizeGB, s.Gives, outcome, note)
	}
	if outcome == "applied" && len(plan.Sources) > 0 {
		var l []string
		for _, s := range plan.Sources {
			l = append(l, fmt.Sprintf("%s (%s): %s", short(s.Release, 60), or(s.Indexer, "?"), strings.Join(s.Gives, ", ")))
		}
		c.DB.AddHistory(key, "sources", short(strings.Join(l, " | "), 600))
	}
}

// RecoverInterruptedSwaps: if Audiograft was stopped between "the original becomes a backup" and "the new file takes its
// place", the library would be missing a film while its backup sits next to it. Put such originals back.
func (c *Ctx) RecoverInterruptedSwaps() int {
	cfg, back := c.Config(), c.finishSwaps()
	bdir := strings.TrimSpace(config.Str(cfg, "after.backup_dir"))
	for _, it := range c.DB.ListItems() {
		if it.Status == "running" {
			continue // a swap under way right now is not an interrupted one
		}
		target := LocalPath(cfg, it.Path, "arr")
		if exists(target) {
			// stopped after the new file was in place: the leftovers next to it each take the room of a whole film
			removeQuiet(beside(target, ".audiograft-old"))
			removeQuiet(beside(target, ".audiograft-tmp"))
			continue
		}
		folder, base := filepath.Dir(target), filepath.Base(target)
		stem := strings.TrimSuffix(base, filepath.Ext(base))
		cands := []string{beside(target, ".audiograft-bak"), beside(target, ".audiograft-old")}
		if bdir != "" {
			cands = append(cands, filepath.Join(bdir, it.Key+"-"+base))
		}
		size := int64(0) // of the original waiting to be put back
		for _, cand := range cands {
			if fi, err := os.Stat(cand); err == nil && size == 0 {
				size = fi.Size()
			}
		}
		ents, err := os.ReadDir(folder)
		if err != nil || size == 0 {
			continue
		}
		found := false
		for _, e := range ents {
			// only a film counts: subtitles, posters, .nfo files and trailers share the name and survive a missing film
			// (in the folder of a movie any film of that size is the movie, whatever its name: Radarr may have replaced it)
			same := strings.HasPrefix(e.Name(), stem) || it.App == "radarr" || (it.Season != nil && it.Episode != nil && episodeIn(e.Name(), *it.Season, *it.Episode))
			if same && isVideo(e.Name()) && !extraVideo.MatchString(e.Name()) {
				if fi, err := e.Info(); err == nil && fi.Size() > size/5 {
					found = true
				}
			}
		}
		if found {
			continue // the new file (maybe renamed .mkv) is there
		}
		for _, cand := range cands {
			if exists(cand) {
				if err := moveFile(cand, target); err != nil {
					c.Warn(it.Key, "Could not check for an interrupted swap: %v", err)
					break
				}
				c.DB.DelBackup(cand)
				c.Warn(it.Key, "The previous stop interrupted a file swap: the original file was put back")
				back++
				break
			}
		}
	}
	return back
}

// Housekeeping: hourly chores: delete backups older than the configured number of days, trim old rows.
func (c *Ctx) Housekeeping() {
	cfg := c.Config()
	days := config.Int(cfg, "after.backup_days")
	if days <= 0 {
		days = 7
	}
	for _, p := range c.DB.OldBackups(days) {
		if exists(p) && !c.filmOfBackup(cfg, p) {
			continue // it may be the only copy left
		}
		if exists(p) {
			if os.Remove(p) != nil {
				continue
			}
			c.Logf("", "Deleted old backup %s", filepath.Base(p))
		}
		c.DB.DelBackup(p)
	}
	c.finishSwaps()
	c.DB.Prune(14, 20000)
}

// discardPlan: after a refused or failed step nothing downloaded is kept: remove the plan's downloads and forget the
// plan. A plan that waits for your approval is left alone.
func (c *Ctx) discardPlan(key string) {
	it := c.DB.GetItem(key)
	if it == nil || it.Status == "awaiting_approval" || it.Plan == "" {
		return
	}
	var plan StoredPlan
	if json.Unmarshal([]byte(it.Plan), &plan) == nil {
		var hs []Handle
		for _, d := range plan.Downloads {
			hs = append(hs, d.Handle)
		}
		c.Cleanup(hs)
	}
	c.DB.UpdateItem(key, F{"plan": nil})
}

// HealMissing: a file gone from disk. If Radarr/Sonarr also lost it the item is removed; returns "removed", "missing".
func (c *Ctx) HealMissing(item Item) string {
	// the whole library folder is away (a disk not mounted yet): Radarr/Sonarr say "no file" too, and it proves nothing
	if p := LocalPath(c.Config(), item.Path, "arr"); !exists(filepath.Dir(filepath.Dir(p))) {
		return "missing"
	}
	has, err := c.Arr(item.App).HasFile(item.Arr())
	if err == nil && !has {
		c.DB.DeleteItem(item.Key)
		return "removed"
	}
	// Radarr/Sonarr may have renamed or replaced it since the last inventory
	if rec, err := c.Arr(item.App).FileRecordOf(item.Arr()); err == nil && rec.Exists && strings.ContainsAny(rec.Path, `/\\`) && rec.Path != item.Path && exists(LocalPath(c.Config(), rec.Path, "arr")) {
		c.Logf(item.Key, "The file has another name since the last inventory: %s", filepath.Base(rec.Path))
		c.DB.UpdateItem(item.Key, F{"path": rec.Path})
		return "moved"
	}
	return "missing"
}

// RunGuarded runs one step and turns every outcome into a readable status instead of crashing the worker. Whatever
// happens, downloads that are no longer needed are removed.
func (c *Ctx) RunGuarded(key string, fn func(string) error) {
	defer func() {
		if r := recover(); r != nil {
			if IsCancelled(r) {
				c.onCancelled(key)
				return
			}
			c.onFailure(key, fmt.Errorf("%v", r))
		}
	}()
	err := fn(key)
	c.clearCancel(key) // pressed too late, when everything was done: it must not stop the next work on this file
	if err == nil {
		return
	}
	switch e := err.(type) {
	case *Away:
		c.onAway(key, e)
	case *UpToDate:
		c.wentWell(key)
		c.DB.UpdateItem(key, F{"status": "up_to_date", "note": e.Msg, "step": "", "progress": 0, "checked": Now(), "available": nil, "fail_count": 0})
		c.Logf(key, "Nothing better found by the names (%s); nothing was downloaded", e.Msg)
		c.Tell(key, "nothing")
		c.recordChange(key, "nothing", e.Msg)
		c.discardPlan(key)
		c.nothingFound(key)
	case *Prepared:
		c.wentWell(key)
		c.DB.SetStage(key, "ready_at", Now())
		c.DB.UpdateItem(key, F{"status": "ready", "note": short(e.Msg, 200), "step": "Prepared: waiting for a download slot", "progress": 0})
		c.DB.AddHistory(key, "prepared", short(e.Msg, 200))
	case *Skip:
		c.wentWell(key)
		status := "no_source"
		verify := strings.Contains(e.Msg, "verification failed")
		fields := F{"note": e.Msg, "step": "", "progress": 0, "checked": Now()}
		if verify {
			// A failed verification is dealt with by itself: the sources that caused it are set aside, the downloads are
			// removed (so the next try starts from fresh files) and the file is built again with another combination.
			// After VerifyQuick tries it waits (6 h, then longer) and tries again, so nothing needs a click.
			tries := 1
			if it := c.DB.GetItem(key); it != nil {
				tries = it.FailCount + 1
			}
			cause := VerifyCause(e.Msg)
			fields["fail_count"] = tries
			c.DB.AddHistory(key, "verify_retry", fmt.Sprintf("try %d, cause: %s", tries, cause))
			if strings.Contains(e.Msg, "kept track") && tries < VerifyQuick {
				// a track of YOUR file came out different: building it again the same way (and downloading again) cannot
				// change that, so no quick tries: it waits, then tries again later
				tries = VerifyQuick
				fields["fail_count"] = tries
			}
			if tries < VerifyQuick {
				status = "wanted"
				fields["checked"] = 0 // due at once
				c.Logf(key, "Verification failed (%s): building the file again with another combination (try %d of %d)", cause, tries+1, VerifyQuick)
			} else {
				status = "failed"
				c.Logf(key, "Verification failed %d times (%s): waiting before trying again", tries, cause)
			}
		}
		// Radarr/Sonarr (or you) put another file in place meanwhile: nothing failed, the new one is simply looked at in turn
		moved := strings.Contains(e.Msg, "the file changed since the plan") || strings.Contains(e.Msg, "changed during the download") ||
			strings.Contains(e.Msg, "changed while the new one was being built") || e.Msg == restarted
		if moved {
			status, fields["checked"] = "wanted", 0
		}
		fields["status"] = status
		c.DB.UpdateItem(key, fields)
		c.DB.AddHistory(key, "checked_detail", short(e.Msg, 200))
		c.Warn(key, "%s", e.Msg)
		c.Tell(key, "stop", short(e.Msg, 120))
		kind := ""
		if fx := Classify(status, e.Msg); fx != nil {
			kind = fx.Kind
		}
		if moved {
			kind = "unsupported" // (not counted as a failure)
		}
		switch kind {
		case "nothing":
			c.recordChange(key, "nothing", e.Msg)
			c.nothingFound(key)
		case "unsupported":
		default:
			c.recordChange(key, "failed", e.Msg)
		}
		c.PurgeCache(key, nil)
		c.discardPlan(key)
		if verify && status == "wanted" && c.Worker != nil {
			c.Worker.Submit("prepare", key)
		}
	default:
		c.onFailure(key, err)
	}
}

func (c *Ctx) onFailure(key string, err error) {
	c.DB.UpdateItem(key, F{"status": "failed", "note": short(err.Error(), 300), "step": "", "progress": 0})
	c.DB.AddHistory(key, "failed", fmt.Sprintf("%T: %s", err, short(err.Error(), 160)))
	c.Err(key, "%v", err)
	c.errorForensics(key, err) // before the downloads are removed
	c.recordChange(key, "failed", err.Error())
	c.PurgeCache(key, nil)
	c.discardPlan(key)
}

func (c *Ctx) onCancelled(key string) {
	wasRestart := c.clearCancel(key)
	c.DB.UpdateItem(key, F{"status": "wanted", "note": "Cancelled by you", "step": "", "progress": 0, "checked": Now(), "fail_count": 0})
	if !wasRestart && c.Worker != nil && c.Worker.Paused() { // "Stop everything": the file comes back when the work resumes
		c.DB.UpdateItem(key, F{"checked": 0, "note": "Stopped: goes on when you resume"})
	}
	c.mu.Lock()
	skip := c.skipped[key]
	delete(c.skipped, key)
	c.mu.Unlock()
	if skip {
		c.DB.UpdateItem(key, F{"checked": Now(), "note": "Skipped by you"})
	}
	c.DB.AddHistory(key, "cancelled", "cancelled by you")
	c.Log(key, "Cancelled by you: downloads removed")
	c.Tell(key, "cancelled")
	c.PurgeCache(key, nil)
	c.discardPlan(key)
	if wasRestart { // "start again from zero"
		c.DB.ClearAttempts(key)
		c.DB.UnfailReleases(key)
		c.DB.UpdateItem(key, F{"checked": 0, "last_names": 0, "note": ""}) // due at once, whatever happens to the line below
		if c.Worker != nil {
			c.Worker.SubmitAgain("process", key)
		}
	}
}

// whyLines is the written explanation kept in the History for a modified file: where the video came from and at what
// bit rate, why each audio track was kept, added or removed, and which custom formats made the score move.
func (c *Ctx) whyLines(item Item, plan StoredPlan, before *media.Video, nw *media.Info, oldPath, newPath string, b, n *int) string {
	var l []string
	src := "your own file"
	if plan.Base.ID != "existing" {
		for _, s := range plan.Sources {
			for _, g := range s.Gives {
				if strings.HasPrefix(g, "video") {
					src = s.Release
				}
			}
		}
	}
	l = append(l, fmt.Sprintf("Video: %s -> %s, taken from %s", or(labVideo(before), "?"), or(labVideo(nw.Video), "?"), src))
	if before != nil && nw.Video != nil && before.Kbps > 0 && nw.Video.Kbps > 0 && absf(float64(nw.Video.Kbps-before.Kbps)) > float64(before.Kbps)/10 {
		l = append(l, fmt.Sprintf("The video bit rate changed from %.1f to %.1f Mbps: this is what changes the file size most", float64(before.Kbps)/1000, float64(nw.Video.Kbps)/1000))
	}
	for _, x := range plan.Explain {
		if !strings.HasPrefix(x, "Video: ") { // said by the first line
			l = append(l, x)
		}
	}
	var dec []string
	if it := c.DB.GetItem(item.Key); it != nil && it.Decision != "" {
		_ = json.Unmarshal([]byte(it.Decision), &dec)
	}
	for _, d := range dec[:min(6, len(dec))] {
		l = append(l, "Reasoning: "+d)
	}
	if b != nil && n != nil && *b != *n && c.Config() != nil {
		old := strings.TrimSuffix(filepath.Base(oldPath), filepath.Ext(oldPath))
		po, pn := c.Parse(item.App, old), c.Parse(item.App, strings.TrimSuffix(filepath.Base(newPath), filepath.Ext(newPath)))
		if po != nil && pn != nil {
			have := func(a []string) map[string]bool {
				m := map[string]bool{}
				for _, x := range a {
					m[x] = true
				}
				return m
			}
			ho, hn := have(po.Formats), have(pn.Formats)
			var lost, gained []string
			for _, x := range po.Formats {
				if !hn[x] {
					lost = append(lost, x)
				}
			}
			for _, x := range pn.Formats {
				if !ho[x] {
					gained = append(gained, x)
				}
			}
			if len(lost)+len(gained) > 0 {
				fs := map[string]int{}
				if sum, err := c.ProfileSummary(item.App, item.ProfileID); err == nil && sum != nil {
					fs, _ = c.Arr(item.App).ProfileFormatScores(item.ProfileID)
				}
				withPts := func(a []string) string {
					var o []string
					for _, x := range a {
						o = append(o, fmt.Sprintf("%s (%+d)", x, fs[x]))
					}
					return or(strings.Join(o, ", "), "none")
				}
				l = append(l, fmt.Sprintf("Score %d -> %d (%+d). Lost: %s. Gained: %s. Radarr/Sonarr reads these from the file NAME (release group, audio and video tags): a format that depends on the original release group cannot be kept by a file made from several releases.", *b, *n, *n-*b, withPts(lost), withPts(gained)))
			}
		}
	}
	return short(strings.Join(l, "\n"), 2500)
}

var finalizing atomic.Int32

// restarted: the note of a film whose downloads were already removed when the program stopped.
const restarted = "the program stopped during the video check, when the downloads were already removed: this file is built again"

// FinalizeRunning tells whether a file is being swapped right now (an update must wait for it).
func (c *Ctx) FinalizeRunning() bool { return finalizing.Load() > 0 }

// remuxRef compares the new file with the biggest Remux seen for this title: its size, and the bit rate of its video
// (the limit of the settings is a share of that). nil when no Remux was seen.
func (c *Ctx) remuxRef(item Item, v *media.Video, duration float64) *RemuxRef {
	if v == nil {
		return nil
	}
	ref := &RemuxRef{Size: c.DB.BiggestRemux(item.Key, v.Res), Res: v.Res}
	if ci, ok := c.RemuxCaps(item.Key, &planner.Source{Duration: duration}, c.EffectivePrefs(item), c.Config())[v.Res]; ok && ci.Ref > 0 {
		ref.Kbps, ref.Limit = pyRound(ci.Ref, 0), c.remuxLimit()
		if v.Kbps > 0 {
			ref.Share = pyRound(float64(v.Kbps)/ci.Ref*100, 0)
		}
	}
	if ref.Size == 0 && ref.Kbps == 0 {
		return nil
	}
	return ref
}

func (c *Ctx) remuxLimit() float64 {
	if v, ok := config.At(c.Config(), "preferences.video.remux_cap.percent").(float64); ok {
		return v
	}
	return 50
}

var reGroup = regexp.MustCompile(`-([A-Za-z0-9]{2,15})$`)

func splitGroup(name string) (stem, group string) {
	if m := reGroup.FindStringSubmatchIndex(name); m != nil {
		return name[:m[0]], name[m[2]:m[3]]
	}
	return name, ""
}

// bestName chooses, among honest file names for the new content, the one Radarr/Sonarr rate highest. Radarr/Sonarr read the
// score from the NAME (release group, audio and video tags), so the same file can be worth very different scores. Only
// true tags are used: the groups of the releases the file really comes from and the audio tracks it really holds.
// It returns the name (without extension), its score, and a sentence for the History.
func (c *Ctx) bestName(item Item, t0, oldBase string, tracks []media.AudioTrack, plan StoredPlan) (string, *int, string) {
	if c.Config() == nil || config.At(c.Config(), "after.optimize_file_name") == false {
		return t0, nil, ""
	}
	t0 = withoutMark(c.Config(), t0) // the number of the former version no longer holds
	stem, grp := splitGroup(t0)
	_, oldGrp := splitGroup(oldBase)
	groups := []string{}
	add := func(g string) {
		for _, x := range groups {
			if strings.EqualFold(x, g) {
				return
			}
		}
		if g != "" {
			groups = append(groups, g)
		}
	}
	add(grp)
	add(oldGrp)
	for _, s := range plan.Sources {
		_, g := splitGroup(s.Release)
		add(g)
	}
	var tt []titles.Track
	for _, t := range tracks {
		tt = append(tt, titles.Track{Cls: t.Cls, Channels: t.Channels, Bitrate: t.Bitrate})
	}
	allAudio := strings.Join(titles.AudioWords(tt, ".", 3), ".")
	stems := []string{stem}
	if allAudio != "" && !strings.Contains(stem, allAudio) {
		stems = append(stems, stem+"."+allAudio)
	}
	// the mark of a file made by Audiograft: a custom format you create in Radarr/Sonarr can match it (release title
	// 'AudioGraft') and give it the points that the merged audio is worth. Tried first, so it wins a tie.
	if tag := or(config.Str(c.Config(), "after.name_tag"), "AudioGraft"); tag != "off" {
		var marked []string
		for _, st := range stems {
			if !strings.Contains(st, tag) {
				marked = append(marked, st+"."+tag)
			}
		}
		stems = append(marked, stems...)
	}
	type cand struct {
		name  string
		score int
	}
	var best *cand
	var first *cand
	tried := 0
	for _, st := range stems {
		for _, g := range groups {
			if tried >= 16 {
				break
			}
			name := st
			if g != "" {
				name += "-" + g
			}
			tried++
			var sc *int
			if ms := c.markedScore(item, name); ms != nil {
				sc = ms
			} else if p := c.Parse(item.App, name); p != nil {
				sc = p.Score
			}
			if sc == nil {
				continue
			}
			cd := &cand{name, *sc}
			if first == nil {
				first = cd
			}
			if best == nil || cd.score > best.score {
				best = cd
			}
		}
	}
	if best == nil {
		return t0, nil, ""
	}
	sc := best.score
	msg := fmt.Sprintf("File name chosen for the best %s score: %d (the planned name would give %d; %d honest names tried: release group and audio tags that the file really has)",
		map[string]string{"radarr": "Radarr", "sonarr": "Sonarr"}[item.App], best.score, first.score, tried)
	return best.name, &sc, msg
}

func or2(s string) string {
	if s == "" {
		return ""
	}
	return "\n" + s
}

// tdarrRequeue makes Tdarr treat a modified file as a NEW file: its old records (under the old and the new name) are
// removed from Tdarr's database, then the file is scanned again, so it goes through the whole queue once more.
func (c *Ctx) tdarrRequeue(key string, cfg config.Map, lib, oldPath, newPath string) {
	base := strings.TrimRight(config.Str(cfg, "tdarr.url"), "/")
	cl := &http.Client{Timeout: 30 * time.Second}
	post := func(path string, v any) error {
		b, _ := json.Marshal(v)
		resp, err := cl.Post(base+path, "application/json", bytes.NewReader(b))
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 300 {
			return fmt.Errorf("Tdarr answered HTTP %d", resp.StatusCode)
		}
		return nil
	}
	paths := []string{newPath}
	if oldPath != "" && oldPath != newPath {
		paths = append(paths, oldPath)
	}
	for _, p := range paths {
		if err := post("/api/v2/cruddb", map[string]any{"data": map[string]any{"collection": "FileJSONDB", "mode": "removeOne", "docID": p}}); err != nil {
			c.Warn(key, "Could not clear Tdarr's record of %s: %v", filepath.Base(p), err)
		}
	}
	err := post("/api/v2/scan-files", map[string]any{"data": map[string]any{"scanConfig": map[string]any{
		"dbID": lib, "arrayOrPath": []string{filepath.Dir(newPath)}, "mode": "scanFindNew"}}})
	if err != nil {
		c.Warn(key, "Could not notify Tdarr: %v", err)
		return
	}
	c.Log(key, "Tdarr: the file is queued again, as a new file")
}

// samePictures decodes a few short stretches of both files and compares the pictures.
func (c *Ctx) samePictures(key, a, b string, dur float64, strict bool) (bool, string) {
	detail := ""
	if na, e1 := media.PacketCount(a); e1 == nil {
		if nb, e2 := media.PacketCount(b); e2 == nil {
			detail = fmt.Sprintf("%d packets before, %d after", na, nb)
			if na != nb && strict { // a Matroska file keeps its packets: another count means something was lost or added
				return false, detail
			}
		}
	}
	if dur < 120 {
		dur = 120
	}
	c.Step(key, "Comparing the pictures at several places", c.partsMean(key))
	for i, f := range []float64{0.05, 0.25, 0.5, 0.75, 0.93} {
		t := f * dur
		x, e1 := media.PictureFrames(a, t, 12)
		y, e2 := media.PictureFrames(b, t, 12)
		if e1 != nil || e2 != nil || !media.SamePictureRun(x, y, 4) {
			return false, fmt.Sprintf("%s; the pictures differ at %d %% of the film", detail, int(f*100))
		}
		c.part(key, "Comparing the pictures at several places", 0, 80+float64(i+1)*4, "Verifying")
	}
	return true, detail + "; 5 places compared"
}

// readsAsCore tells that a DTS-HD / DTS:X track may be reported as plain "dts" after muxing: ffprobe often sees only the
// core in the first packets of a new Matroska file. The bit-for-bit check of the added audio, done right after, is the
// real proof that nothing was lost, so this difference alone is not a failure.
func readsAsCore(want, got string) bool {
	return got == "dts" && (want == "dtshd_ma" || want == "dtshd_hra" || want == "dts_x")
}

// buildBook adds up what the assemblies under way will write.
type buildBook struct {
	mu sync.Mutex
	m  map[string]float64
}

// start writes one down and returns the sum of the others (half of it: on average they are half done).
func (b *buildBook) start(key string, bytes float64) (others float64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for k, v := range b.m {
		if k != key {
			others += v / 2
		}
	}
	if b.m == nil {
		b.m = map[string]float64{}
	}
	b.m[key] = bytes
	return others
}

func (b *buildBook) end(key string) { b.mu.Lock(); delete(b.m, key); b.mu.Unlock() }
