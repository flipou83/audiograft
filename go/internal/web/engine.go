package web

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/engine"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/planner"
)

func bad(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"ok": false, "message": msg})
}

// item is the file a request is about (nil: it is not known, and the answer is already sent).
func (s *Server) item(w http.ResponseWriter, r *http.Request) *engine.Item {
	it := s.Engine.DB.GetItem(r.PathValue("key"))
	if it == nil {
		bad(w, 404, "unknown file")
	}
	return it
}

// Engine routes: searching a file, approving, cancelling, the worker, per-file details. They exist only when the engine
// is plugged in (Server.Engine).
func (s *Server) engineRoutes(mux *http.ServeMux) {
	e := s.Engine
	if e == nil {
		return
	}
	mux.HandleFunc("POST /api/items/{key}/search", s.postItemsSearch)
	mux.HandleFunc("POST /api/items/{key}/approve", s.postItemsApprove)
	mux.HandleFunc("POST /api/items/{key}/reject", s.postItemsReject)
	mux.HandleFunc("POST /api/items/{key}/cancel", s.postItemsCancel)
	// The card of a file: where its time went, why it failed, and what can be done about it.
	mux.HandleFunc("GET /api/items/{key}/inspect", func(w http.ResponseWriter, r *http.Request) {
		if it := s.item(w, r); it != nil {
			writeJSON(w, 200, e.Inspect(it.Key))
		}
	})
	mux.HandleFunc("POST /api/items/{key}/act", s.postItemsAct)
	mux.HandleFunc("GET /api/items/{key}/syncs", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, e.DB.Syncs(r.PathValue("key")))
	})
	mux.HandleFunc("GET /api/items/{key}/detail", s.getItemsDetail)
	mux.HandleFunc("GET /api/items/{key}/score", s.getItemsScore)
	mux.HandleFunc("GET /api/jobs", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, e.Jobs()) })
	mux.HandleFunc("GET /api/worker", s.getWorker)
	mux.HandleFunc("POST /api/items/{key}/first", s.postItemsFirst)
	mux.HandleFunc("GET /api/changes", s.getChanges)
	mux.HandleFunc("GET /api/history-bilan", s.getHistoryBilan)
	mux.HandleFunc("GET /api/headway", s.getHeadway)
	mux.HandleFunc("GET /api/report", s.getReport)
	// The architect: settings, Radarr/Sonarr import, intent against result, risks; some findings carry a one-click fix.
	mux.HandleFunc("GET /api/architect", func(w http.ResponseWriter, r *http.Request) {
		rep := e.Architect()
		writeJSON(w, 200, map[string]any{"report": rep, "text": rep.Text()})
	})
	mux.HandleFunc("POST /api/architect/apply", s.postArchitectApply)
	// The doctor: what fails and why, grouped by cause, with a text made to be pasted into a chat with Claude.
	mux.HandleFunc("GET /api/doctor", func(w http.ResponseWriter, r *http.Request) {
		rep := e.Diagnose()
		writeJSON(w, 200, map[string]any{"report": rep, "text": rep.Text(Version), "journal": e.DoctorJournal()})
	})
	mux.HandleFunc("POST /api/advice/{id}/hide", func(w http.ResponseWriter, r *http.Request) {
		e.HideAdvice(r.PathValue("id"))
		writeJSON(w, 200, map[string]any{"ok": true})
	})
	mux.HandleFunc("GET /api/doctor.txt", s.getDoctorTxt)
	// What Audiograft proposes to change in the connected programs, one yes at a time.
	// The treatment of the files: a line of boxes for the films, the series, the anime.
	mux.HandleFunc("GET /api/flow", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, e.Flows()) })
	mux.HandleFunc("POST /api/flow/{kind}/{box}", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<16))
		if err := e.SaveFlow(r.PathValue("kind"), r.PathValue("box"), body); err != nil {
			bad(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, e.Flows())
	})
	mux.HandleFunc("GET /api/harmony", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"items": e.Harmony()})
	})
	mux.HandleFunc("POST /api/harmony/{id}/{what}", s.postHarmony)
	// Lists of films and series to add to Radarr and Sonarr, by taste.
	mux.HandleFunc("GET /api/shares", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, e.Shares()) })
	mux.HandleFunc("GET /api/lists", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, e.Lists(r.URL.Query().Get("fresh") != ""))
	})
	mux.HandleFunc("GET /api/lists/people", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"people": e.People(r.URL.Query().Get("q"))})
	})
	mux.HandleFunc("POST /api/lists/{what}", s.postLists)
	mux.HandleFunc("GET /api/list/{token}/{id}", func(w http.ResponseWriter, r *http.Request) {
		l, err := e.ListForArr(r.PathValue("token"), r.PathValue("id"))
		if err != nil {
			bad(w, 502, err.Error())
			return
		}
		writeJSON(w, 200, l)
	})
	// Radarr and Sonarr call this themselves: the address holds a secret, there is no login.
	mux.HandleFunc("POST /api/hook/{token}", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if !e.HookCalled(r.PathValue("token"), body) {
			bad(w, 404, "unknown address")
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	})
	// Where the time goes: total and average duration of each step, measured since the beginning.
	mux.HandleFunc("GET /api/timings", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, e.DB.Timings())
	})
	// Every file that failed, once more.
	mux.HandleFunc("POST /api/retry-failed", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"queued": e.RetryAllFailed()})
	})
	mux.HandleFunc("POST /api/reanalyse-all", s.postReanalyseAll)
	// Integrity and cleaning of the library: what is done, what is left, what is damaged.
	mux.HandleFunc("GET /api/care", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, e.CareReport()) })
	// Files whose sound holds languages that were not asked for: put back in line to be cleaned.
	mux.HandleFunc("POST /api/retry-unwanted-languages", func(w http.ResponseWriter, r *http.Request) {
		l := e.RetryForUnwantedLanguages()
		writeJSON(w, 200, map[string]any{"queued": len(l), "titles": l})
	})
	// Files built from an "upscale": the list, then (on request) deletion in Radarr/Sonarr and a new search from zero.
	mux.HandleFunc("GET /api/upscaled", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"rows": e.UpscaledApplied()})
	})
	mux.HandleFunc("POST /api/upscaled/fix", s.postUpscaledFix)
	// Looks again, with the new language search, for every file that still lacks a wanted language.
	mux.HandleFunc("POST /api/retry-language", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"queued": e.RetryForLanguages()})
	})
	mux.HandleFunc("POST /api/score-preview", s.postScorePreview)
	// Files Audiograft cannot read: does Radarr/Sonarr read them? Those neither can read are offered for deletion.
	mux.HandleFunc("GET /api/unreadable", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"items": s.unreadable(e, nil, false)})
	})
	mux.HandleFunc("POST /api/unreadable/delete", s.postUnreadableDelete)
	mux.HandleFunc("POST /api/cleanup", s.postCleanup)
	// What has been done so far, in totals: files treated, space won or lost, what changed per codec, what was added.
	// (it reads the whole history and the whole library: the answer is kept for a minute)
	mux.HandleFunc("GET /api/summary", s.getSummary)
	mux.HandleFunc("GET /api/activity", s.getActivity)
	mux.HandleFunc("GET /api/tofix", s.getTofix)
	mux.HandleFunc("GET /api/engine/logs", s.getEngineLogs)
}

