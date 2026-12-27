package engine

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// The doctor watches Audiograft while it runs: it groups what fails by cause, says what is probably behind each cause
// and what to try, and keeps a short journal. Its report is plain text meant to be pasted into a chat with Claude.

// Finding is one problem the doctor found.
type Finding struct {
	ID         string   `json:"id"`
	Severity   string   `json:"severity"` // high | medium | low
	Title      string   `json:"title"`
	Count      int      `json:"count"`
	Recent     int      `json:"recent"` // in the last 24 hours
	LastHour   int      `json:"last_hour"`
	Hypotheses []string `json:"hypotheses"`
	TryFirst   []string `json:"try_first"`
	Examples   []string `json:"examples"`
	Files      int      `json:"files"`            // different files
	Healed     int      `json:"healed"`           // among them, those that are fine since
	Tried      string   `json:"tried,omitempty"`  // the remedies that were tried, with their successes
	Wave       bool     `json:"wave,omitempty"`   // many files at once, right now
	Advice     bool     `json:"advice,omitempty"` // about the other programs, not about a file (counsel.go)
}

// DoctorReport is everything the doctor knows at one moment.
type DoctorReport struct {
	At       float64        `json:"at"`
	Status   map[string]int `json:"status"`
	Results  map[string]int `json:"results"`
	FailRate float64        `json:"fail_rate"` // failed / (applied + failed)
	// the same over the last 24 hours: the figure over 7 days keeps the failures of versions that are long fixed
	FailRate24 float64    `json:"fail_rate_24h"`
	Applied24  int        `json:"applied_24h"`
	Failed24   int        `json:"failed_24h"`
	Findings   []Finding  `json:"findings"`
	Slowest    []string   `json:"slowest"`
	Flagged    []Flagged  `json:"flagged,omitempty"`
	Forensics  []Forensic `json:"forensics,omitempty"`
}

type signature struct {
	id         string
	severity   string
	title      string
	re         *regexp.Regexp
	hypotheses []string
	tryFirst   []string
}

