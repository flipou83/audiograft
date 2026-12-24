//go:build cgo

package engine

import (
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

type asked struct {
	ID  string `json:"id"` // the exact file: once it is replaced, the wish is fulfilled
	Why string `json:"why"`
}

// AskReplacement notes the wish and puts the file at the front of the line.
func (c *Ctx) AskReplacement(key, why, note string) error {
	it := c.DB.GetItem(key)
	if it == nil {
		return fmt.Errorf("this file is not known any more")
	}
	if busyStatus(it.Status) {
		return fmt.Errorf("this file is being worked on")
	}
	fi, err := os.Stat(c.Local(it.Path))
	if err != nil {
		return err
	}
	mtime := float64(fi.ModTime().UnixNano()) / 1e9
	c.DB.KVSet("replace:"+key, asked{careID(fi.Size(), mtime), why})
	c.DB.UpdateItem(key, F{"status": "wanted", "checked": 0, "fail_count": 0, "size": fi.Size(), "mtime": mtime, "last_names": 0, "available": nil,
		"step": "", "progress": 0, "note": note})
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
	mi, err := media.Probe(path, o)
	if err == nil && (mi.Duration > 0 || c.replaceAsked(item) != whyUnreadable) {
		return mi, nil
	}
	if c.replaceAsked(item) != whyUnreadable {
		return mi, err
	}
	fi, e := os.Stat(path)
	if e != nil {
		return nil, e
	}
	mins, e := c.Arr(item.App).Runtime(item.Arr())
	if e != nil {
		return nil, awayOr(capital(item.App), e)
	}
	if mins <= 0 {
		return nil, skipf("no version can be compared: %s does not know the length of this film", capital(item.App))
	}
	return &media.Info{Path: path, Duration: float64(mins) * 60, Approx: true, Size: fi.Size(), ModTime: float64(fi.ModTime().UnixNano()) / 1e9,
		Audio: []media.AudioTrack{}, Video: &media.Video{}}, nil
}

// aboutTheLength compares a version with an announced length, which is only a round number of minutes.
func aboutTheLength(announced, real float64) string {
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
func (h *heldJob) resume(c *Ctx, key, id string, held bool) error {
	switch {
	case !held:
		h.since = 0
	case h.since == 0:
		h.since = Now()
	case Now()-h.since >= heldFor:
		h.since = 0
		if h.tries++; h.tries > heldTries {
			return dlErr("SABnzbd keeps pausing this download")
		}
		if err := c.sab().ResumeJob(id); err != nil {
			c.Warn(key, "The paused download could not be started again in SABnzbd: %v", err)
		} else {
			c.Logf(key, "This download was left paused in SABnzbd for an hour: started again (%d of %d)", h.tries, heldTries)
		}
	}
	return nil
}
