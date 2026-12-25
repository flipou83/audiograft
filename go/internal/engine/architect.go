//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/planner"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/flipou83/audiograft/internal/config"
)

// The architect looks at the whole software, not only at what failed: your settings against each other, against what
// Radarr/Sonarr hold, what you asked for against what was done, and what is likely to go wrong soon. Every finding says
// what was seen, why it matters and what is proposed; some carry a ready setting change that you apply with one click.
// It only reads (and applies a proposed setting when you ask): it never changes anything by itself.

// AuditFix is a setting change proposed by a finding.
type AuditFix struct {
	Path  string `json:"path"` // dotted path in the settings
	Value any    `json:"value"`
	Label string `json:"label"`
}

// AuditFinding is one thing the architect has to say.
type AuditFinding struct {
	ID       string    `json:"id"`
	Category string    `json:"category"` // config | radarr | intent | risk | speed
	Severity string    `json:"severity"` // high | medium | low | ok
	Title    string    `json:"title"`
	Detail   string    `json:"detail"`
	Proposal string    `json:"proposal,omitempty"`
	Count    int       `json:"count,omitempty"`
	Fix      *AuditFix `json:"fix,omitempty"`
	Names    []string  `json:"names,omitempty"` // the films it is about
}

// AuditReport is the architect's whole answer.
type AuditReport struct {
	At       float64        `json:"at"`
	Checked  int            `json:"checked"` // how many checks were made
	Findings []AuditFinding `json:"findings"`
}

// unwantedLanguageItems are the files whose sound holds languages that were not asked for.
func (c *Ctx) unwantedLanguageItems() []Item {
	var out []Item
	for _, it := range c.DB.ItemsWithStatus("up_to_date", "skipped", "no_source", "failed", "applied") {
		var raw struct {
			Audio []media.AudioTrack `json:"audio"`
		}
		if it.Current == "" || json.Unmarshal([]byte(it.Current), &raw) != nil || len(raw.Audio) == 0 {
			continue
		}
		if len(planner.UnwantedLanguages(c.EffectivePrefs(it), it.OrigLang, raw.Audio)) > 0 {
			out = append(out, it)
		}
	}
	return out
}

