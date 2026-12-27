//go:build cgo

package engine

import (
	"encoding/json"
	"math"
	"os"
	"slices"
	"strings"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/planner"
)

// The sound tracks of a film that is already there are compared with its original one, by the music and the noises they
// share: a dub that is late or early is heard all along the film. It is only measured: nothing is changed in the file.

// DubTrack is what is known of one track against the original one of the same file.
type DubTrack struct {
	Audio PartAudio `json:"audio"`
	State string    `json:"state"`         // ok | late (or early) | part (from a scene on) | unsure
	Off   float64   `json:"off,omitempty"` // seconds it comes after the picture; below zero: before it
}

type dubNote struct {
	File   string     `json:"file"` // the very file that was measured
	Title  string     `json:"title"`
	At     float64    `json:"at"`
	Tracks []DubTrack `json:"tracks"`
}

// heardFrom (ms): below it nobody notices that the voices and the lips are apart. It is also the margin of the check of a new file.
const heardFrom = 80

func (c *Ctx) dubsOn() bool { return config.At(c.Config(), "dubs.on") != false }

// dubTracks are the tracks to be compared and the one they are compared with; none when there is nothing to compare.
func dubTracks(l []media.AudioTrack, orig string) (ref int, others []int) {
	ref = slices.IndexFunc(l, func(t media.AudioTrack) bool { return t.Lang == orig && !planner.IsCommentary(&t) })
	if ref < 0 || orig == "" || orig == "und" {
		return -1, nil
	}
	for i := range l {
		if i != ref && !planner.IsCommentary(&l[i]) {
			others = append(others, i)
		}
	}
	return ref, others
}

// dubState reads a measure: the same gap at five places at least, or from a scene on at three.
func dubState(r SyncResult) (state string, off float64) {
	if r.OK && len(r.Points) >= 5 {
		if absf(r.DelayMS) < heardFrom {
			return "ok", 0
		}
		return "late", roundTo(-r.DelayMS/1000, 2)
	}
	for _, a := range r.Points {
		n := 0
		for _, b := range r.Points {
			if absf(a.Offset-b.Offset) < 0.04 {
				n++
			}
		}
		if absf(a.Offset) > 0.15 && n >= 3 {
			return "part", roundTo(-a.Offset, 2)
		}
	}
	return "unsure", 0
}

// dubsOne measures the tracks of one film; false = there was nothing to do.
func (w *Worker) dubsOne(it Item, n dubNote) bool {
	c := w.c
	id := careID(it.Size, it.MTime)
	if n.File == id {
		return false
	}
	path := c.Local(it.Path)
	fi, err := os.Stat(path)
	if err != nil || careID(fi.Size(), float64(fi.ModTime().Unix())) != id {
		return false
	}
	note := dubNote{File: id, Title: it.Title, At: Now(), Tracks: []DubTrack{}}
	mi, err := media.Probe(path, media.DefaultOptions)
	if err != nil {
		c.DB.KVSet("dubs:"+it.Key, note) // the check of the files deals with what cannot be read
		return false
	}
	marked := media.MarkFrench(it.Path, mi.Audio)
	ref, others := dubTracks(marked, it.OrigLang)
	if len(others) == 0 {
		c.DB.KVSet("dubs:"+it.Key, note)
		return false
	}
	w.setCare(&CareNow{Key: it.Key, Title: it.Title, What: "dubs"})
	one := Ratio{1, 1}
	o := MeasureOpts{MaxShift: 5, TolMS: 40, Ratio: &one, Every: 600, Same: true}
	for _, i := range others {
		if w.Paused() {
			return true // begun again later
		}
		r := c.syncer().Measure(path, ref, path, i, mi.Duration, mi.Duration, o)
		state, off := dubState(r)
		if state == "unsure" && c.Syncer == nil {
			state, off = dubState(withoutVoices(soundOf{path, ref, mi.Duration}, soundOf{path, i, mi.Duration}, o))
		}
		t := marked[i]
		note.Tracks = append(note.Tracks, DubTrack{Audio: PartAudio{t.Cls, t.Channels, t.Lang, t.IsVFQ()}, State: state, Off: off})
		if state == "late" || state == "part" {
			c.Logf(it.Key, "%s is %.2f s away from the original sound (measured only, nothing is changed)", t.Label(), math.Abs(off))
		}
	}
	c.DB.KVSet("dubs:"+it.Key, note)
	return true
}

// nextDub measures one film that was not yet.
func (w *Worker) nextDub() bool {
	c := w.c
	if !c.dubsOn() {
		return false
	}
	notes := c.DB.KVPrefix("dubs:")
	for _, it := range c.DB.ListItems() {
		if busyStatus(it.Status) || it.Size == 0 || it.OrigLang == "" || strings.HasSuffix(it.Path, placeSuffix) {
			continue
		}
		var n dubNote
		_ = json.Unmarshal([]byte(notes["dubs:"+it.Key]), &n)
		if w.dubsOne(it, n) {
			return true
		}
	}
	return false
}

// DubRow is a film with a track that is not in time.
type DubRow struct {
	Key   string   `json:"key"`
	Title string   `json:"title"`
	Track DubTrack `json:"track"`
}

// DubState is what the page shows of these measures.
type DubState struct {
	Files  int      `json:"files"`  // films there
	Seen   int      `json:"seen"`   // looked at, as they are now
	Tracks int      `json:"tracks"` // tracks compared
	Good   int      `json:"good"`
	Unsure int      `json:"unsure"`
	Off    int      `json:"off"`
	Rows   []DubRow `json:"rows"` // the worst first
}

// Dubs counts what was measured.
func (c *Ctx) Dubs() DubState {
	s := DubState{Rows: []DubRow{}}
	if !c.dubsOn() {
		return s
	}
	notes := c.DB.KVPrefix("dubs:")
	for _, it := range c.DB.ListItems() {
		if it.Size == 0 || strings.HasSuffix(it.Path, placeSuffix) {
			continue
		}
		s.Files++
		var n dubNote
		if json.Unmarshal([]byte(notes["dubs:"+it.Key]), &n) != nil || n.File != careID(it.Size, it.MTime) {
			continue
		}
		s.Seen++
		for _, t := range n.Tracks {
			s.Tracks++
			switch t.State {
			case "ok":
				s.Good++
			case "unsure":
				s.Unsure++
			default:
				s.Off++
				s.Rows = append(s.Rows, DubRow{it.Key, it.Title, t})
			}
		}
	}
	slices.SortStableFunc(s.Rows, func(a, b DubRow) int {
		switch d := absf(b.Track.Off) - absf(a.Track.Off); {
		case d > 0:
			return 1
		case d < 0:
			return -1
		}
		return 0
	})
	return s
}