var signatures = []signature{
	{"sab_gone", "high", "SABnzbd threw the download away (not found in SABnzbd)", regexp.MustCompile(`not found in SABnzbd`),
		[]string{"SABnzbd's duplicate detection refuses a release whose name it already has (in its queue or history), often because the first copy of the same release was downloaded a moment ago.",
			"The job was deleted by hand in SABnzbd, or SABnzbd was restarted."},
		[]string{"SABnzbd > Config > Switches > “Detect Duplicate Downloads”: set it to Off, or remove the same names from the history of SABnzbd.", "Update Audiograft: it no longer tries the same release again from another indexer after this."}},
	{"verify_kept", "high", "Verification: a track that was kept has “changed”", regexp.MustCompile(`kept track \d+ changed`),
		[]string{"The check looked at the wrong track of the new file (the plan reorders the sound, e.g. French first), not a real change.",
			"Fixed in the recent versions; if it still happens, mkvmerge did not write the tracks in the order of the plan."},
		[]string{"Update, then use 'Retry the failures' (Media library > Actions).", "If it persists: copy one failure's full note and the plan's order."}},
	{"verify_added", "high", "Verification: an added lossless track “became” lossy", regexp.MustCompile(`added track .* became `),
		[]string{"Same cause as above (checking the wrong position), unless the donor really only holds a lossy track.",
			"Atmos / DTS:X carried inside a core + extension: ffprobe may report only the core."},
		[]string{"Update, then retry the failures.", "If it persists on a file, look at the donor's real tracks (History > card > Why)."}},
	{"verify_count", "high", "Verification: wrong number of audio tracks", regexp.MustCompile(`expected \d+ audio tracks`),
		[]string{"mkvmerge dropped or duplicated a track, or the donor file has fewer audio tracks than ffprobe listed."},
		[]string{"Check that mkvmerge is the same version as the one that wrote the plan.", "Retry once; if it repeats, blame the donor release."}},
	{"verify_video", "high", "Verification: video data differs", regexp.MustCompile(`video data is not identical|video properties changed`),
		[]string{"The base file was changed while the plan was built, or a Dolby Vision / HDR10+ layer was altered by the muxer."},
		[]string{"Do not touch the file during the work; retry."}},
	{"verify_sync", "medium", "Verification: sound out of sync", regexp.MustCompile(`(?i)aligned|sync|offset`),
		[]string{"The donor is another cut or frame rate (PAL speed-up, extra logos at the start).", "The sync tolerance may be too strict for long films."},
		[]string{"Raise 'Sync difference allowed' a little (Settings > After the download), or leave it: the file is rightly refused."}},
	{"verify_other", "medium", "Verification failed for another reason", regexp.MustCompile(`verification failed`), nil, nil},
	{"path_finished", "high", "Audiograft cannot see the finished download folder", regexp.MustCompile(`cannot see the finished folder`),
		[]string{"The path SABnzbd reports is not the path Audiograft sees (path mapping).", "SABnzbd (or something else) removed or moved the folder before Audiograft used it.", "A cleanup removed a download that was still needed."},
		[]string{"Settings > Folders and access: check the translation of the SABnzbd folder, and that /downloads is mounted in both containers.", "Health and tools > Check the folders."}},
	{"path_stat", "high", "A downloaded file is missing on disk (stat: no such file)", regexp.MustCompile(`stat /.*no such file`),
		[]string{"The folder name has spaces, commas or dots that SABnzbd changed when finishing, so the stored name no longer exists.", "The download was cleaned up while the file still needed it."},
		[]string{"Look in the download folder to see how SABnzbd renamed it.", "If names with spaces or commas always fail, the folder lookup must be made tolerant to them."}},
	{"mkv_unreadable", "medium", "mkvmerge cannot read the downloaded file", regexp.MustCompile(`mkvmerge: unreadable answer|mkvmerge cannot read`),
		[]string{"The download is incomplete or damaged (repair/unpack not finished).", "The container is not Matroska-readable by mkvmerge (some MP4/AV1 web rips).", "The file was deleted while being read."},
		[]string{"Check that SABnzbd has finished its work on the download (no “Repairing” left).", "If these are AV1 web rips: prefer other releases."}},
	{"ffprobe", "medium", "ffprobe could not read a file", regexp.MustCompile(`ffprobe failed`),
		[]string{"Damaged or unfinished file, or an unusual container."}, []string{"Health and tools > Unreadable files."}},
	{"clients_failed", "high", "Downloads failed many times in a row", regexp.MustCompile(`downloads failed in a row`),
		[]string{"SABnzbd cannot get the articles (provider retention or limit, missing articles, many DMCA'd posts).", "The indexers give NZBs that the Usenet provider no longer has.", "SABnzbd is paused, or its drive is full."},
		[]string{"Open SABnzbd > History and read the reasons (usually “not enough blocks” or “unpack failed”).", "Check the free space of the download folder.", "Try other indexers or a second Usenet provider."}},
	{"changed", "low", "The file changed since the plan was made", regexp.MustCompile(`changed since the plan`),
		[]string{"Radarr/Sonarr (or you) renamed or replaced the file while Audiograft was working on it."}, []string{"It retries by itself."}},
	{"space", "high", "Not enough disk space", regexp.MustCompile(`(?i)disk space|no space|not enough space`),
		[]string{"The download or working folder is nearly full."}, []string{"Free space; the janitor frees old downloads after 2 hours."}},
	{"no_source", "low", "No version found", regexp.MustCompile(`(?i)no source|nothing found|no release`), nil, nil},
}

var numRe = regexp.MustCompile(`\d+`)
var pathRe = regexp.MustCompile(`/[^\s]+`)
var quoteRe = regexp.MustCompile(`'[^']*'`)

func signatureOf(note string) (signature, bool) {
	for _, s := range signatures {
		if s.re.MatchString(note) {
			return s, true
		}
	}
	return signature{}, false
}

