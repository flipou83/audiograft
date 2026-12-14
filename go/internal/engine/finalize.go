//go:build cgo

package engine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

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

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func removeQuiet(p string) {
	if p != "" && exists(p) {
		_ = os.Remove(p)
	}
}

func moveFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	if err := copyFile(src, dst); err != nil {
		return err
	}
	return os.Remove(src)
}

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
	}
	return out.Close()
}

func (c *Ctx) arrView(item Item) arr.FileScore {
	return c.Arr(item.App).FileScoreOf(item.Arr(), "")
}

func dbJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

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
	return strings.Join(p, " ")
}

func intPtr(i int64) *int64 { return &i }

// Finalize builds the new file from the approved plan, checks it, swaps it in, tells Radarr/Sonarr, and deletes the
// downloads. Nothing touches the original until the new file is assembled AND verified; the original is kept as a
// backup during the swap and put back if Radarr/Sonarr rate the new file lower.
func (c *Ctx) Finalize(key string) (err error) {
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
	if st.Size() != plan.TargetSize || absf(float64(st.ModTime().UnixNano())/1e9-plan.TargetMTime) > 1 {
		return skipf("the file changed since the plan was made - search again")
	}
	c.DB.UpdateItem(key, F{"status": "running", "progress": 0})
	before := c.arrView(item)
	requireNotLower := config.At(cfg, "after.require_score_not_lower") != false
	if requireNotLower && FrankensteinScoring(cfg) && plan.NewTitle != "" && before.Score != nil {
		if p := c.Parse(item.App, plan.NewTitle); p != nil && p.Score != nil && *p.Score < *before.Score {
			return skipf("the new file would be rated %d by %s, lower than the current %d: nothing was changed", *p.Score, capital(item.App), *before.Score)
		}
	}
	localTmp := target + ".audiograft-tmp"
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
	basePath := plan.Base.Path
	var finalPath string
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
		if freeBytes(filepath.Dir(target)) < need {
			return skipf("not enough free disk space next to the file")
		}
		if work != "" && freeBytes(work) < need {
			return skipf("not enough free disk space in the work folder %s", work)
		}
		c.Step(key, "Assembling the new file", 0)
		spec := mux.Spec{Out: tmp, Base: basePath}
		baseInfo, e := media.Probe(basePath, media.Options{})
		if e != nil {
			return e
		}
		var donorIDs [][]int
		for _, d := range plan.Donors {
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
				name = append(name, t.Name)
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
		for _, t := range baseInfo.Audio {
			if strings.TrimSpace(t.Title) == "" {
				spec.BaseNames[t.Ordinal] = t.Label()
			}
		}
		cmd, e := mux.BuildCommand(spec)
		if e != nil {
			return e
		}
		_, warns, e := mux.Run(cmd, func(p int) { c.Step(key, "Assembling the new file", float64(p)) })
		if e != nil {
			return e
		}
		for _, w := range warns {
			c.Warn(key, "mkvmerge: %s", w)
		}
		if e := c.verify(key, plan, basePath, tmp, cfg); e != nil {
			return e
		}
		c.Step(key, "Replacing the file", 100)
		newTarget := ""
		if config.At(cfg, "after.rename_to_match") != false && plan.NewTitle != "" {
			cand := filepath.Join(filepath.Dir(target), plan.NewTitle+".mkv")
			if filepath.Base(cand) != filepath.Base(target) && !exists(cand) && len(filepath.Base(cand)) <= 240 {
				newTarget = cand
			}
		}
		if newTarget == "" && !strings.HasSuffix(strings.ToLower(target), ".mkv") { // .mp4/.avi/... become .mkv
			cand := strings.TrimSuffix(target, filepath.Ext(target)) + ".mkv"
			if !exists(cand) {
				newTarget = cand
				c.Logf(key, "The file is %s: the improved version is saved as .mkv", filepath.Ext(target))
			}
		}
		finalPath, e = c.replace(key, target, tmp, cfg, newTarget, requireNotLower)
		if e != nil {
			return e
		}
		if finalPath != target {
			c.Logf(key, "New file name: %s", filepath.Base(finalPath))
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
		sep := "/"
		if strings.Contains(arrPath, "\\") && !strings.Contains(arrPath, "/") {
			sep = "\\"
		}
		arrPath = arrPath[:strings.LastIndex(arrPath, sep)+1] + filepath.Base(finalPath)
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
		c.revertSwap(key, item, finalPath, target, backup)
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
	nw, e := media.Probe(finalPath, media.DefaultOptions)
	if e != nil {
		return e
	}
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
		Note: short(strings.Join(plan.Explain[:min(3, len(plan.Explain))], "; "), 300), Sources: plan.Sources}
	if fi, e := os.Stat(finalPath); e == nil {
		ch.SizeAfter = intPtr(fi.Size())
	}
	for _, t := range bc.Audio {
		ch.AudioBefore = append(ch.AudioBefore, labTrack(t))
	}
	for _, t := range nw.Audio {
		ch.AudioAfter = append(ch.AudioAfter, labTrack(t))
	}
	for _, d := range plan.Donors {
		for _, t := range d.Tracks {
			ch.Added = append(ch.Added, t.Name)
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
	expl := strings.Join(plan.Explain[:min(3, len(plan.Explain))], "; ")
	hist := expl
	if b != nil && n != nil {
		hist += fmt.Sprintf(" | score %d -> %d", *b, *n)
	}
	c.DB.AddHistory(key, "modified", hist)
	now := Now()
	c.DB.UpdateItem(key, F{"last_modified": now, "checked": now, "last_detail": now, "available": nil, "fail_count": 0})
	fi, _ := os.Stat(finalPath)
	c.DB.UpdateItem(key, F{"status": "done", "step": "Done", "progress": 100, "size": fi.Size(),
		"mtime": float64(fi.ModTime().UnixNano()) / 1e9, "current": string(nw.Summary()), "plan": nil, "path": arrPath,
		"note": "Updated: " + expl})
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

// verify checks the assembled file BEFORE it replaces anything. Any problem aborts: the original file is untouched.
func (c *Ctx) verify(key string, plan StoredPlan, basePath, tmp string, cfg config.Map) error {
	c.Step(key, "Verifying the result", 0)
	base, err := media.Probe(basePath, media.DefaultOptions)
	if err != nil {
		return err
	}
	nw, err := media.Probe(tmp, media.DefaultOptions)
	if err != nil {
		return err
	}
	var problems []string
	if !media.SameVideo(base.Video, nw.Video) {
		problems = append(problems, "video properties changed (Dolby Vision / HDR10+ / format)")
	}
	if base.NSub != nw.NSub || base.NAttach != nw.NAttach || base.NChapters != nw.NChapters {
		problems = append(problems, "subtitles/chapters/attachments differ")
	}
	keep := plan.Keep
	nAdded := 0
	for _, d := range plan.Donors {
		nAdded += len(d.Tracks)
	}
	if len(nw.Audio) != len(keep)+nAdded {
		problems = append(problems, fmt.Sprintf("expected %d audio tracks, found %d", len(keep)+nAdded, len(nw.Audio)))
	} else {
		for i, o := range keep {
			if o < len(base.Audio) && (nw.Audio[i].Cls != base.Audio[o].Cls || nw.Audio[i].Lang != base.Audio[o].Lang) {
				problems = append(problems, fmt.Sprintf("kept track %d changed", o))
			}
		}
		j := len(keep)
		for _, d := range plan.Donors {
			for _, t := range d.Tracks {
				if nw.Audio[j].Cls != t.Cls {
					problems = append(problems, fmt.Sprintf("added track '%s' became %s (Atmos/DTS:X lost?)", t.Name, nw.Audio[j].Cls))
				}
				j++
			}
		}
	}
	if config.Bool(cfg, "checks.verify_video_hash") && len(problems) == 0 {
		c.Step(key, "Verifying the video is bit-for-bit identical", 20)
		a, e1 := media.StreamMD5(basePath, "v", 0, 0)
		b, e2 := media.StreamMD5(tmp, "v", 0, 0)
		if e1 != nil || e2 != nil || a != b {
			problems = append(problems, "video data is not identical")
		}
	}
	if len(problems) == 0 {
		c.Step(key, "Verifying the added audio is bit-for-bit identical", 60)
		j := len(keep)
		for _, d := range plan.Donors {
			mkvDonor := strings.HasSuffix(strings.ToLower(d.Path), ".mkv")
			for _, t := range d.Tracks {
				a, e1 := media.StreamMD5(d.Path, "a", t.Ordinal, 0)
				b, e2 := media.StreamMD5(tmp, "a", j, 0)
				if e1 != nil || e2 != nil || a != b {
					msg := fmt.Sprintf("added audio '%s' is not identical to the source", t.Name)
					if mkvDonor {
						problems = append(problems, msg)
					} else {
						c.Warn(key, "%s (different container, usually harmless)", msg)
					}
				}
				j++
			}
		}
	}
	if len(problems) == 0 {
		c.Step(key, "Verifying sound alignment in the new file", 85)
		j := len(keep)
		for _, d := range plan.Donors {
			baseRef := -1
			for i, o := range keep {
				if o == d.Ref[0] {
					baseRef = i
				}
			}
			for range d.Tracks {
				if baseRef >= 0 {
					ok, msg := c.syncer().CheckAligned(tmp, baseRef, j, nw.Duration, config.Float(cfg, "checks.sync_tolerance_ms"),
						config.Float(cfg, "checks.sync_every_min")*60)
					if !ok {
						problems = append(problems, msg)
					}
				}
				j++
			}
		}
	}
	if len(problems) > 0 {
		for _, p := range problems {
			c.Err(key, "VERIFICATION FAILED: %s", p)
		}
		return skipf("verification failed - your original file was NOT touched")
	}
	c.Log(key, "Verified: video identical, audio identical, sound aligned, Dolby Vision/HDR10+/Atmos flags preserved")
	return nil
}

func sameDev(a, b string) bool {
	var x, y syscall.Stat_t
	if syscall.Stat(a, &x) != nil || syscall.Stat(b, &y) != nil {
		return true
	}
	return x.Dev == y.Dev
}

// replace swaps in the new file (the old one becomes a backup). With newTarget the new file gets a different name.
func (c *Ctx) replace(key, target, tmp string, cfg config.Map, newTarget string, forceBackup bool) (string, error) {
	final := target
	if newTarget != "" {
		final = newTarget
	}
	if fi, err := os.Stat(target); err == nil {
		_ = os.Chmod(tmp, fi.Mode())
		if sys, ok := fi.Sys().(*syscall.Stat_t); ok {
			_ = os.Chown(tmp, int(sys.Uid), int(sys.Gid))
		}
	}
	if !sameDev(filepath.Dir(tmp), filepath.Dir(final)) {
		// assembled in a work folder on another disk: copy it next to the target first, then swap with an instant rename
		local := final + ".audiograft-tmp"
		if err := copyFile(tmp, local); err != nil {
			removeQuiet(local)
			return "", err
		}
		_ = os.Remove(tmp)
		tmp = local
	}
	keepBackup := config.Bool(cfg, "after.keep_backup")
	backup := ""
	if keepBackup || forceBackup {
		if bd := config.Str(cfg, "after.backup_dir"); keepBackup && bd != "" {
			_ = os.MkdirAll(bd, 0o755)
			backup = filepath.Join(bd, key+"-"+filepath.Base(target))
		} else {
			backup = target + ".audiograft-bak"
		}
		if err := moveFile(target, backup); err != nil {
			return "", err
		}
		c.DB.AddBackup(backup)
	} else if err := os.Rename(target, target+".audiograft-old"); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, final); err != nil {
		if backup != "" {
			_ = moveFile(backup, target)
		} else {
			_ = os.Rename(target+".audiograft-old", target)
		}
		return "", err
	}
	if backup == "" {
		_ = os.Remove(target + ".audiograft-old")
	} else {
		c.mu.Lock()
		c.backups[key] = backup
		c.mu.Unlock()
	}
	return final, nil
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
			if r := recover(); r != nil && IsCancelled(r) {
				panic(r)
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
		body, _ := json.Marshal(map[string]any{"data": map[string]any{"scanConfig": map[string]any{
			"dbID": lib, "arrayOrPath": []string{filepath.Dir(item.Path)}, "mode": "scanFindNew"}}})
		cl := &http.Client{Timeout: 30 * time.Second}
		resp, err := cl.Post(strings.TrimRight(config.Str(cfg, "tdarr.url"), "/")+"/api/v2/scan-files", "application/json", bytes.NewReader(body))
		if err != nil {
			c.Warn(key, "Could not notify Tdarr: %v", err)
		} else {
			resp.Body.Close()
			c.Log(key, "Asked Tdarr to scan the folder")
		}
	}
	return after
}

// revertSwap puts the original file back (Radarr/Sonarr rated the new one lower) and tells them.
func (c *Ctx) revertSwap(key string, item Item, finalPath, target, backup string) {
	err := func() error {
		removeQuiet(finalPath)
		if err := moveFile(backup, target); err != nil {
			return err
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
	}
	c.DB.UpdateItem(key, F{"path": item.Path})
}

// protectAfterSwap: Radarr/Sonarr re-rate the file after a rescan. If the new file would be rated worse than the old
// one (or below your profile's minimum), they could search for an "upgrade" and replace it. We stop that by
// un-monitoring the item and tagging it "audiograft". Modes: auto, always, never.
func (c *Ctx) protectAfterSwap(key string, item Item, cfg config.Map, before *arr.FileScore, newArrPath string, after *arr.FileScore) {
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
		_ = a.Protect(item.Arr(), "audiograft")
		c.Warn(key, "Protected from automatic replacement (%s): item un-monitored and tagged 'audiograft'", reason)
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
	cfg, back := c.Config(), 0
	bdir := strings.TrimSpace(config.Str(cfg, "after.backup_dir"))
	for _, it := range c.DB.ListItems() {
		target := LocalPath(cfg, it.Path, "arr")
		if exists(target) {
			continue
		}
		folder, base := filepath.Dir(target), filepath.Base(target)
		stem := strings.TrimSuffix(base, filepath.Ext(base))
		if ents, err := os.ReadDir(folder); err == nil {
			found := false
			for _, e := range ents {
				if strings.HasPrefix(e.Name(), stem) && !strings.Contains(e.Name(), ".audiograft-") {
					found = true
				}
			}
			if found {
				continue // the new file (maybe renamed .mkv) is there
			}
		} else {
			continue
		}
		cands := []string{target + ".audiograft-bak", target + ".audiograft-old"}
		if bdir != "" {
			cands = append(cands, filepath.Join(bdir, it.Key+"-"+base))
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
	for _, p := range c.DB.OldBackups(config.Int(cfg, "after.backup_days")) {
		if exists(p) {
			if os.Remove(p) != nil {
				continue
			}
			c.Logf("", "Deleted old backup %s", filepath.Base(p))
		}
		c.DB.DelBackup(p)
	}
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
	has, err := c.Arr(item.App).HasFile(item.Arr())
	if err == nil && !has {
		c.DB.DeleteItem(item.Key)
		return "removed"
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
	if err == nil {
		return
	}
	switch e := err.(type) {
	case *UpToDate:
		c.DB.UpdateItem(key, F{"status": "up_to_date", "note": e.Msg, "step": "", "progress": 0, "checked": Now(), "available": nil, "fail_count": 0})
		c.Logf(key, "Nothing better found by the names (%s); nothing was downloaded", e.Msg)
		c.Tell(key, "nothing")
		c.recordChange(key, "nothing", e.Msg)
		c.discardPlan(key)
	case *Skip:
		status := "no_source"
		if strings.Contains(e.Msg, "verification failed") {
			status = "wanted"
		}
		c.DB.UpdateItem(key, F{"status": status, "note": e.Msg, "step": "", "progress": 0, "checked": Now()})
		c.DB.AddHistory(key, "checked_detail", short(e.Msg, 200))
		c.Warn(key, "%s", e.Msg)
		c.Tell(key, "stop", short(e.Msg, 120))
		kind := ""
		if fx := Classify(status, e.Msg); fx != nil {
			kind = fx.Kind
		}
		switch kind {
		case "nothing":
			c.recordChange(key, "nothing", e.Msg)
		case "unsupported":
		default:
			c.recordChange(key, "failed", e.Msg)
		}
		c.PurgeCache(key, nil)
		c.discardPlan(key)
	default:
		c.onFailure(key, err)
	}
}

func (c *Ctx) onFailure(key string, err error) {
	c.DB.UpdateItem(key, F{"status": "failed", "note": short(err.Error(), 300), "step": "", "progress": 0})
	c.DB.AddHistory(key, "failed", fmt.Sprintf("%T: %s", err, short(err.Error(), 160)))
	c.Err(key, "%v", err)
	c.recordChange(key, "failed", err.Error())
	c.PurgeCache(key, nil)
	c.discardPlan(key)
}

func (c *Ctx) onCancelled(key string) {
	wasRestart := c.clearCancel(key)
	c.DB.UpdateItem(key, F{"status": "wanted", "note": "Cancelled by you", "step": "", "progress": 0, "checked": Now(), "fail_count": 0})
	c.DB.AddHistory(key, "cancelled", "cancelled by you")
	c.Log(key, "Cancelled by you: downloads removed")
	c.Tell(key, "cancelled")
	c.PurgeCache(key, nil)
	c.discardPlan(key)
	if wasRestart { // "start again from zero"
		c.DB.ClearAttempts(key)
		c.DB.UnfailReleases(key)
		if c.Worker != nil {
			c.Worker.Submit("process", key)
		}
	}
}
