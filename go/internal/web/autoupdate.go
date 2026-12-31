package web

import (
	"fmt"
	"sync/atomic"
	"time"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/engine"
	"github.com/flipou83/audiograft/internal/selfupdate"
)

// Automatic update: when GitHub publishes a new build, nothing new is started, the files being worked on finish, then the
// new program is installed, the software restarts by itself and picks its work up where it was (the queue is kept in the
// database). The page is not needed: putting the new version on GitHub is enough.

var autoState atomic.Value // string shown on the page while an update is waiting

// AutoState is "" when nothing is happening, otherwise what the automatic update is doing.
func AutoState() string {
	if v, ok := autoState.Load().(string); ok {
		return v
	}
	return ""
}

// AutoUpdateOn says whether the program may update by itself.
func AutoUpdateOn(cfg config.Map) bool { return config.At(cfg, "update.auto") != false }

func autoEveryMinutes(cfg config.Map) int {
	n := config.Int(cfg, "update.check_minutes")
	if n < 10 {
		n = 30
	}
	return n
}

// autoFailed is the last build that could not be installed (only used by the watcher).
var autoFailed struct {
	version string
	times   int
	until   time.Time
}

const autoMaxWait = 12 * time.Hour

// StartAutoUpdate starts the watcher. w can be nil (nothing to wait for).
func (s *Server) StartAutoUpdate(w *engine.Worker) {
	go func() {
		time.Sleep(3 * time.Minute) // let the start-up finish first
		for {
			cfg := s.Cfg.Get()
			wait := time.Duration(autoEveryMinutes(cfg)) * time.Minute
			if AutoUpdateOn(cfg) {
				if s.autoUpdateOnce(w) {
					return // restarting
				}
			}
			time.Sleep(wait)
		}
	}()
}

func (s *Server) logUpdate(msg string, level ...string) {
	if s.Engine != nil {
		s.Engine.Log("update", msg, level...)
	}
}

// newBuild is the published build that may be installed without asking ("" = none).
func newBuild() string {
	info := selfupdate.Check(Version, ConfigDir)
	switch {
	case info.Error != "" || !info.Newer:
		return ""
	case info.Published == selfupdate.AutoTried(ConfigDir): // already installed once by the automatic update: no loop if the version name does not match
		return ""
	case info.Published == selfupdate.Refused(ConfigDir): // it kept stopping
		return ""
	}
	return info.Published
}

// autoUpdateOnce looks for a new build and, when there is one, installs it once the work is quiet. It returns true when
// the program is about to restart.
func (s *Server) autoUpdateOnce(w *engine.Worker) bool {
	published := newBuild()
	if published == "" {
		return false
	}
	if autoFailed.version == published && time.Now().Before(autoFailed.until) {
		return false // this build could not be installed a while ago: the work must not stop for it every hour
	}
	s.logUpdate(fmt.Sprintf("A new version is published (%s, running %s): the running files finish, then it installs by itself", published, Version))
	autoState.Store("An update is waiting for the running files to finish")
	defer autoState.Store("")
	if w != nil {
		w.SetDraining(true)
	}
	release := func() {
		if w != nil {
			w.SetDraining(false)
		}
	}
	deadline := time.Now().Add(autoMaxWait)
	calm, onlyDl, still, frozen := 0, 0, 0, false
	for {
		if !AutoUpdateOn(s.Cfg.Get()) {
			release()
			return false
		}
		quiet := (w == nil || w.NothingRunning()) && (s.Engine == nil || !s.Engine.FinalizeRunning())
		if quiet {
			calm++
		} else {
			calm = 0
		}
		// Only downloads are running: no need to wait for them to end. SABnzbd is paused, the update is installed, and
		// SABnzbd starts again after the restart.
		if w != nil && s.Engine != nil && !quiet && w.OnlyDownloading() {
			onlyDl++
		} else {
			onlyDl = 0
		}
		if onlyDl >= 2 && s.Engine != nil {
			s.Engine.PauseSabForUpdate()
			s.logUpdate("Only downloads were running: the update starts now, the downloads go on after the restart")
			break
		}
		if w != nil && w.Frozen() {
			still++
		} else {
			still = 0
		}
		if still >= 15 { // 5 minutes in a row (one that has just begun may show an old clock): waiting longer would block everything for ever
			frozen = true
			s.logUpdate("An assembly has not moved for 2 hours: it is dropped, the update is installed and the file is assembled again later (the original is untouched)", "warn")
			break
		}
		if calm >= 2 || time.Now().After(deadline) && (s.Engine == nil || !s.Engine.FinalizeRunning()) {
			break // quiet twice in a row, 20 s apart: nothing slipped in between
		}
		time.Sleep(20 * time.Second)
	}
	if !updMu.TryLock() { // the button of the page is installing one
		if s.Engine != nil {
			go s.Engine.ResumeSabAfterUpdate()
		}
		release()
		return false
	}
	defer updMu.Unlock()
	v, err := selfupdate.Install(ConfigDir, BuiltIn)
	if err != nil {
		s.logUpdate("The automatic update failed, nothing was changed: "+err.Error(), "error")
		if s.Engine != nil {
			s.Engine.ResumeSabAfterUpdate()
		}
		release()
		if autoFailed.version != published {
			autoFailed.version, autoFailed.times = published, 0
		}
		autoFailed.times++
		autoFailed.until = time.Now().Add(time.Hour * time.Duration(min(24, 1<<autoFailed.times))) // 2 h, 4 h, 8 h... then once a day
		return false
	}
	selfupdate.SetAutoTried(ConfigDir, published)
	for end := time.Now().Add(3 * time.Hour); !frozen && s.Engine != nil && s.Engine.FinalizeRunning() && time.Now().Before(end); {
		time.Sleep(5 * time.Second) // a download that ended during the installation may have started an assembly
	}
	s.logUpdate("Updated to " + v + ": restarting, the work resumes by itself")
	autoState.Store("Restarting after the update")
	selfupdate.Restart(2 * time.Second)
	time.Sleep(time.Minute) // the restart replaces this process
	return true
}
