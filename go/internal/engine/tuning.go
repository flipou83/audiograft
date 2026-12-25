//go:build cgo

package engine

import (
	"fmt"
	"strings"
	"time"

	"github.com/flipou83/audiograft/internal/config"
)

// tuneState is what the server decided for the lines while "dynamic queues" is on. The numbers in the settings are the
// ceilings; the server moves between a floor and that ceiling, one step at a time, never faster than every 20 seconds.
type tuneState struct {
	prep, ahead, down int // 0 = not decided yet (use the settings)
	last              time.Time
	calmSince         time.Time
	judged            float64 // the download failures up to then have already taken a place away
	why               string
	log               []string
}

// QueuesAuto says whether the server runs the queues by itself (default: yes).
func (w *Worker) QueuesAuto() bool {
	v := config.At(w.c.Config(), "queues_auto")
	return v == nil || v == true
}

func (w *Worker) effPrepare(base int) int {
	if !w.QueuesAuto() {
		return base
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.tune.prep == 0 {
		return base
	}
	return w.tune.prep
}

func (w *Worker) effAhead(base int) int {
	if !w.QueuesAuto() {
		return base
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.tune.ahead == 0 {
		return base
	}
	return w.tune.ahead
}

func (w *Worker) effDownloads() int {
	n := w.concurrency()
	if !w.QueuesAuto() {
		return n
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.tune.down == 0 || w.tune.down > n {
		return n
	}
	return w.tune.down
}

// QueuesView is what the page shows about the dynamic queues.
func (w *Worker) QueuesView() map[string]any {
	w.mu.Lock()
	defer w.mu.Unlock()
	return map[string]any{"auto": w.QueuesAuto(), "prepare": w.tune.prep, "ready_ahead": w.tune.ahead, "downloads": w.tune.down,
		"why": w.tune.why, "log": append([]string(nil), w.tune.log...)}
}

func (w *Worker) tuned(msg string) {
	w.tune.why = msg
	line := time.Now().Format("15:04:05") + " " + msg
	w.tune.log = append(w.tune.log, line)
	if len(w.tune.log) > 12 {
		w.tune.log = w.tune.log[len(w.tune.log)-12:]
	}
}

// tuneQueues is the server's hand on the three lines. The aim: something is always downloading, and nothing piles up.
//
//   - downloads starve (free download slot, nothing prepared) and files are waiting to be searched → more searches at
//     once, and a longer "prepared" buffer;
//   - the prepared buffer is more than two rounds ahead of the downloads → fewer searches (they would go stale and load the indexers);
//   - the processor or the memory is full → fewer searches;
//   - several downloads failed within a few minutes with no success → one download less; one more after 10 calm minutes.
func (w *Worker) tuneQueues(cfg config.Map) {
	if !w.QueuesAuto() || w.Paused() {
		return
	}
	w.mu.Lock()
	if time.Since(w.tune.last) < 20*time.Second {
		w.mu.Unlock()
		return
	}
	w.tune.last = time.Now()
	w.mu.Unlock()

	basePrep := config.Int(cfg, "prepare_workers")
	if basePrep == 0 {
		basePrep = 4
	}
	basePrep = max(1, min(6, basePrep))
	ceilDown := w.concurrency()
	counts := w.c.DB.Counts() // only the numbers are needed, not the files themselves
	ready, due := counts["ready"], counts["wanted"]
	w.mu.Lock()
	nDown, nPrep := 0, 0
	for t := range w.running {
		switch t.Kind {
		case "process":
			nDown++
		case "prepare":
			nPrep++
		}
	}
	for t := range w.queued {
		if t.Kind == "prepare" {
			nPrep++
		}
	}
	prep, ahead, down := w.tune.prep, w.tune.ahead, w.tune.down
	w.mu.Unlock()
	if prep == 0 {
		prep = basePrep
	}
	if down == 0 {
		down = ceilDown
	}
	limit := w.downloadLimit()
	target := max(4, 3*down) // a buffer of about three rounds of downloads
	if ahead == 0 {
		ahead = max(target, 8)
	}
	// the machine itself: a full processor, or a memory nearly used up, is no time to search more
	hot, tight := false, false
	if s := w.c.Server(); s.MemTotal > 0 {
		hot, tight = s.CPU != nil && *s.CPU >= 95, s.MemTotal-s.MemUsed < max(0.5, s.MemTotal*0.06)
	}
	msg := ""
	starving := nDown < limit && ready == 0 // a free download place and nothing prepared for it
	switch {
	case tight && prep > 1:
		prep--
		msg = fmt.Sprintf("the memory is nearly full: searches go down to %d at a time", prep)
	case hot && !starving && prep > 2:
		prep--
		msg = fmt.Sprintf("the processor is full: searches go down to %d at a time", prep)
	case starving && due > 0 && prep < 6:
		prep++
		ahead = min(48, ahead+2)
		msg = fmt.Sprintf("downloads are waiting for files: searches %d at a time, buffer %d", prep, ahead)
	case ready >= ahead && prep > 2:
		prep--
		msg = fmt.Sprintf("enough files are prepared (%d): searches go down to %d at a time", ready, prep)
	case ready > 2*target && ahead > target:
		ahead = max(target, ahead-2)
		msg = fmt.Sprintf("prepared files pile up: buffer reduced to %d", ahead)
	case !starving && !hot && !tight && ready > 0 && ready < target/2 && prep < basePrep:
		prep++
		msg = fmt.Sprintf("buffer is low (%d): searches go up to %d at a time", ready, prep)
	}
	// downloads: slow down when the downloader keeps failing
	_, fails := w.c.DB.Changes("failed", "", 15, 0)
	since := Now() - 15*60 // or the last film that succeeded: the downloader works
	if _, l := w.c.DB.Changes("applied", "", 1, 0); len(l) > 0 {
		since = max(since, l[0].TS)
	}
	recent := 0
	for _, f := range fails {
		if f.TS > max(since, w.tune.judged) && (f.Note != "" && (strings.Contains(f.Note, "download") && !strings.Contains(f.Note, "torrent"))) {
			recent++
		}
	}
	w.mu.Lock()
	switch {
	case recent >= 3 && down > 1:
		down--
		w.tune.calmSince, w.tune.judged = time.Now(), Now()
		msg = fmt.Sprintf("%d download failures in 15 minutes: %d download(s) at a time", recent, down)
	case recent == 0 && down < ceilDown && time.Since(w.tune.calmSince) > 10*time.Minute:
		down++
		w.tune.calmSince = time.Now()
		msg = fmt.Sprintf("downloads are calm again: %d at a time", down)
	}
	w.tune.prep, w.tune.ahead, w.tune.down = prep, ahead, down
	if msg != "" {
		w.tuned(msg)
	} else if w.tune.why == "" {
		w.tune.why = "balanced"
	}
	w.mu.Unlock()
}