// Audit runs every check.
func (c *Ctx) Architect() AuditReport {
	r := AuditReport{At: Now(), Findings: []AuditFinding{}} // never null: the page counts them
	cfg := c.Config()
	add := func(f AuditFinding) { r.Findings = append(r.Findings, f) }
	n := 0
	chk := func() { n++ }

	// ---- 1. the settings against each other
	chk()
	sabOK := config.Bool(cfg, "sabnzbd.enabled") && config.Str(cfg, "sabnzbd.url") != "" && config.Str(cfg, "sabnzbd.api_key") != ""
	qbOK := len(TorrentClients(cfg)) > 0 && (config.Str(cfg, "qbittorrent.username") != "" || config.Str(cfg, "qbittorrent2.username") != "")
	switch pp := config.Str(cfg, "search.protocol_priority"); {
	case pp == "usenet_only" && !sabOK:
		add(AuditFinding{ID: "no_usenet_client", Category: "config", Severity: "high", Title: "Usenet only, but SABnzbd is not set up",
			Detail:   "The setting 'Usenet or torrent' says Usenet only, yet SABnzbd is off or has no address or key: nothing can be downloaded.",
			Proposal: "Settings > Connections > SABnzbd: turn it on and fill in the address and the key, then run Health and tools > Full diagnostic."})
	case pp == "torrent_only" && !qbOK:
		add(AuditFinding{ID: "no_torrent_client", Category: "config", Severity: "high", Title: "Torrents only, but qBittorrent is not set up",
			Detail: "The setting 'Usenet or torrent' says torrents only, yet qBittorrent has no address or user.", Proposal: "Settings > Connections > qBittorrent."})
	case !sabOK && !qbOK:
		add(AuditFinding{ID: "no_client", Category: "config", Severity: "high", Title: "No download client is set up",
			Detail: "Neither SABnzbd nor qBittorrent is usable: Audiograft can plan, but never fetch anything.", Proposal: "Settings: set up one of them."})
	}
	chk()
	for _, app := range []string{"radarr", "sonarr"} {
		if config.Bool(cfg, app+".enabled") && config.Str(cfg, app+".api_key") == "" {
			add(AuditFinding{ID: app + "_nokey", Category: "config", Severity: "high", Title: app + " is on but has no API key",
				Detail: "Its files can neither be read nor refreshed.", Proposal: "Settings > " + app + ": paste the API key."})
		}
	}
	if !config.Bool(cfg, "radarr.enabled") && !config.Bool(cfg, "sonarr.enabled") {
		add(AuditFinding{ID: "no_arr", Category: "config", Severity: "high", Title: "Neither Radarr nor Sonarr is turned on",
			Detail: "Audiograft has no library to work on.", Proposal: "Settings: turn on at least one."})
	}
	chk()
	if sabOK && ownCategory(config.Str(cfg, "sabnzbd.category")) == "" {
		add(AuditFinding{ID: "shared_category", Category: "config", Severity: "high", Title: "SABnzbd category is shared with Radarr/Sonarr",
			Detail:   "The category '" + config.Str(cfg, "sabnzbd.category") + "' is one Radarr/Sonarr may use: the cleanup refuses to touch it, so leftovers pile up, and the two programs could mix their downloads.",
			Proposal: "Use a category of its own, e.g. 'audiograft' (create it in SABnzbd with its own folder).",
			Fix:      &AuditFix{"sabnzbd.category", "audiograft", "Use the category 'audiograft'"}})
	}
	chk()
	rc := config.At(cfg, "preferences.video.remux_cap")
	if m, ok := rc.(map[string]any); ok {
		if m["enabled"] == false {
			add(AuditFinding{ID: "cap_off", Category: "config", Severity: "high", Title: "The video limit against the Remux is turned off",
				Detail:   "Your rule is that the video never goes beyond half of the video bit rate of the Remux. With the limit off, a huge version can be taken.",
				Proposal: "Turn the cap back on.", Fix: &AuditFix{"preferences.video.remux_cap.enabled", true, "Turn the cap on"}})
		} else if p := config.Float(cfg, "preferences.video.remux_cap.percent"); p > 50 {
			add(AuditFinding{ID: "cap_high", Category: "config", Severity: "medium", Title: fmt.Sprintf("The video limit is %.0f %% of the Remux", p),
				Detail: "Above the 50 % you wanted as the ceiling.", Proposal: "Bring it back to 50 %.",
				Fix: &AuditFix{"preferences.video.remux_cap.percent", 50, "Set the cap to 50 %"}})
		}
		if rules, _ := m["rules"].([]any); len(rules) > 0 {
			for _, x := range rules {
				if rm, _ := x.(map[string]any); rm != nil {
					if p, _ := rm["percent"].(float64); p > 50 {
						add(AuditFinding{ID: "cap_rule_high", Category: "config", Severity: "medium", Title: "A cap rule by codec goes above 50 %",
							Detail: "One of your rules by codec allows more than 50 % of the Remux.", Proposal: "Settings > Search and wishes > Video wishes: lower it."})
						break
					}
				}
			}
		}
	}
	chk()
	langs, _ := config.At(cfg, "preferences.audio.languages").([]any)
	rml, _ := config.At(cfg, "preferences.audio.remove_languages").([]any)
	for _, l := range langs {
		for _, x := range rml {
			if l == x {
				add(AuditFinding{ID: "lang_conflict", Category: "config", Severity: "high", Title: fmt.Sprintf("'%v' is both wanted and to be removed", l),
					Detail: "The same language is in 'Languages wanted' and in 'Languages to remove': the two rules fight each other.", Proposal: "Take it out of one of the lists."})
			}
		}
	}
	if len(langs) == 0 {
		add(AuditFinding{ID: "no_languages", Category: "config", Severity: "medium", Title: "No wanted language is set",
			Detail:   "Without a wanted language, the unwanted languages are never taken out and no missing language is looked for.",
			Proposal: "Settings > Search and wishes: write the languages you want (for example eng, fra, original)."})
	}
	chk()
	if config.At(cfg, "after.protect") == "never" || config.At(cfg, "after.protect") == nil {
		add(AuditFinding{ID: "protect_never", Category: "risk", Severity: "medium", Title: "Radarr/Sonarr may replace the files Audiograft builds",
			Detail:   "'Stop Sonarr from replacing the improved file' is set to Never: after a change, Radarr/Sonarr can rate the new file lower than your profile wants, look for an 'upgrade' and download over it.",
			Proposal: "Set it to Automatic (an episode is no longer watched only when its new score would start an upgrade), or lower 'Upgrade until custom format score' in the profile.",
			Fix:      &AuditFix{"after.protect", "auto", "Set it to Automatic"}})
	}
	chk()
	if tdarr := config.Bool(cfg, "tdarr.enabled"); tdarr && config.Str(cfg, "tdarr.library_movies") == "" && config.Str(cfg, "tdarr.library_tv") == "" && config.Str(cfg, "tdarr.library_id") == "" {
		add(AuditFinding{ID: "tdarr_nolib", Category: "config", Severity: "medium", Title: "Tdarr is on but no library is chosen",
			Detail: "Modified files cannot be re-queued in Tdarr.", Proposal: "Settings > Connections > Tdarr: type the identifiers of the movie and series libraries."})
	}
	chk()
	if dirs, _ := config.At(cfg, "after.cleanup_dirs").([]any); len(dirs) > 0 {
		for _, d := range dirs {
			if s, _ := d.(string); s != "" {
				if _, err := os.Stat(s); err != nil {
					add(AuditFinding{ID: "cleanup_dir_missing", Category: "config", Severity: "medium", Title: "A cleanup folder cannot be seen",
						Detail: s + " does not exist for Audiograft.", Proposal: "Check that the folder is mounted in the Audiograft container, or remove it from the list."})
				}
			}
		}
	}

	// ---- 2. what Radarr/Sonarr hold
	items := c.DB.ListItems()
	chk()
	noProf, noScore, unseen, sample := 0, 0, 0, 0
	for _, it := range items {
		if it.ProfileID == 0 {
			noProf++
		}
		if it.ArrScore == nil {
			noScore++
		}
		if sample < 40 {
			sample++
			if _, err := os.Stat(LocalPath(cfg, it.Path, "arr")); err != nil {
				unseen++
			}
		}
	}
	if len(items) > 0 && noProf*5 > len(items) {
		add(AuditFinding{ID: "no_profile", Category: "radarr", Severity: "medium", Title: fmt.Sprintf("%d files have no quality profile", noProf),
			Count: noProf, Detail: "Their Radarr/Sonarr profile was not imported: the minimum score and the profile's rules cannot be applied.",
			Proposal: "Run a new inventory (Scan library) and check the Radarr/Sonarr address and key."})
	}
	if len(items) > 0 && noScore*2 > len(items) {
		add(AuditFinding{ID: "no_scores", Category: "radarr", Severity: "low", Title: fmt.Sprintf("%d files have no Radarr/Sonarr score", noScore),
			Count: noScore, Detail: "The scores are not imported yet, or the scoring copy is stale.", Proposal: "The scores refresh every 24 h; run an inventory to force it."})
	}
	if sample > 5 && unseen*3 > sample {
		add(AuditFinding{ID: "paths_unseen", Category: "radarr", Severity: "high", Title: "Many library files are not visible to Audiograft",
			Count: unseen, Detail: fmt.Sprintf("%d of %d files checked cannot be reached at the path Radarr/Sonarr give: the folder translation is wrong or a folder is not mounted.", unseen, sample),
			Proposal: "Settings > Folders and access: fix the translation of the library folder, then Health and tools > Check the folders."})
	}
	chk()
	adv := make(chan []*Advice, 1)
	go func() { adv <- c.AdviceAll(false) }()
	select {
	case list := <-adv:
		for _, a := range list {
			for _, l := range a.Advice {
				if l.Level == "warn" {
					add(AuditFinding{ID: "profile_" + a.App, Category: "radarr", Severity: "medium", Title: a.App + " profile '" + a.Profile + "' disagrees with your wishes",
						Detail: l.Text, Proposal: "Follow the advice of the Advisor (Health and tools), in the profile of " + a.App + "."})
				}
			}
		}
	case <-time.After(6 * time.Second):
	}

	// ---- 3. what you asked for against what was done
	chk()
	if bad, all := c.failedFiles(7); all >= 30 && float64(bad)/float64(all) > 0.5 { // files, like the Doctor: ten tries of one film are one film
		add(AuditFinding{ID: "fail_rate", Category: "intent", Severity: "high", Title: fmt.Sprintf("%d %% of the files of the last 7 days ended in a failure", bad*100/all),
			Count: bad, Detail: "More files fail than succeed.",
			Proposal: "Read the Doctor's first cause and fix it before anything else, then 'Retry the failures' (Media library > Actions)."})
	}
	chk()
	_, applied := c.DB.Changes("applied", "", 500, 0)
	lowered, pingpong := 0, map[string]int{}
	for _, ch := range applied {
		if ch.ScoreBefore != nil && ch.ScoreAfter != nil && *ch.ScoreAfter < *ch.ScoreBefore {
			lowered++
		}
		pingpong[ch.Key]++
	}
	if lowered > 0 {
		add(AuditFinding{ID: "score_lowered", Category: "intent", Severity: "low", Title: fmt.Sprintf("%d recent changes lowered the Radarr/Sonarr score", lowered),
			Count: lowered, Detail: "Expected when you prefer something the profile does not reward; a risk when the profile's cutoff is above the new score.",
			Proposal: "Check the profile's 'Upgrade until' score, and the setting 'Stop Sonarr from replacing the improved file'."})
	}
	loops := 0
	var often []string
	for key, k := range pingpong {
		if k >= 3 {
			loops++
			if it := c.DB.GetItem(key); it != nil && len(often) < 10 {
				often = append(often, fmt.Sprintf("%s (%d)", it.Title, k))
			}
		}
	}
	sort.Strings(often)
	if loops > 0 {
		add(AuditFinding{ID: "applied_often", Category: "risk", Severity: "high", Title: fmt.Sprintf("%d files were changed 3 times or more", loops),
			Count: loops, Names: often, Detail: "A file changed again and again may be a ping-pong: Radarr/Sonarr download an 'upgrade', Audiograft rebuilds it, and so on.",
			Proposal: "Set 'Stop Sonarr from replacing the improved file' to Automatic, and check 'Upgrades allowed' in the profile."})
	}
	chk()
	if up := c.UpscaledApplied(); len(up) > 0 {
		add(AuditFinding{ID: "upscaled_files", Category: "intent", Severity: "high", Title: fmt.Sprintf("%d files were built from an 'upscale'", len(up)),
			Count: len(up), Detail: "You asked never to use them; they were taken before the exclusion existed.",
			Proposal: "Health and tools > 'upscale': look for a real version (the present one stays until then)."})
	}
	chk()
	if un := c.unwantedLanguageItems(); len(un) > 0 {
		add(AuditFinding{ID: "unwanted_langs", Category: "intent", Severity: "medium", Title: fmt.Sprintf("%d files hold languages you did not ask for", len(un)),
			Count: len(un), Detail: "Their sound still has tracks in other languages.", Proposal: "Media library > Actions > 'Remove the unwanted languages'."})
	}

	// ---- 4. speed
	chk()
	var tq, td float64
	for _, t := range c.DB.Timings() {
		switch t.Phase {
		case "dl:queued":
			tq = t.Total
		case "dl:download":
			td = t.Total
		}
	}
	if tq > 0 && tq > 2*td {
		add(AuditFinding{ID: "queue_wait", Category: "speed", Severity: "medium", Title: "Most of the download time is spent waiting in the downloader's queue",
			Detail:   fmt.Sprintf("Waiting: %.0f h, real transfer: %.0f h. The downloader is busy with other jobs (Radarr/Sonarr downloads included).", tq/3600, td/3600),
			Proposal: "Give Audiograft's category a higher priority in SABnzbd, or pause the other categories while it works."})
	}
	chk()
	if v := config.At(cfg, "queues_auto"); v != nil && v != true {
		add(AuditFinding{ID: "queues_manual", Category: "speed", Severity: "low", Title: "The queues are managed by hand",
			Detail:   "The server can adjust the searches and the buffer by itself so that something is always downloading.",
			Proposal: "Turn on the dynamic queues.", Fix: &AuditFix{"queues_auto", true, "Dynamic queues: on"}})
	}

	// ---- 5. what is about to go wrong
	chk()
	if sabOK {
		if free := c.FreeGB("usenet"); free != nil {
			switch {
			case *free < 50:
				add(AuditFinding{ID: "disk_low", Category: "risk", Severity: "high", Title: fmt.Sprintf("Only %.0f GB free on the download drive", *free),
					Detail: "A single UHD version is 40 to 80 GB: downloads will fail for lack of room.", Proposal: "Free space, or lower the number of download workers."})
			case *free < 200:
				add(AuditFinding{ID: "disk_tight", Category: "risk", Severity: "medium", Title: fmt.Sprintf("%.0f GB free on the download drive", *free),
					Detail: "A few UHD versions at the same time would fill it.", Proposal: "Keep an eye on it; the cleanup frees leftovers after 2 hours."})
			}
		}
	}
	chk()
	stale := 0
	for _, d := range c.DB.DlRows() {
		if !d.IsReleased && Now()-d.Started > 24*3600 {
			if it := c.DB.GetItem(d.ItemKey); it == nil || (it.Status != "running" && it.Status != "queued" && it.Status != "ready" && it.Status != "awaiting_approval") {
				stale++
			}
		}
	}
	if stale > 3 {
		add(AuditFinding{ID: "leftovers", Category: "risk", Severity: "medium", Title: fmt.Sprintf("%d old downloads belong to no file in progress", stale),
			Count: stale, Detail: "They take room and nobody will use them.", Proposal: "Health and tools > Download cleanup (it shows what would go first)."})
	}
	chk()
	due := len(c.DB.ItemsWithStatus("wanted"))
	week := 0
	for _, ch := range applied {
		if Now()-ch.TS < 7*86400 {
			week++
		}
	}
	left := max(c.DB.CheckedSince(Now()-7*86400), c.DB.TreatedSince(Now()-7*86400)) // every file that left the line, improved or found good
	if due > 200 && left > 0 {
		days := float64(due) / (float64(left) / 7)
		add(AuditFinding{ID: "backlog", Category: "speed", Severity: "low", Title: fmt.Sprintf("%d files wait; at the pace of the last week that is about %.0f days", due, days),
			Count: due, Detail: fmt.Sprintf("%d files were treated in 7 days, %d of them improved.", left, week), Proposal: "Raise the download workers if the drive and the connection allow, or change the order of the queue."})
	}
	chk()
	stuck := 0
	for _, it := range c.DB.ItemsWithStatus("running") { // a file waiting in line for days is normal
		if it.Updated > 0 && Now()-it.Updated > 6*3600 {
			stuck++
		}
	}
	if stuck > 0 {
		add(AuditFinding{ID: "stuck", Category: "risk", Severity: "medium", Title: fmt.Sprintf("%d files have shown no progress for over 6 hours", stuck),
			Count: stuck, Detail: "Their step has not changed: a stuck download or a lost job.", Proposal: "Open their card (Activity) and use 'Try again now'."})
	}

	rank := map[string]int{"high": 0, "medium": 1, "low": 2, "ok": 3}
	sort.SliceStable(r.Findings, func(i, j int) bool { return rank[r.Findings[i].Severity] < rank[r.Findings[j].Severity] })
	r.Checked = n
	return r
}