// openedAt is the address this page is open at.
func openedAt(r *http.Request) string {
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		return "https://" + r.Host
	}
	return "http://" + r.Host
}

// postLists answers POST /api/lists/{what}: find (nothing changes), save, remove, auto, person.
func (s *Server) postLists(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Rule   engine.ListRule `json:"rule"`
		Rows   int             `json:"rows"`
		ID     string          `json:"id"`
		On     bool            `json:"on"`
		Person engine.Person   `json:"person"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&q) != nil {
		bad(w, 400, "unreadable request")
		return
	}
	out := map[string]any{"ok": true}
	var err error
	switch r.PathValue("what") {
	case "find":
		out, err = s.Engine.FindTitles(q.Rule, min(max(q.Rows, 1), 20000))
	case "save":
		err = s.Engine.SaveRule(q.Rule, openedAt(r))
	case "remove":
		err = s.Engine.RemoveRule(q.ID)
	case "auto":
		err = s.Engine.SetListAuto(q.ID, q.On)
	case "person":
		out["id"], err = s.Engine.FollowPerson(q.Person)
	default:
		bad(w, 404, "unknown request")
		return
	}
	if err != nil {
		bad(w, 502, err.Error())
		return
	}
	if r.PathValue("what") != "find" {
		out["lists"] = s.Engine.Lists(false)
	}
	writeJSON(w, 200, out)
}

// postHarmony answers POST /api/harmony/{id}/{what}: yes, no, back.
func (s *Server) postHarmony(w http.ResponseWriter, r *http.Request) {
	id, from := r.PathValue("id"), openedAt(r)
	var err error
	switch r.PathValue("what") {
	case "yes":
		err = s.Engine.SetAccord(id, true, from)
	case "back":
		err = s.Engine.SetAccord(id, false, from)
	case "no":
		s.Engine.RefuseAccord(id)
	default:
		bad(w, 404, "unknown request")
		return
	}
	if err != nil {
		bad(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "items": s.Engine.Harmony()})
}

// postItemsSearch answers POST /api/items/{key}/search.
func (s *Server) postItemsSearch(w http.ResponseWriter, r *http.Request) {
	e := s.Engine
	if it := s.item(w, r); it != nil {
		// a second job on a file at work could remove the downloads the first one is using
		ok := !e.Worker.Busy(it.Key) && e.Worker.Submit("process", it.Key)
		writeJSON(w, 200, map[string]any{"ok": true, "queued": ok})
	}
}

// postItemsApprove answers POST /api/items/{key}/approve.
func (s *Server) postItemsApprove(w http.ResponseWriter, r *http.Request) {
	e := s.Engine
	it := s.item(w, r)
	if it == nil {
		return
	}
	if it.Status != "awaiting_approval" {
		bad(w, 409, "nothing is waiting for approval on this file")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "queued": e.Worker.Submit("finalize", it.Key)})
}

// postItemsReject answers POST /api/items/{key}/reject.
func (s *Server) postItemsReject(w http.ResponseWriter, r *http.Request) {
	e := s.Engine
	if it := s.item(w, r); it != nil {
		e.Reject(it.Key)
		writeJSON(w, 200, map[string]any{"ok": true})
	}
}

// postItemsCancel answers POST /api/items/{key}/cancel.
func (s *Server) postItemsCancel(w http.ResponseWriter, r *http.Request) {
	e := s.Engine
	if it := s.item(w, r); it != nil {
		e.Cancel(it.Key, r.URL.Query().Get("restart") == "1")
		writeJSON(w, 200, map[string]any{"ok": true})
	}
}

// postItemsAct answers POST /api/items/{key}/act.
func (s *Server) postItemsAct(w http.ResponseWriter, r *http.Request) {
	e := s.Engine
	it := s.item(w, r)
	if it == nil {
		return
	}
	var d struct {
		Action string `json:"action"`
	}
	_ = json.NewDecoder(r.Body).Decode(&d)
	if d.Action == "first" {
		goFirst(e, it.Key)
		writeJSON(w, 200, map[string]any{"ok": true, "said": "The file goes first in line."})
		return
	}
	said, err := e.Act(it.Key, d.Action)
	if err != nil {
		bad(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "said": said})
}

// getItemsDetail answers GET /api/items/{key}/detail.
func (s *Server) getItemsDetail(w http.ResponseWriter, r *http.Request) {
	e := s.Engine
	it := s.item(w, r)
	if it == nil {
		return
	}
	writeJSON(w, 200, map[string]any{"item": it, "job": e.JobOf(*it), "logs": e.DB.Logs(it.Key, 0, 300),
		"history": e.DB.History(it.Key, 100), "attempts": e.DB.Attempts(it.Key)})
}

// What makes the Radarr/Sonarr score of a file: every custom format matched by its name, with its points, plus what
// the changes already made did to it and what the waiting plan intends.
func (s *Server) getItemsScore(w http.ResponseWriter, r *http.Request) {
	e := s.Engine
	it := s.item(w, r)
	if it == nil {
		return
	}
	out := map[string]any{"key": it.Key, "title": it.Title, "score": it.ArrScore}
	name := strings.TrimSuffix(filepath.Base(it.Path), filepath.Ext(it.Path))
	out["file"] = name
	if p := e.Parse(it.App, name); p != nil {
		fs, _ := e.Arr(it.App).ProfileFormatScores(it.ProfileID)
		type row struct {
			Name   string `json:"name"`
			Points int    `json:"points"`
		}
		var rows []row
		sum := 0
		for _, f := range p.Formats {
			rows = append(rows, row{f, fs[f]})
			sum += fs[f]
		}
		out["formats"], out["sum"] = rows, sum
		if p.Score != nil {
			out["parsed_score"] = *p.Score
		}
		if sm, err := e.ProfileSummary(it.App, it.ProfileID); err == nil && sm != nil {
			out["profile"] = map[string]any{"name": sm.Name, "min": sm.MinScore, "cutoff": sm.CutoffScore}
		}
	}
	out["changes"] = e.DB.ChangesOf(it.Key)
	if it.Plan != "" {
		var plan engine.StoredPlan
		if json.Unmarshal([]byte(it.Plan), &plan) == nil {
			out["plan"] = plan.Explain
		}
	}
	writeJSON(w, 200, out)
}

// getWorker answers GET /api/worker.
func (s *Server) getWorker(w http.ResponseWriter, r *http.Request) {
	e := s.Engine
	st := e.Worker.Status()
	st["preflight"] = e.PreflightView()
	st["resume"] = e.Resume
	writeJSON(w, 200, st)
}

// postItemsFirst answers POST /api/items/{key}/first.
func (s *Server) postItemsFirst(w http.ResponseWriter, r *http.Request) {
	e := s.Engine
	if it := s.item(w, r); it != nil {
		goFirst(e, it.Key)
		writeJSON(w, 200, map[string]any{"ok": true})
	}
}

// getChanges answers GET /api/changes.
func (s *Server) getChanges(w http.ResponseWriter, r *http.Request) {
	e := s.Engine
	q := r.URL.Query()
	lim, _ := strconv.Atoi(q.Get("limit"))
	off, _ := strconv.Atoi(q.Get("offset"))
	if lim <= 0 || lim > 500 {
		lim = 100
	}
	out := q.Get("outcome")
	if out == "" {
		out = "applied"
	}
	since, _ := strconv.ParseFloat(q.Get("since"), 64)
	until, _ := strconv.ParseFloat(q.Get("until"), 64)
	total, rows := e.DB.ChangesBetween(out, q.Get("q"), since, until, lim, off)
	for i := range rows {
		if v := &rows[i]; v.Remux == nil && v.SizeAfter != nil { // changes made before the comparison was written down
			for _, w := range strings.Fields(v.VideoAfter) {
				if strings.HasSuffix(w, "p") {
					if n := e.DB.BiggestRemux(v.Key, w); n > 0 {
						v.Remux = &engine.RemuxRef{Size: n, Res: w}
					}
					break
				}
			}
		}
		// a failure line often has no text of its own: show what the file itself says now
		if rows[i].Note == "" && out == "failed" {
			if it := e.DB.GetItem(rows[i].Key); it != nil {
				rows[i].Note = it.Note
			}
		}
	}
	writeJSON(w, 200, map[string]any{"total": total, "rows": rows, "counts": e.DB.ChangeCounts()})
}

// The Historique page: totals over a period (hour, day, week, month, all), the files being repaired, and the retry button.
func (s *Server) getHistoryBilan(w http.ResponseWriter, r *http.Request) {
	e := s.Engine
	now := time.Now()
	tzMin, _ := strconv.Atoi(r.URL.Query().Get("tz"))
	period := r.URL.Query().Get("period")
	since := 0.0
	switch period {
	case "hour":
		since = float64(now.Add(-time.Hour).Unix())
	case "day":
		since = float64(now.Add(-24 * time.Hour).Unix())
	case "week":
		since = float64(now.AddDate(0, 0, -7).Unix())
	case "month":
		since = float64(now.AddDate(0, 0, -30).Unix())
	default:
		period = "all"
	}
	rep := e.VerifyRepairs()
	if rep == nil {
		rep = []engine.RepairRow{}
	}
	causes := map[string]int{}
	for _, x := range rep {
		causes[x.Cause]++
	}
	bilan := e.DB.Bilan(since)
	num := func(name string, usual, least, most int) int {
		if v, err := strconv.Atoi(r.URL.Query().Get(name)); err == nil {
			return max(least, min(most, v))
		}
		return usual
	}
	step, back := num("step", 60, 5, 7*24*60), time.Duration(tzMin)*time.Minute
	first := time.Time{}
	if ts := e.DB.FirstApplied(); ts > 0 {
		first = time.Unix(int64(ts), 0)
	}
	bilan.Days = e.DB.Cut(barsOf(step, num("cols", 240, 12, 5000), first, now.UTC().Add(-back), back))
	older := !first.IsZero() && float64(first.Unix()) < bilan.Days[0].From // there is more to see further back
	writeJSON(w, 200, map[string]any{"step": step, "older": older, "period": period, "since": since, "bilan": bilan, "counts": e.DB.CountsSince(since), "repair": rep, "causes": causes})
}

// getHeadway: how far the films and the series have come (every file is counted: the answer is kept for a moment).
func (s *Server) getHeadway(w http.ResponseWriter, r *http.Request) {
	s.headway.mu.Lock()
	defer s.headway.mu.Unlock()
	if time.Since(s.headway.at) > 20*time.Second {
		s.headway.at, s.headway.v = time.Now(), map[string]any{"apps": s.Engine.Headways(), "rest_days": s.Engine.HeadwayDays()}
	}
	writeJSON(w, 200, s.headway.v)
}

type headwayKept struct {
	mu sync.Mutex
	at time.Time
	v  map[string]any
}

// barsOf gives the moments that cut the time into n columns of so many minutes, the last one being the one that runs now.
// They begin at round hours on the wall of the reader, at midnight, or on a Monday. here is the time on that wall, back what
// brings it to the time of the world; nothing before first (when anything was done at all), but a full page at least.
func barsOf(step, n int, first, here time.Time, back time.Duration) []time.Time {
	d := time.Duration(step) * time.Minute
	shift := time.Duration(0)
	if step%(7*24*60) == 0 {
		shift = 4 * 24 * time.Hour // (the first of January 1970 was a Thursday)
	}
	floor := func(t time.Time) time.Time {
		s, w := t.Unix()-int64(shift.Seconds()), int64(d.Seconds())
		return time.Unix(s-(s%w+w)%w+int64(shift.Seconds()), 0).UTC()
	}
	end := floor(here).Add(d)
	if !first.IsZero() {
		n = min(n, max(barsAtLeast, int(end.Sub(floor(first.Add(-back)))/d)))
	}
	at := make([]time.Time, 0, n+1)
	for i := n; i >= 0; i-- {
		at = append(at, end.Add(-time.Duration(i)*d).Add(back))
	}
	return at
}

const barsAtLeast = 48

// A short plain-text report to paste into a chat: it replaces long back-and-forth when something must be diagnosed.
func (s *Server) getReport(w http.ResponseWriter, r *http.Request) {
	e := s.Engine
	var b strings.Builder
	fmt.Fprintf(&b, "AUDIOGRAFT REPORT %s\n", time.Now().Format("2006-01-02 15:04"))
	by := map[string]int{}
	for _, it := range e.DB.ListItems() {
		by[it.Status]++
	}
	fmt.Fprintf(&b, "files by status: %v\nresults: %v\n", by, e.DB.ChangeCounts())
	causes := map[string]int{}
	for _, x := range e.VerifyRepairs() {
		causes[x.Cause]++
	}
	fmt.Fprintf(&b, "repairing after failed checks: %v\n", causes)
	_, fails := e.DB.Changes("failed", "", 25, 0)
	b.WriteString("last failures (title | kind | note):\n")
	for _, c := range fails {
		kind := "?"
		if fx := engine.Classify("failed", c.Note); fx != nil {
			kind = fx.Kind
		}
		fmt.Fprintf(&b, "- %s | %s | %.160s\n", c.Title, kind, strings.ReplaceAll(c.Note, "\n", " "))
	}
	if fl := e.FlaggedList(); len(fl) > 0 {
		b.WriteString("files put in the report by the user:\n")
		for _, f := range fl {
			fmt.Fprintf(&b, "- %s | %.200s\n", f.Title, strings.ReplaceAll(f.Note, "\n", " "))
		}
	}
	b.WriteString(engine.ForensicsText(e.Forensics()))
	fmt.Fprintf(&b, "time per step: %v\n", e.DB.Timings())
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte(b.String()))
}

// postArchitectApply answers POST /api/architect/apply.
func (s *Server) postArchitectApply(w http.ResponseWriter, r *http.Request) {
	e := s.Engine
	var d struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&d)
	said, err := e.ApplyAudit(d.ID)
	if err != nil {
		bad(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "said": said})
}

// getDoctorTxt answers GET /api/doctor.txt.
func (s *Server) getDoctorTxt(w http.ResponseWriter, r *http.Request) {
	e := s.Engine
	rep := e.Diagnose()
	txt := rep.Text(Version) + "\n" + e.Architect().Text()
	if j := e.DoctorJournal(); len(j) > 0 {
		if len(j) > 12 {
			j = j[len(j)-12:]
		}
		txt += "\nJOURNAL (latest):\n" + strings.Join(j, "\n") + "\n"
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte(txt))
}

// Start every analysis again, finished files included.
func (s *Server) postReanalyseAll(w http.ResponseWriter, r *http.Request) {
	e := s.Engine
	n := e.ReanalyseAll()
	if s.Store != nil {
		if m := s.Store.ResetAnalysis(); m > n {
			n = m
		}
		if e.Worker != nil {
			e.Worker.Submit("scan", "") // reads every file again right now
		}
	}
	writeJSON(w, 200, map[string]any{"queued": n})
}

// postUpscaledFix answers POST /api/upscaled/fix.
func (s *Server) postUpscaledFix(w http.ResponseWriter, r *http.Request) {
	e := s.Engine
	var d struct {
		Keys []string `json:"keys"`
	}
	_ = json.NewDecoder(r.Body).Decode(&d)
	writeJSON(w, 200, map[string]any{"rows": e.FixUpscaled(d.Keys)})
}

// The calculator of the settings page: how many points each version earns with the CURRENT wishes, line by line.
func (s *Server) postScorePreview(w http.ResponseWriter, r *http.Request) {
	e := s.Engine
	b := body(r)
	P := e.EffectivePrefs(engine.Item{})
	out := []map[string]any{}
	list, _ := b["versions"].([]any)
	for _, x := range list {
		m, _ := x.(map[string]any)
		str := func(k string) string { s, _ := m[k].(string); return s }
		v := planner.Vid{Codec: str("codec"), Res: str("res"), HDR: str("hdr"), Edition: str("edition"), KBPS: toInt(m["kbps"])}
		ok, rows, why := planner.VideoRows(P, "", v, true)
		total := 0.0
		for _, r := range rows {
			total += r.Pts
		}
		out = append(out, map[string]any{"name": str("name"), "ok": ok, "total": math.Round(total*100) / 100, "rows": rows, "why": why})
	}
	pts := map[string]float64{}
	for _, l := range []string{"nice", "important", "required", "critical"} {
		pts[l] = P.Points(l, 0)
	}
	writeJSON(w, 200, map[string]any{"points": pts, "versions": out, "bitrate_max": planner.VideoBitrateBonus,
		"codec_order": P.Video.CodecOrder, "resolution_order": P.Video.ResolutionOrder, "hdr_order": P.Video.HDROrder, "edition_order": P.Video.EditionOrder})
}

// postUnreadableDelete answers POST /api/unreadable/delete.
func (s *Server) postUnreadableDelete(w http.ResponseWriter, r *http.Request) {
	e := s.Engine
	var keys []string
	if l, ok := body(r)["keys"].([]any); ok {
		for _, k := range l {
			if str, ok := k.(string); ok {
				keys = append(keys, str)
			}
		}
	}
	if len(keys) == 0 {
		writeJSON(w, 200, map[string]any{"items": []any{}})
		return
	}
	writeJSON(w, 200, map[string]any{"items": s.unreadable(e, keys, true)})
}

// The disk cleanup by hand: what Audiograft left in its own download folders (dry = only list it).
func (s *Server) postCleanup(w http.ResponseWriter, r *http.Request) {
	e := s.Engine
	b := body(r)
	dry := b["dry"] != false
	list := e.Sweep(false, true, dry)
	if list == nil {
		list = []string{}
	}
	writeJSON(w, 200, map[string]any{"dry": dry, "items": list})
}

// getSummary answers GET /api/summary.
func (s *Server) getSummary(w http.ResponseWriter, r *http.Request) {
	e := s.Engine
	ask := r.URL.Query().Get("period") + "|" + r.URL.Query().Get("tz")
	if v, ok := s.sumCache.get(ask, time.Minute); ok {
		writeJSON(w, 200, v)
		return
	}
	counts := e.DB.ChangeCounts()
	_, rows := e.DB.Changes("applied", "", 100000, 0)
	var before, after, won, lost int64
	var sc, scN int
	vFrom, vTo := map[string]int{}, map[string]int{}
	moved := map[string]int{}
	audioAdded := map[string]int{}
	audioRemoved := 0
	first := func(s string) string {
		if f := strings.Fields(s); len(f) > 0 {
			return strings.ToUpper(f[0])
		}
		return "?"
	}
	kinds := []string{"Atmos", "TrueHD", "DTS-HD", "DTS:X", "DD+", "DTS", "FLAC", "AAC", "AC3"}
	// the same totals per hour, day or week (the page asks with ?period= and its own time zone ?tz= in minutes)
	period := r.URL.Query().Get("period")
	tzMin, _ := strconv.Atoi(r.URL.Query().Get("tz"))
	off := int64(-tzMin * 60)
	step, keepN := int64(86400), 14
	switch period {
	case "hour":
		step, keepN = 3600, 24
	case "week":
		step, keepN = 7*86400, 12
	}
	type bucket struct {
		T     int64 `json:"t"`
		N     int   `json:"n"`
		Net   int64 `json:"net"`
		Audio int   `json:"audio"`
	}
	bk := map[int64]*bucket{}
	for _, c := range rows {
		t := int64(c.TS) + off
		start := t - t%step
		if period == "week" {
			start = t - (t+3*86400)%step
		}
		b := bk[start]
		if b == nil {
			b = &bucket{T: start - off}
			bk[start] = b
		}
		b.N++
		b.Audio += len(c.Added)
		if c.SizeBefore != nil && c.SizeAfter != nil {
			b.Net += *c.SizeAfter - *c.SizeBefore
		}
	}
	var series []*bucket
	for _, b := range bk {
		series = append(series, b)
	}
	sort.Slice(series, func(i, j int) bool { return series[i].T > series[j].T })
	if len(series) > keepN {
		series = series[:keepN]
	}
	for _, c := range rows {
		if c.SizeBefore != nil && c.SizeAfter != nil {
			before += *c.SizeBefore
			after += *c.SizeAfter
			if d := *c.SizeAfter - *c.SizeBefore; d < 0 {
				won -= d
			} else {
				lost += d
			}
		}
		if c.ScoreBefore != nil && c.ScoreAfter != nil {
			sc += *c.ScoreAfter - *c.ScoreBefore
			scN++
		}
		if c.VideoBefore != "" && c.VideoAfter != "" {
			a, b := first(c.VideoBefore), first(c.VideoAfter)
			vFrom[a]++
			vTo[b]++
			if a != b {
				moved[a+" → "+b]++
			}
		}
		for _, a := range c.Added {
			u, hit := strings.ToUpper(a), false
			for _, k := range kinds {
				if strings.Contains(u, strings.ToUpper(k)) {
					audioAdded[k]++
					hit = true
					break
				}
			}
			if !hit {
				audioAdded["other"]++
			}
		}
		audioRemoved += len(c.Removed)
	}
	lib := map[string]int{}
	var libSize int64
	for _, it := range e.DB.ListItems() {
		libSize += it.Size
		var cur struct {
			Video struct {
				Codec string `json:"codec"`
			} `json:"video"`
		}
		if json.Unmarshal([]byte(it.Current), &cur) == nil && cur.Video.Codec != "" {
			lib[strings.ToUpper(cur.Video.Codec)]++
		}
	}
	// the last hour, the last 24 hours and the last 7 days, counted from now (the same wherever the page is)
	type win struct {
		Changed int   `json:"changed"`
		Nothing int   `json:"nothing"`
		Failed  int   `json:"failed"`
		Audio   int   `json:"audio"`
		Net     int64 `json:"net"`
	}
	windows := map[string]*win{}
	nowTS := float64(time.Now().Unix())
	for name, secs := range map[string]float64{"hour": 3600, "day": 86400, "week": 7 * 86400} {
		since := nowTS - secs
		w := &win{Nothing: e.DB.CountSince("nothing", since), Failed: e.DB.CountSince("failed", since)}
		for _, c := range rows { // newest first
			if c.TS < since {
				break
			}
			w.Changed++
			w.Audio += len(c.Added)
			if c.SizeBefore != nil && c.SizeAfter != nil {
				w.Net += *c.SizeAfter - *c.SizeBefore
			}
		}
		windows[name] = w
	}
	answer := map[string]any{"windows": windows, "changed": counts["applied"], "nothing": counts["nothing"], "failed": counts["failed"],
		"size_before": before, "size_after": after, "gained": won, "lost": lost, "score_gain": sc, "score_n": scN,
		"video_from": vFrom, "video_to": vTo, "moved": moved, "audio_added": audioAdded, "audio_removed": audioRemoved,
		"library": lib, "library_size": libSize, "series": series, "period": period}
	s.sumCache.put(ask, answer)
	writeJSON(w, 200, answer)
}

// Everything the Activity page shows in one call: the engine's state, and for each file being worked on what it is
// doing, how far it is, how long is left, what it is fetching and what that changes in the final file.
func (s *Server) getActivity(w http.ResponseWriter, r *http.Request) {
	e := s.Engine
	type row struct {
		Key      string             `json:"key"`
		Title    string             `json:"title"`
		Status   string             `json:"status"`
		Step     string             `json:"step"`
		Doing    string             `json:"doing,omitempty"` // the same in one word (see engine/doing.go)
		Wait     bool               `json:"wait,omitempty"`  // it only waits (its turn, a place, room)
		Progress float64            `json:"progress"`
		Note     string             `json:"note"`
		Size     int64              `json:"size"`
		Current  json.RawMessage    `json:"current,omitempty"`
		Job      *engine.JobView    `json:"job,omitempty"`
		Plan     map[string]any     `json:"plan,omitempty"`
		Slot     int                `json:"slot"`
		Stage    string             `json:"stage"`             // prepare | process | finalize
		Torrent  bool               `json:"torrent,omitempty"` // only waits for a torrent: listed apart
		Still    float64            `json:"still,omitempty"`   // seconds its torrent has received nothing
		Since    float64            `json:"since"`             // seconds in the current step
		Stuck    int                `json:"stuck"`             // minutes without any sign of life (only when over the limit)
		Idle     int                `json:"idle"`              // seconds since something last moved
		Times    map[string]float64 `json:"times,omitempty"`   // seconds each step took (prepare, ready, download, assemble)
		Chips    map[string]any     `json:"chips,omitempty"`
		Line     *engine.LineNow    `json:"line,omitempty"` // its place in the line of the assembly or of the video check
	}
	st0 := e.Worker.Status()
	slots, _ := st0["slots"].(map[string]int)
	stageOf := map[string]string{}
	runs, _ := st0["running"].([][2]string)
	for _, r := range runs {
		if r[0] == "prepare" || r[0] == "process" || r[0] == "finalize" {
			stageOf[r[1]] = r[0]
		}
	}
	onTorrent := map[string]bool{}
	waitKeys, _ := st0["torrent_wait"].([]string)
	for _, k := range waitKeys {
		onTorrent[k] = true
	}
	mk := func(it engine.Item, full bool) row {
		x := row{Key: it.Key, Title: it.Title, Status: it.Status, Step: it.Step, Doing: engine.Doing(it.Step), Progress: it.Progress, Note: it.Note, Size: it.Size, Stage: stageOf[it.Key], Slot: slots[stageOf[it.Key]+"|"+it.Key]}
		if since, moved, ok := e.StepClock(it.Key); ok {
			x.Since, x.Idle = time.Since(since).Seconds(), int(time.Since(moved).Seconds())
		}
		x.Stuck = int(e.Worker.StuckFor(x.Stage, it.Key).Minutes())
		x.Times = e.DB.StageTimes(it.Key)
		x.Wait = it.Status == "running" && strings.HasPrefix(it.Step, "Waiting")
		x.Line = e.LineOf(it.Key)
		if x.Line == nil { // the graphics chip has done its part and serves the next film: the check goes on without it, it is no assembly
			if l := map[string]string{"sound": "sound", "whole": "check", "ends": "check"}[x.Doing]; l != "" {
				x.Line = &engine.LineNow{Line: l}
			}
		}
		if !full {
			return x
		}
		if json.Valid([]byte(it.Current)) && it.Current != "" {
			x.Current = json.RawMessage(it.Current)
		}
		jv := e.JobOf(it)
		x.Job = &jv
		if it.Plan != "" {
			var p engine.StoredPlan
			if json.Unmarshal([]byte(it.Plan), &p) == nil {
				x.Plan = map[string]any{"explain": p.Explain, "parts": p.Parts, "score_new": p.ScoreNew, "score_cur": p.ScoreCur,
					"arr_score": p.ArrScore, "arr_score_cur": p.ArrScoreCur, "target_size": p.TargetSize, "new_title": p.NewTitle}
			}
		}
		return x
	}
	// files that are really being worked on come first; the ones only waiting in line are counted, not listed
	rows := []row{}
	still := map[string]float64{}
	if len(onTorrent) > 0 {
		still = e.TorrentStill()
	}
	waiting := e.DB.Counts()["queued"] // counted by the database: there can be thousands
	for _, st := range []string{"running", "awaiting_approval"} {
		for _, it := range e.DB.ItemsWithStatus(st) {
			if onTorrent[it.Key] { // there can be many: only what their line in the list needs
				x := mk(it, false)
				x.Torrent, x.Still = true, still[it.Key]
				jv := e.JobOf(it)
				x.Job = &jv
				rows = append(rows, x)
				continue
			}
			rows = append(rows, mk(it, true))
		}
	}
	// what is prepared, what is worked on and what waits for a torrent are three lists: a film is new in each one
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Stage < rows[j].Stage }) // (finalize, prepare, process: the furthest ones first when all are new)
	inPlace(&s.places, rows, func(x row) string {
		switch {
		case x.Torrent:
			return "torrent|" + x.Key
		case x.Stage == "prepare":
			return "prepare|" + x.Key
		}
		return x.Key
	}, time.Now())
	next := []row{}
	upNext, _ := st0["next"].([]string)
	for _, k := range upNext { // the preparation queue
		if it := e.DB.GetItem(k); it != nil {
			next = append(next, mk(*it, false))
		}
	}
	st := st0 // the same picture for the whole answer (and asked for once)
	st["preflight"] = e.PreflightView()
	cfg := s.Cfg.Get()
	ready := []row{}
	for _, it := range e.DB.ReadyItems() {
		if len(ready) < 14 {
			ready = append(ready, mk(it, false))
		}
	}
	recent := []row{}
	for _, oc := range []string{"applied", "failed"} {
		_, chs := e.DB.Changes(oc, "", 4, 0)
		for _, ch := range chs {
			x := row{Key: ch.Key, Title: ch.Title, Status: oc, Times: e.DB.StageTimes(ch.Key)}
			x.Chips = map[string]any{"ts": ch.TS, "video": ch.VideoAfter, "audio": ch.AudioAfter, "added": ch.Added, "before": ch.SizeBefore, "after": ch.SizeAfter, "note": ch.Note}
			recent = append(recent, x)
		}
	}
	sort.Slice(recent, func(i, j int) bool { return recent[i].Chips["ts"].(float64) > recent[j].Chips["ts"].(float64) })
	writeJSON(w, 200, map[string]any{"library": e.LibraryWorks(), "worker": st, "jobs": rows, "next": next, "ready": ready, "recent": recent,
		"mode": config.Str(cfg, "mode"), "auto_search": config.Bool(cfg, "auto_search"),
		"confirmed": config.Bool(cfg, "search_confirmed"), "order": config.Str(cfg, "search_order"), "priority": config.Str(cfg, "search_priority"), "waiting": waiting})
}

// The files that need a hand, grouped by the kind of problem, with the buttons that fit each kind.
func (s *Server) getTofix(w http.ResponseWriter, r *http.Request) {
	e := s.Engine
	type fx struct {
		Key   string `json:"key"`
		Title string `json:"title"`
		Note  string `json:"note"`
		Tries int    `json:"tries"`
	}
	type group struct {
		Kind    string   `json:"kind"`
		Actions []string `json:"actions"`
		Auto    bool     `json:"auto"`
		Count   int      `json:"count"`
		Items   []fx     `json:"items"`
	}
	by := map[string]*group{}
	order := []string{}
	for _, it := range e.DB.ListItems() {
		f := engine.Classify(it.Status, it.Note)
		if f == nil {
			continue
		}
		g := by[f.Kind]
		if g == nil {
			g = &group{Kind: f.Kind, Actions: f.Actions, Auto: f.Auto, Items: []fx{}}
			by[f.Kind] = g
			order = append(order, f.Kind)
		}
		g.Count++
		if len(g.Items) < 30 {
			g.Items = append(g.Items, fx{it.Key, it.Title, it.Note, it.FailCount})
		}
	}
	out := []*group{}
	for _, k := range order {
		out = append(out, by[k])
	}
	writeJSON(w, 200, out)
}

// getEngineLogs answers GET /api/engine/logs.
func (s *Server) getEngineLogs(w http.ResponseWriter, r *http.Request) {
	e := s.Engine
	after, _ := strconv.Atoi(r.URL.Query().Get("after"))
	lim, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if lim <= 0 || lim > 300 {
		lim = 300
	}
	writeJSON(w, 200, e.DB.Logs("", after, lim))
}

// unreadable lists the files Audiograft could not read and what Radarr/Sonarr say about them:
// missing (gone from the disk: the Radarr/Sonarr record is stale), arr_reads (Radarr/Sonarr read it: kept), both (neither
// can read it), arr_unknown (Radarr/Sonarr could not be asked). With del, another version is looked for to replace those
// that are "both" (nothing is deleted before it is ready), and Radarr/Sonarr look again at the "missing" ones.
func (s *Server) unreadable(e *engine.Ctx, keys []string, del bool) []map[string]any {
	cfg := e.Config()
	want := map[string]bool{}
	for _, k := range keys {
		want[k] = true
	}
	page, err := s.Store.Page("all", "error", "", 0, 2000)
	out := []map[string]any{}
	if err != nil {
		return out
	}
	for _, en := range page.Items {
		if del && !want[en.Key] {
			continue
		}
		local := engine.LocalPath(cfg, en.Path, "arr")
		_, statErr := os.Stat(local)
		status := "arr_unknown"
		rec, aerr := e.Arr(en.App).FileRecordOf(en.Item)
		switch {
		case aerr != nil:
		case !rec.Exists:
			status = "gone_everywhere"
		case statErr != nil:
			status = "missing" // for Audiograft only: a folder that is not mounted looks the same
		case rec.ReadsIt || !rec.SameName(en.Path):
			status = "arr_reads" // or it has another file since: the one listed here is not theirs any more
		default:
			status = "both"
		}
		row := map[string]any{"key": en.Key, "title": en.Title, "path": en.Path, "error": en.Error, "status": status}
		if del {
			switch status {
			case "gone_everywhere":
				e.DB.DeleteItem(en.Key)
				row["done"] = "forgotten"
			case "missing":
				// never a deletion: Radarr/Sonarr may see the file perfectly. They look again, and forget it by themselves
				// when it is really gone.
				if _, err := e.Arr(en.App).Rescan(en.Item); err != nil {
					row["done"] = "failed: " + err.Error()
				} else {
					row["done"] = "rescan"
				}
			case "both":
				if _, err := media.Probe(local, media.Options{}); err == nil { // a last look: it can be read now
					row["done"] = "kept"
				} else if err := e.AskReplacement(en.Key, "unreadable", "Nobody can read this file: another version is looked for; this one stays until the new one is ready"); err != nil {
					row["done"] = "failed: " + err.Error()
				} else {
					row["done"] = "asked"
				}
			default:
				row["done"] = "kept"
			}
		}
		out = append(out, row)
	}
	return out
}

// kept remembers answers that are costly to work out, for a short while.
type kept struct {
	mu   sync.Mutex
	at   map[string]time.Time
	data map[string]any
}

func (k *kept) get(key string, age time.Duration) (any, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if t, ok := k.at[key]; ok && time.Since(t) < age {
		return k.data[key], true
	}
	return nil, false
}

func (k *kept) put(key string, v any) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.at == nil || len(k.at) > 100 { // the question comes from the browser: never grow without end
		k.at, k.data = map[string]time.Time{}, map[string]any{}
	}
	k.at[key], k.data[key] = time.Now(), v
}
