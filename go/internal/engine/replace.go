//go:build cgo

package engine

import (
	"errors"
	"fmt"
	"math"
	"os"

	"github.com/flipou83/audiograft/internal/media"
)

// A replacement asked by hand, for a file nobody can read or one built from an upscale: another version is looked for
// first, and the old file only leaves once the new one is ready and checked (like a damaged file).

const (
	whyUnreadable = "unreadable"
	whyUpscale    = "upscale"
)

var errBusyFile = errors.New("this file is being worked on")

type asked struct {
	ID  string `json:"id"` // the exact file: once it is replaced, the wish is fulfilled
	Why string `json:"why"`
	// for a missing film (see absent.go)
	Mins  int     `json:"mins,omitempty"`  // its announced length
	Place string  `json:"place,omitempty"` // the small file that holds its place
	Made  bool    `json:"made,omitempty"`  // its folder was created for it
	At    float64 `json:"at,omitempty"`
}

// AskReplacement notes the wish and puts the file at the front of the line.
func (c *Ctx) AskReplacement(key, why, note string) error {
	it := c.DB.GetItem(key)
	if it == nil {
		return fmt.Errorf("this file is not known any more")
	}
	if busyStatus(it.Status) {
		return errBusyFile
	}
	fi, err := os.Stat(c.Local(it.Path))
	if err != nil {
		return err
	}
	mtime := float64(fi.ModTime().UnixNano()) / 1e9
	c.DB.KVSet("replace:"+key, asked{ID: careID(fi.Size(), mtime), Why: why})
	c.WantAgain(key, note, F{"size": fi.Size(), "mtime": mtime, "last_names": 0})
	c.DB.AddHistory(key, "replace_asked", note)
	c.Log(key, note)
	if c.Worker != nil {
		c.Worker.SetPinned(append([]string{key}, c.Worker.Pinned()...))
	}
	return nil
}

// replaceAsked is why another version was asked for this very file ("" = it was not).
func (c *Ctx) replaceAsked(it Item) string {
	var a asked
	if !c.DB.KVGet("replace:"+it.Key, &a) || a.ID == "" || a.ID != careID(it.Size, it.MTime) {
		return ""
	}
	return a.Why
}

// readCurrent reads the file of the library. One that cannot be read at all, and whose replacement was asked, is
// described by the length Radarr/Sonarr announce: enough to recognise the film.
func (c *Ctx) readCurrent(item Item, path string, o media.Options) (*media.Info, error) {
	var mi *media.Info
	if !c.isMissing(item) {
		var err error
		if mi, err = media.Probe(path, o); err == nil && (mi.Duration > 0 || !c.unreadable(item)) {
			return mi, nil
		}
		if !c.unreadable(item) {
			return mi, err
		}
	}
	fi, e := os.Stat(path)
	if e != nil {
		return nil, e
	}
	var a asked
	c.DB.KVGet("replace:"+item.Key, &a)
	mins := a.Mins
	if mins == 0 {
		if mins, e = c.Arr(item.App).Runtime(item.Arr()); e != nil {
			return nil, awayOr(capital(item.App), e)
		}
	}
	if mins <= 0 {
		return nil, skipf("no version can be compared: %s does not know the length of this film", capital(item.App))
	}
	return &media.Info{Path: path, Duration: float64(mins) * 60, Approx: true, Size: fi.Size(), ModTime: float64(fi.ModTime().UnixNano()) / 1e9,
		Audio: []media.AudioTrack{}, Video: &media.Video{}}, nil
}

// aboutTheLength compares a version with an announced length, which is only a round number of minutes.
// For an episode it is often the time on the air, with the advertisements: "30 minutes" lasts 21, "60" lasts 42.
func aboutTheLength(announced, real float64) string {
	if announced <= 70*60 && real < announced && real >= 0.62*announced {
		return ""
	}
	if math.Abs(announced-real) > math.Max(180, 0.07*announced) {
		return fmt.Sprintf("durations too different (about %.0f min announced, %.0f min): another cut?", announced/60, real/60)
	}
	return ""
}

// ---- looked at again soon

// lookAgainIn notes that versions were left out only for now: "nothing better" is then not an answer for months.
func (c *Ctx) lookAgainIn(key string, secs float64) {
	c.out.mu.Lock()
	defer c.out.mu.Unlock()
	if c.out.again == nil {
		c.out.again = map[string]float64{}
	}
	if v, ok := c.out.again[key]; !ok || secs < v {
		c.out.again[key] = secs
	}
}

// nothingFound chooses when a file is looked at again after a search without result.
func (c *Ctx) nothingFound(key string) {
	c.out.mu.Lock()
	secs := c.out.again[key]
	delete(c.out.again, key)
	c.out.mu.Unlock()
	it := c.DB.GetItem(key)
	if it == nil {
		return
	}
	if secs == 0 && c.Damaged(*it) {
		secs = 7 * 86400 // a damaged file does not wait for months
	}
	if secs > 0 {
		c.DB.UpdateItem(key, F{"checked": Now() - recheckDays(c.Config())*86400 + secs})
	}
}

// ---- SABnzbd: a job of ours left paused

// heldJob follows a job that SABnzbd keeps paused while its queue runs.
type heldJob struct {
	since float64
	tries int
}

var heldFor = 3600.0 // a job left paused is started again after an hour

const heldTries = 3 // SABnzbd pauses it again each time (a password, usually): another version is used

// resume does what is needed at each look; an error means that the version is given up.
func (h *heldJob) resume(c *Ctx, key string, d Handle, held bool) error {
	switch {
	case !held:
		h.since = 0
	case h.since == 0:
		h.since = Now()
	case Now()-h.since >= heldFor:
		h.since = 0
		if h.tries++; h.tries > heldTries {
			return dlErr("%s keeps pausing this download", c.LoaderName(d.Client))
		}
		if err := c.usenetFor(d.Client).ResumeJob(d.ID); err != nil {
			c.Warn(key, "The paused download could not be started again in %s: %v", c.LoaderName(d.Client), err)
		} else {
			c.Logf(key, "This download was left paused in %s for an hour: started again (%d of %d)", c.LoaderName(d.Client), h.tries, heldTries)
		}
	}
	return nil
}
