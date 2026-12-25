//go:build cgo

package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
)

// Row is one line of a report: what was checked, whether it is fine, and a sentence saying why.
type Row struct {
	What    string `json:"what"`
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

func folderFiles(root string) (n int, total int64, videos []string) {
	if st, err := os.Stat(root); err == nil && !st.IsDir() {
		if isVideo(root) {
			videos = []string{filepath.Base(root)}
		}
		return 1, st.Size(), videos
	}
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		n++
		total += info.Size()
		if isVideo(p) && !strings.Contains(strings.ToLower(info.Name()), "sample") {
			videos = append(videos, info.Name())
		}
		return nil
	})
	return
}

// WriteTest creates then deletes a tiny file: proves the folder is visible AND writable from here.
func WriteTest(label, folder string) Row {
	if folder == "" {
		return Row{label, false, "no folder set"}
	}
	if st, err := os.Stat(folder); err != nil || !st.IsDir() {
		return Row{label, false, fmt.Sprintf("Audiograft cannot see '%s' (mount it in the container, or fix the folder translation)", folder)}
	}
	p := filepath.Join(folder, fmt.Sprintf(".audiograft-test-%d", time.Now().UnixNano()%1e8))
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		return Row{label, false, fmt.Sprintf("'%s' is visible but not writable/deletable: %v", folder, err)}
	}
	if err := os.Remove(p); err != nil {
		return Row{label, false, fmt.Sprintf("'%s' is visible but not writable/deletable: %v", folder, err)}
	}
	return Row{label, true, fmt.Sprintf("'%s': visible, can create and delete files", folder)}
}

// Audit looks at every download Audiograft knows about and at the folders it works in, and says in plain words what is
// wrong and why. Nothing is changed (the cleanup is only simulated).
func (c *Ctx) Audit() []Row {
	cfg := c.Config()
	var out []Row
	maps, _ := config.At(cfg, "path_maps.download").([]any)
	if config.Bool(cfg, "sabnzbd.enabled") && config.Str(cfg, "sabnzbd.url") != "" && config.Str(cfg, "sabnzbd.api_key") != "" {
		cli := clients.NewSAB(config.Str(cfg, "sabnzbd.url"), config.Str(cfg, "sabnzbd.api_key"))
		inc, comp, err := cli.Folders()
		if err != nil {
			out = append(out, Row{"SABnzbd folders", false, err.Error()})
		} else {
			out = append(out, Row{"SABnzbd folders", true, fmt.Sprintf("incomplete: %s · finished: %s", inc, comp)})
			if comp != "" {
				loc := config.MapPath(comp, maps)
				out = append(out, WriteTest("Finished-downloads folder as Audiograft sees it", loc))
				if st, e := os.Stat(comp); loc == comp && (e != nil || !st.IsDir()) {
					out = append(out, Row{"Folder translation", false, fmt.Sprintf("SABnzbd says '%s' and Audiograft has no translation for it: add one in Settings > Folders and access", comp)})
				}
			}
		}
		jobs, err := cli.Jobs(config.Str(cfg, "sabnzbd.category"))
		if err != nil {
			out = append(out, Row{"SABnzbd jobs", false, err.Error()})
		}
		_, busy := c.needed()
		rows := map[string]Dl{}
		for _, r := range c.DB.DlRows() {
			rows[r.Client+"|"+r.ID] = r
		}
		done := func(j clients.Job) float64 {
			if j.Done == nil {
				return 0
			}
			return *j.Done
		}
		sort.SliceStable(jobs, func(a, b int) bool { return done(jobs[a]) > done(jobs[b]) })
		for _, j := range jobs[:min(12, len(jobs))] {
			name := j.Name
			if name == "" {
				name = j.ID
			}
			if len(name) > 60 {
				name = name[:60]
			}
			r, known := rows["sab|"+j.ID]
			tag := " · not in Audiograft's list (cleanup cannot know it)"
			if known {
				tag = ""
				if busy[r.ItemKey] && !r.IsReleased {
					tag = " · asked for by a file still being worked on"
				} else if r.IsReleased {
					tag = " · already released (cleanup may remove it)"
				}
			}
			what := "Download: " + name
			switch {
			case j.Where == "queue":
				out = append(out, Row{what, true, "still in SABnzbd's queue" + tag})
			case j.Path == nil || *j.Path == "":
				out = append(out, Row{what, false, "finished, but SABnzbd gives no folder" + tag})
			default:
				loc := config.MapPath(*j.Path, maps)
				if _, err := os.Stat(loc); err != nil {
					out = append(out, Row{what, false, fmt.Sprintf("folder GONE or not visible: SABnzbd '%s' -> Audiograft '%s'%s", *j.Path, loc, tag)})
					continue
				}
				n, tot, vids := folderFiles(loc)
				gb := float64(tot) / 1e9
				switch {
				case len(vids) == 0:
					out = append(out, Row{what, false, fmt.Sprintf("folder exists but has NO video file (%d files, %.1f GB)%s", n, gb, tag)})
				case known && r.SizeGB > 0 && gb < r.SizeGB*0.7:
					out = append(out, Row{what, false, fmt.Sprintf("video present but smaller than expected (%.1f GB of ~%.1f GB)%s", gb, r.SizeGB, tag)})
				default:
					out = append(out, Row{what, true, fmt.Sprintf("%d video file(s), %.1f GB%s", len(vids), gb, tag)})
				}
			}
		}
	} else if config.Bool(cfg, "sabnzbd.enabled") {
		out = append(out, Row{"SABnzbd", false, "enabled but address or API key missing"})
	}
	for _, s := range []struct {
		label string
		aggr  bool
	}{{"Cleanup simulation (normal)", false}, {"Cleanup simulation (disk full: aggressive)", true}} {
		would := c.Sweep(false, s.aggr, true)
		if len(would) == 0 {
			out = append(out, Row{s.label, true, "would remove nothing"})
		} else {
			out = append(out, Row{s.label, false, "WOULD remove: " + strings.Join(would[:min(5, len(would))], "; ")})
		}
	}
	if w := strings.TrimSpace(config.Str(cfg, "after.work_dir")); w != "" {
		out = append(out, WriteTest("Work folder", w))
	}
	n := 0
	for _, r := range c.DB.q("SELECT ts, detail FROM history WHERE event='download_removed' ORDER BY ts DESC LIMIT 8") {
		out = append(out, Row{"Removed " + time.Unix(int64(r.Float(0)), 0).Format("15:04"), true, r.Str(1)})
		n++
	}
	if n == 0 {
		out = append(out, Row{"Removed downloads (journal)", true, "nothing removed since this version was installed"})
	}
	return out
}