// genericKey turns a note into a short key that many different files share.
func genericKey(note string) string {
	n := quoteRe.ReplaceAllString(note, "'…'")
	n = pathRe.ReplaceAllString(n, "<path>")
	n = numRe.ReplaceAllString(n, "N")
	if len(n) > 70 { // cut between two parts of the sentence, so that the page can still say it in its language
		n = strings.ToValidUTF8(n[:70], "")
		if i := max(strings.LastIndex(n, ", "), strings.LastIndex(n, ": "), strings.LastIndex(n, " | ")); i > 25 {
			n = n[:i]
		}
	}
	return strings.TrimSpace(n)
}

// lastDays keeps the lines of the last days only (what older versions of the program did says nothing any more), and
// counts by file: one file that is tried five times is one problem, and none once it succeeded.
func lastDays(fails, wins []Change, days float64) (f []Change, bad map[string]bool, w []Change, good map[string]bool) {
	recent := func(l []Change) (out []Change, keys map[string]bool) {
		keys = map[string]bool{}
		for _, ch := range l {
			if Now()-ch.TS < days*86400 {
				out = append(out, ch)
				keys[ch.Key] = true
			}
		}
		return out, keys
	}
	f, bad = recent(fails)
	w, good = recent(wins)
	for k := range good {
		delete(bad, k)
	}
	return f, bad, w, good
}

// failedFiles counts the files that failed and did not succeed since, and all those that were worked on.
func (c *Ctx) failedFiles(days float64) (bad, all int) {
	_, fails := c.DB.Changes("failed", "", 3000, 0)
	_, wins := c.DB.Changes("applied", "", 3000, 0)
	_, b, _, g := lastDays(fails, wins, days)
	return len(b), len(b) + len(g)
}