// ApplyAudit applies the setting change that a finding proposes (only those: nothing else can be changed this way).
func (c *Ctx) ApplyAudit(id string) (string, error) {
	for _, f := range c.Architect().Findings {
		if f.ID != id || f.Fix == nil {
			continue
		}
		m := config.Map{}
		cur := m
		parts := strings.Split(f.Fix.Path, ".")
		for i, p := range parts {
			if i == len(parts)-1 {
				cur[p] = f.Fix.Value
			} else {
				nx := config.Map{}
				cur[p] = nx
				cur = nx
			}
		}
		if err := c.Cfg.Update(m); err != nil {
			return "", err
		}
		c.DB.AddHistory("", "audit_fix", f.Fix.Label+" ("+f.Fix.Path+")")
		return f.Fix.Label, nil
	}
	return "", fmt.Errorf("nothing to apply for %q", id)
}

// Text is the audit as plain text, for the report you paste to Claude.
func (r AuditReport) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "ARCHITECT (%d checks, %d findings)\n", r.Checked, len(r.Findings))
	for i, f := range r.Findings {
		fmt.Fprintf(&b, "%d. [%s/%s] %s\n   %s\n", i+1, f.Severity, f.Category, f.Title, f.Detail)
		if len(f.Names) > 0 {
			fmt.Fprintf(&b, "   which: %s\n", strings.Join(f.Names, ", "))
		}
		if f.Proposal != "" {
			fmt.Fprintf(&b, "   proposal: %s\n", f.Proposal)
		}
	}
	return b.String()
}
