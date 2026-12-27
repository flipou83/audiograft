//go:build cgo

package web

import (
	"maps"
	"net/http"
	"slices"
	"sort"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/engine"
)

// One page for each program Audiograft works with: what was read from it, and the few choices that are Audiograft's own.
// Nothing here changes the other program.

type line struct {
	Name  string `json:"name"`
	Value any    `json:"value"`
}

func (s *Server) programRoutes(mux *http.ServeMux) {
	if s.Engine == nil {
		return
	}
	mux.HandleFunc("GET /api/programs/{svc}", func(w http.ResponseWriter, r *http.Request) {
		svc := r.PathValue("svc")
		cfg := s.Cfg.Get()
		if !containsStr(programs, svc) {
			writeJSON(w, 404, map[string]any{"ok": false, "message": "unknown service"})
			return
		}
		out := map[string]any{"svc": svc, "on": connected(cfg, svc), "url": config.Str(cfg, svc+".url")}
		var err error
		if svc == "prowlarr" { // its page also shows the indexers asked without it
			err = s.prowlarrPage(cfg, out)
		} else if connected(cfg, svc) {
			switch svc {
			case "radarr", "sonarr":
				s.arrPage(svc, out)
			case "sabnzbd":
				err = s.sabPage(cfg, out)
			case "qbittorrent":
				err = s.qbitPage(cfg, out)
			case "bazarr":
				sb := s.Engine.SubsState()
				slices.Reverse(sb.Lines)
				out["subs"] = map[string]any{"last": sb.Last, "version": sb.Version, "sites": sb.Sites, "offers": sb.Offers, "movies": sb.Movies, "shows": sb.Shows, "problem": sb.Problem, "lines": sb.Lines[:min(12, len(sb.Lines))]}
				fallthrough
			case "tdarr":
				sec, _ := cfg[svc].(config.Map)
				t := s.testOther(svc, sec)
				out["version"] = t["message"]
				if t["ok"] != true {
					out["error"] = t["message"]
				}
			}
		}
		if err != nil {
			out["error"] = friendly(err, config.Str(cfg, svc+".url"))
		}
		writeJSON(w, 200, out)
	})
	mux.HandleFunc("GET /api/dubs", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, s.Engine.Dubs()) })
	mux.HandleFunc("GET /api/atlas", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, s.Engine.AtlasState()) })
	mux.HandleFunc("POST /api/compare", func(w http.ResponseWriter, r *http.Request) {
		s.Engine.Worker.CompareNow()
		writeJSON(w, 200, map[string]any{"ok": true})
	})
	mux.HandleFunc("POST /api/programs/indexer/add", func(w http.ResponseWriter, r *http.Request) { // one of those proposed
		if err := s.Engine.AddIndexer(str(body(r)["key"])); err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "message": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	})
	mux.HandleFunc("POST /api/programs/indexer", func(w http.ResponseWriter, r *http.Request) {
		b := body(r)
		name := str(b["key"])
		if name == "" {
			writeJSON(w, 400, map[string]any{"ok": false, "message": "unknown item"})
			return
		}
		s.offMu.Lock() // two buttons pressed together: the second must see what the first wrote
		defer s.offMu.Unlock()
		off := []any{}
		l, _ := config.At(s.Cfg.Get(), "search.indexers_off").([]any)
		for _, x := range l {
			if x != name {
				off = append(off, x)
			}
		}
		if b["on"] != true {
			off = append(off, name)
		}
		if err := s.Cfg.Update(config.Map{"search": config.Map{"indexers_off": off}}); err != nil {
			writeJSON(w, 500, map[string]any{"ok": false, "message": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	})
}

func (s *Server) arrPage(app string, out map[string]any) {
	type prof struct {
		ID      int    `json:"id"`
		Name    string `json:"name"`
		Files   int    `json:"files"`
		Min     int    `json:"min"`
		Cutoff  int    `json:"cutoff"`
		Formats []line `json:"formats"`
	}
	used := map[int]int{}
	files, best := 0, 0
	for _, it := range s.Engine.DB.ListItems() {
		if it.App != app {
			continue
		}
		files++
		used[it.ProfileID]++
		switch it.Status {
		case "done", "up_to_date":
			best++
		}
	}
	out["files"], out["best"] = files, best
	profs := []prof{}
	sn := s.Scoring.Load().Snap(app)
	if sn != nil {
		out["formats"], out["read"] = len(sn.Formats), sn.Fetched
		names := map[string]string{}
		for _, f := range sn.Formats {
			names[config.Itoa(f.ID)] = f.Name
		}
		for _, p := range sn.Profiles {
			x := prof{p.ID, p.Name, used[p.ID], p.Min, p.Cutoff, []line{}}
			for k, v := range p.Scores {
				if v != 0 {
					x.Formats = append(x.Formats, line{names[k], v})
				}
			}
			sort.Slice(x.Formats, func(i, j int) bool {
				a, b := x.Formats[i], x.Formats[j]
				if a.Value != b.Value {
					return a.Value.(int) > b.Value.(int)
				}
				return a.Name < b.Name
			})
			profs = append(profs, x)
		}
		sort.SliceStable(profs, func(i, j int) bool { return profs[i].Files > profs[j].Files })
	}
	out["profiles"] = profs
	qs := s.Engine.QueueState()
	slices.Reverse(qs.Lines)
	out["queue"] = map[string]any{"last": qs.Last, "waiting": qs.Waiting, "imported": qs.Imported, "refused": qs.Refused, "stalled": qs.Stalled, "left": s.Engine.QueueLeft(), "limits": s.Engine.QueueLimits(), "lines": qs.Lines[:min(12, len(qs.Lines))]}
	cm := s.Engine.CompareState()
	slices.Reverse(cm.Lines)
	out["compare"] = map[string]any{"last": cm.Last, "fixed": cm.Fixed, "added": cm.Added, "d": cm.Apps[app], "lines": cm.Lines[:min(8, len(cm.Lines))]}
	sk := s.Engine.SeekState()
	slices.Reverse(sk.Lines)
	out["seek"] = map[string]any{"last": sk.Last, "missing": sk.Missing[app], "resting": sk.Resting[app], "asked": sk.Asked, "found": sk.Found}
	if app == "radarr" {
		or := s.Engine.OrphanState()
		out["orphans"] = map[string]any{"last": or.Last, "n": len(or.Now), "gb": or.GB, "aside": or.Aside, "list": or.Now[:min(8, len(or.Now))]}
	}
	if app == "radarr" {
		td := s.Engine.TidyState()
		slices.Reverse(td.Lines)
		out["tidy"] = map[string]any{"last": td.Last, "doubles": td.Doubles, "gb": td.GB, "relinked": td.Relinked, "gone": td.Gone, "lines": td.Lines[:min(12, len(td.Lines))]}
	}
	out["imported"] = config.Str(s.Cfg.Get(), "prefs_imported_from") == app
}

func (s *Server) prowlarrPage(cfg config.Map, out map[string]any) error {
	type row struct {
		engine.IndexerRow
		Key   string  `json:"key"` // its exact name (the page may write the other one nicely)
		On    bool    `json:"on"`
		Proto string  `json:"protocol"`
		Own   bool    `json:"own"`   // typed in Audiograft, not in Prowlarr
		Until float64 `json:"until"` // put aside by Prowlarr until then
	}
	off := map[string]bool{}
	l, _ := config.At(cfg, "search.indexers_off").([]any)
	for _, x := range l {
		off[str(x)] = true
	}
	rep := s.Engine.Indexers()
	seen := map[string]engine.IndexerRow{}
	for _, x := range rep.Rows {
		seen[x.Name] = x
	}
	rows := []row{}
	add := func(i clients.Indexer, own bool) {
		x := row{IndexerRow: seen[i.Name], On: !off[i.Name], Proto: i.Proto, Own: own}
		x.Name, x.Key = i.Name, i.Name
		rows = append(rows, x)
	}
	var err error
	if connected(cfg, "prowlarr") {
		p := clients.NewProwlarr(config.Str(cfg, "prowlarr.url"), config.Str(cfg, "prowlarr.api_key"))
		var all []clients.Indexer
		if all, err = p.Indexers(); err == nil {
			till, _ := p.DisabledTill()
			for _, i := range all {
				add(i, false)
				if t, ok := till[i.ID]; ok {
					rows[len(rows)-1].Until = float64(t.Unix())
				}
			}
		}
	}
	for _, d := range engine.DirectIndexers(cfg) {
		add(clients.Indexer{Name: d.Name, Proto: d.Proto}, true)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.On != b.On {
			return a.On
		}
		if a.Had != b.Had {
			return a.Had > b.Had
		}
		return a.Results > b.Results
	})
	out["news"] = s.Engine.NewsState()
	ic := s.Engine.IndexerCareState()
	slices.Reverse(ic.Lines)
	failing := []map[string]any{}
	for _, n := range slices.Sorted(maps.Keys(ic.Failing)) {
		f := ic.Failing[n]
		failing = append(failing, map[string]any{"key": n, "days": f.Days, "why": f.Why, "own": f.Own})
	}
	out["care"] = map[string]any{"last": ic.Last, "repaired": ic.Repaired, "deleted": ic.Deleted, "failing": failing, "offers": ic.Offers, "lines": ic.Lines[:min(12, len(ic.Lines))]}
	out["indexers"], out["best"], out["best_pct"], out["used"] = rows, rep.Best, rep.BestPct, rep.Used
	return err
}

func (s *Server) sabPage(cfg config.Map, out map[string]any) error {
	c := clients.NewSAB(config.Str(cfg, "sabnzbd.url"), config.Str(cfg, "sabnzbd.api_key"))
	v, err := c.Version()
	if err != nil {
		return err
	}
	out["version"] = "SABnzbd " + v
	out["speed"], err = c.Speed()
	if err != nil {
		return err
	}
	jobs, err := c.Jobs(config.Str(cfg, "sabnzbd.category"))
	if err != nil {
		return err
	}
	now := []string{}
	for _, j := range jobs {
		if j.Where == "queue" {
			now = append(now, j.Name)
		}
	}
	out["now"] = now
	lines := []line{{"Category", config.Str(cfg, "sabnzbd.category")}}
	if tmp, done, err := c.Folders(); err == nil {
		lines = append(lines, line{"Temporary folder", tmp}, line{"Finished folder", done})
		maps, _ := config.At(cfg, "path_maps.download").([]any)
		if free, total, ok := diskSpace(config.MapPath(done, maps)); ok {
			out["free_gb"], out["total_gb"] = free, total
		}
	}
	if l, err := c.NewsServers(); err == nil {
		for _, x := range l {
			lines = append(lines, line{"News server", x.Host})
		}
	}
	out["lines"] = lines
	return nil
}

func (s *Server) qbitPage(cfg config.Map, out map[string]any) error {
	c := clients.NewQBit(config.Str(cfg, "qbittorrent.url"), config.Str(cfg, "qbittorrent.username"), config.Str(cfg, "qbittorrent.password"))
	v, err := c.Version()
	if err != nil {
		return err
	}
	out["version"] = "qBittorrent " + v
	l, err := c.Torrents(config.Str(cfg, "qbittorrent.category"))
	if err != nil {
		return err
	}
	now, done := []string{}, 0
	for _, t := range l {
		if t.Progress >= 1 {
			done++
		} else {
			now = append(now, t.Name)
		}
	}
	out["now"], out["finished"], out["network"] = now, done, c.Connected()
	lines := []line{{"Category", config.Str(cfg, "qbittorrent.category")}}
	if p, err := c.DefaultSavePath(); err == nil {
		lines = append(lines, line{"Finished folder", p})
	}
	out["lines"] = lines
	return nil
}