// Diagnose reads the state and the History and returns what looks wrong, the most urgent first.
func (c *Ctx) Diagnose() DoctorReport {
	now := Now()
	rep := DoctorReport{At: now, Status: map[string]int{}, Findings: []Finding{}} // never null: the page counts them
	for _, it := range c.DB.ListItems() {
		rep.Status[it.Status]++
	}
	rep.Results = c.DB.ChangeCounts()
	_, fails := c.DB.Changes("failed", "", 3000, 0)
	_, wins := c.DB.Changes("applied", "", 3000, 0)
	fails, badFiles, wins, goodFiles := lastDays(fails, wins, 7)
	_ = wins
	if n := len(goodFiles) + len(badFiles); n > 0 {
		rep.FailRate = float64(len(badFiles)) / float64(n)
	}
	for _, ch := range fails {
		if now-ch.TS < 86400 {
			rep.Failed24++
		}
	}
	for _, ch := range wins {
		if now-ch.TS < 86400 {
			rep.Applied24++
		}
	}
	if t := rep.Applied24 + rep.Failed24; t > 0 {
		rep.FailRate24 = float64(rep.Failed24) / float64(t)
	}
	type agg struct {
		sig      signature
		n, day   int
		hour     int
		examples []string
		files    map[string]float64 // each file, with its last failure of this kind
	}
	by := map[string]*agg{}
	// cause and effect: a "cannot see the folder" failure that follows, for the same file, a removal by the disk cleanup
	hist := map[string][]HistoryLine{}
	janitor, janitorDay := 0, 0
	var janitorEx []string
	for _, ch := range fails {
		if sg, ok := signatureOf(ch.Note); ok && (sg.id == "path_finished" || sg.id == "path_stat") {
			h, seen := hist[ch.Key]
			if !seen {
				h = c.DB.History(ch.Key, 200)
				hist[ch.Key] = h
			}
			for _, e := range h {
				if e.Event == "download_removed" && strings.Contains(e.Detail, "by janitor") && e.TS <= ch.TS && ch.TS-e.TS < 86400 {
					janitor++
					if now-ch.TS < 86400 {
						janitorDay++
					}
					if len(janitorEx) < 3 {
						janitorEx = append(janitorEx, fmt.Sprintf("%s: the cleanup removed a download %.0f min before the failure (%s)", ch.Title, (ch.TS-e.TS)/60, short(e.Detail, 90)))
					}
					break
				}
			}
		}
	}
	if janitor > 0 {
		rep.Findings = append(rep.Findings, Finding{ID: "janitor_cause", Severity: "high", Title: "The disk cleanup removed a download the file still needed",
			Count: janitor, Recent: janitorDay, Examples: janitorEx,
			Hypotheses: []string{"These failures follow, for the same file, a removal by the janitor: it judged the download a leftover while the work still used it."},
			TryFirst:   []string{"Update to the version that keeps what a running job holds, then retry the failures."}})
	}
	for _, ch := range fails {
		note := strings.ReplaceAll(ch.Note, "\\n", " ")
		sg, ok := signatureOf(note)
		id := sg.id
		if !ok {
			id = "other:" + genericKey(note)
			sg = signature{id: id, severity: "medium", title: "Other failure: " + genericKey(note)}
		}
		a := by[id]
		if a == nil {
			a = &agg{sig: sg, files: map[string]float64{}}
			by[id] = a
		}
		a.n++
		a.files[ch.Key] = max(a.files[ch.Key], ch.TS)
		if now-ch.TS < 86400 {
			a.day++
		}
		if now-ch.TS < 3600 {
			a.hour++
		}
		if len(a.examples) < 3 {
			a.examples = append(a.examples, fmt.Sprintf("%s: %.220s", ch.Title, note))
		}
	}
	lastGood, fine, wave := map[string]float64{}, map[string]bool{}, map[string]bool{}
	for _, ch := range wins {
		lastGood[ch.Key] = max(lastGood[ch.Key], ch.TS)
	}
	for _, it := range c.DB.ItemsWithStatus("up_to_date", "done") {
		fine[it.Key] = true
	}
	for _, x := range c.Waves() {
		wave[x.Class] = true
	}
	scores := c.remedyScores()
	for id, a := range by {
		healed := 0
		for k, ts := range a.files {
			if fine[k] || lastGood[k] > ts {
				healed++
			}
		}
		rep.Findings = append(rep.Findings, Finding{ID: a.sig.id, Severity: a.sig.severity, Title: a.sig.title, Count: a.n, Recent: a.day,
			LastHour: a.hour, Hypotheses: a.sig.hypotheses, TryFirst: a.sig.tryFirst, Examples: a.examples,
			Files: len(a.files), Healed: healed, Tried: remedyText(scores[id]), Wave: wave[id]})
	}
	// files that keep failing: the same file again and again
	loops := 0
	for _, it := range c.DB.ListItems() {
		if it.FailCount >= 5 {
			loops++
		}
	}
	if loops > 0 {
		rep.Findings = append(rep.Findings, Finding{ID: "loops", Severity: "medium", Title: "Files that failed 5 times or more", Count: loops, Recent: loops,
			Hypotheses: []string{"The same release is chosen again and again, or a cause that does not go away by itself (path, space, damaged donor)."},
			TryFirst:   []string{"Look at one of them in History > card > Why, then at the first cause above."}})
	}
	rep.Findings = append(rep.Findings, c.Advices()...)
	rank := map[string]int{"high": 0, "medium": 1, "low": 2}
	sort.SliceStable(rep.Findings, func(i, j int) bool {
		a, b := rep.Findings[i], rep.Findings[j]
		if rank[a.Severity] != rank[b.Severity] {
			return rank[a.Severity] < rank[b.Severity]
		}
		return a.Count > b.Count
	})
	tm := c.DB.Timings()
	sort.SliceStable(tm, func(i, j int) bool { return avgT(tm[i]) > avgT(tm[j]) })
	for i, t := range tm {
		if i >= 4 || t.N == 0 {
			break
		}
		rep.Slowest = append(rep.Slowest, fmt.Sprintf("%s: %.0f s on average (%d times, longest %.0f s)", t.Phase, avgT(t), t.N, t.Max))
	}
	rep.Flagged = c.FlaggedList()
	rep.Forensics = c.Forensics()
	return rep
}

