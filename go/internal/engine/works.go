//go:build cgo

package engine

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// What each computer is doing, and how much of its processor and of its chip it gives to that: the top of the page.

// WorkNow is one piece of work under way.
type WorkNow struct {
	Chip  bool    `json:"chip,omitempty"` // on the graphics chip
	ID    string  `json:"id"`             // the step: those of the bar (rail.go), or the name of the work
	Title string  `json:"title"`
	Pct   float64 `json:"pct"`
	Pause bool    `json:"pause,omitempty"` // somebody is watching
	Care  bool    `json:"care,omitempty"`  // a film of the library
}

// readOurs adds up the processor time of this program and of everything it has started, in the unit of /proc/stat.
// The time of a program that is over goes to the one that had started it: nothing is lost between two looks.
func readOurs(s *rawSample) {
	type proc struct {
		up   int
		time float64
	}
	all := map[int]proc{}
	l, _ := filepath.Glob("/proc/[0-9]*/stat")
	for _, p := range l {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		t := string(b)
		f := strings.Fields(t[strings.LastIndexByte(t, ')')+1:]) // (the name may hold spaces)
		if len(f) < 15 {
			continue
		}
		id, _ := strconv.Atoi(filepath.Base(filepath.Dir(p)))
		x := proc{}
		x.up, _ = strconv.Atoi(f[1])
		for _, v := range f[11:15] { // utime stime cutime cstime
			n, _ := strconv.ParseFloat(v, 64)
			x.time += n
		}
		all[id] = x
	}
	me := os.Getpid()
	for id, x := range all {
		for at, n := id, 0; at > 0 && n < 40; at, n = all[at].up, n+1 {
			if at == me {
				s.ours += x.time
				break
			}
		}
	}
}

// oursOf is the part of the processor that is ours, in percent of all the cores.
func oursOf(s, o rawSample, total float64) float64 {
	all := s.busy + s.idle + s.wait - o.busy - o.idle - o.wait
	if all <= 0 || s.ours <= o.ours {
		return 0
	}
	return min(total, (s.ours-o.ours)/all*100)
}

// worksNow lists the work of each computer ("" = this one).
func (c *Ctx) worksNow() map[string][]WorkNow {
	f := &c.farm
	f.mu.Lock()
	runs := []farmRun{}
	for _, id := range slices.Sorted(maps.Keys(f.runs)) {
		runs = append(runs, *f.runs[id])
	}
	f.mu.Unlock()

	c.mu.Lock()
	files := map[string][]string{} // of each film
	for k, l := range c.filmFiles {
		files[k] = append(files[k], l...)
	}
	for k, r := range c.rails {
		files[k] = append(files[k], r.paths...)
	}
	c.mu.Unlock()

	out, has := map[string][]WorkNow{}, map[string]bool{}
	for _, r := range runs {
		w := WorkNow{Chip: r.Chip, ID: r.Name, Title: r.File, Pct: roundTo(r.Pct, 1), Pause: r.Pause, Care: r.Care}
		if !r.Care {
			for k, l := range files {
				if !slices.ContainsFunc(l, func(p string) bool { return p != "" && slices.Contains(r.files, p) }) {
					continue
				}
				has[k] = true
				if it := c.DB.GetItem(k); it != nil {
					w.Title = it.Title
					if v := c.RailOf(*it); v != nil {
						w.ID, w.Pct = v.Steps[v.At].ID, roundTo(v.Steps[v.At].Pct, 1)
					}
				}
				break
			}
		}
		if !r.Wait {
			out[r.Where] = append(out[r.Where], w)
		}
	}
	// what is never given to another computer
	for _, it := range c.DB.ItemsWithStatus("running") {
		if has[it.Key] || strings.HasPrefix(it.Step, "Waiting") || strings.HasPrefix(it.Step, stepWatched) || !c.pastDownload(it.Key) {
			continue
		}
		if v := c.RailOf(it); v != nil && v.Steps[v.At].ID != "get" && v.Steps[v.At].ID != "unpack" {
			s := v.Steps[v.At]
			out[""] = append(out[""], WorkNow{ID: s.ID, Title: it.Title, Pct: roundTo(s.Pct, 1)})
		}
	}
	return out
}

// pastDownload: everything this film was waiting for is here.
func (c *Ctx) pastDownload(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rails[key] != nil {
		return true
	}
	o := c.dlplan[key]
	if o == nil {
		return false
	}
	return !slices.ContainsFunc(o.Items, func(i *DlItem) bool { return i.State == "run" || i.State == "wait" })
}