func avgT(t Timing) float64 {
	if t.N == 0 {
		return 0
	}
	return t.Total / float64(t.N)
}

// Text writes the report the way it is pasted into a chat with Claude.
func (r DoctorReport) Text(version string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "AUDIOGRAFT DOCTOR REPORT (version %s)\n", version)
	fmt.Fprintf(&b, "files by status: %v\nresults so far: %v (files that failed and did not succeed since, last 7 days: %.0f%%)\n", r.Status, r.Results, r.FailRate*100)
	fmt.Fprintf(&b, "last 24 hours: %d applied, %d failed (failure rate %.0f%%)\n", r.Applied24, r.Failed24, r.FailRate24*100)
	if r.Applied24+r.Failed24 >= 10 && r.FailRate24 > 0.5 {
		b.WriteString("More than half of the RECENT results are failures: fix the biggest cause below first, then retry the failures.\n")
	} else if r.FailRate > 0.5 {
		b.WriteString("The figure over 7 days is high, but it keeps failures of older versions: look at the 'last 24h' and 'last hour' columns below, a cause that shows 0 there is already fixed; just retry the failures.\n")
	}
	b.WriteString("\nFINDINGS, most urgent first (count = last 7 days / last 24h / last hour):\n")
	if len(r.Findings) == 0 {
		b.WriteString("none\n")
	}
	for i, f := range r.Findings {
		fmt.Fprintf(&b, "\n%d. [%s] %s — %d / %d / %d\n", i+1, f.Severity, f.Title, f.Count, f.Recent, f.LastHour)
		if f.Files > 0 {
			fmt.Fprintf(&b, "   %d files, %d of them fine since", f.Files, f.Healed)
			if f.Tried != "" {
				fmt.Fprintf(&b, "; remedies (successes/tries): %s", f.Tried)
			}
			if f.Wave {
				b.WriteString("; MANY FILES AT ONCE RIGHT NOW")
			}
			b.WriteString("\n")
		}
		for _, h := range f.Hypotheses {
			fmt.Fprintf(&b, "   probable cause: %s\n", h)
		}
		for _, t := range f.TryFirst {
			fmt.Fprintf(&b, "   try: %s\n", t)
		}
		for _, e := range f.Examples {
			fmt.Fprintf(&b, "   e.g. %s\n", e)
		}
	}
	if len(r.Flagged) > 0 {
		b.WriteString("\nFILES THE USER PUT IN THE REPORT:\n")
		for _, f := range r.Flagged {
			fmt.Fprintf(&b, "- %s: %s\n", f.Title, strings.ReplaceAll(f.Note, "\n", " "))
		}
	}
	b.WriteString(ForensicsText(r.Forensics))
	if len(r.Slowest) > 0 {
		b.WriteString("\nSLOWEST STEPS:\n")
		for _, s := range r.Slowest {
			fmt.Fprintf(&b, "- %s\n", s)
		}
	}
	return b.String()
}

// doctorTick keeps a short journal: one line each time the biggest problems change.
func (c *Ctx) doctorTick() {
	rep := c.Diagnose()
	var top []string
	for i, f := range rep.Findings {
		if i >= 3 {
			break
		}
		top = append(top, fmt.Sprintf("%s=%d(24h:%d)", f.ID, f.Count, f.Recent))
	}
	line := fmt.Sprintf("failure rate over 7 days %.0f%% (24h: %.0f%%); %s", rep.FailRate*100, rep.FailRate24*100, strings.Join(top, ", "))
	var j []string
	c.DB.KVGet("doctor_journal", &j)
	if len(j) > 0 && strings.HasSuffix(j[len(j)-1], line) {
		return
	}
	j = append(j, time.Now().Format("2006-01-02 15:04")+" "+line)
	if len(j) > 60 {
		j = j[len(j)-60:]
	}
	c.DB.KVSet("doctor_journal", j)
}

// DoctorJournal is the short journal, oldest first.
func (c *Ctx) DoctorJournal() []string {
	var j []string
	c.DB.KVGet("doctor_journal", &j)
	return j
}
