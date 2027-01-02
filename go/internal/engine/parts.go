package engine

import (
	"os"
	"strings"
	"time"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
)

// Part is one piece of the big bar of a file being built: the picture, each sound track, then the final assembly.
type Part struct {
	Kind string  `json:"kind"` // video | audio | final | check
	Cls  string  `json:"cls,omitempty"`
	Ch   int     `json:"ch,omitempty"`
	Lang string  `json:"lang,omitempty"`
	VFQ  bool    `json:"quebec,omitempty"`
	Pct  float64 `json:"pct"`
	Note string  `json:"note"`
}

// Reading is the long reading under way: its speed and the time it still needs.
type Reading struct {
	MBs float64 `json:"mbs"`
	ETA int     `json:"eta"` // seconds, for this reading only
}

type partState struct {
	list    []Part
	reading *Reading
}

// channelCounts is the number of channels of each audio track of a file (empty when it cannot be read).
func channelCounts(path string) []int {
	var out []int
	if mi, err := media.Probe(path, media.Options{}); err == nil {
		for _, a := range mi.Audio {
			out = append(out, a.Channels)
		}
	}
	return out
}

func at(list []int, i int) int {
	if i >= 0 && i < len(list) {
		return list[i]
	}
	return 0
}

// startParts lays out the pieces: the picture, the tracks in the order of the new file, the final assembly. What was
// downloaded and aligned before the assembly is already counted.
func (c *Ctx) startParts(key string, plan StoredPlan, base *media.Info, donorCh [][]int) {
	keepPos, donorPos := outputPositions(plan)
	n := len(keepPos)
	for _, d := range donorPos {
		n += len(d)
	}
	list := make([]Part, n+2, n+3)
	list[0] = Part{Kind: "video", Pct: 50, Note: "Downloaded"}
	list[n+1] = Part{Kind: "final", Note: "Waiting"}
	if base != nil {
		for i, o := range plan.Keep {
			if o < len(base.Audio) {
				a := base.Audio[o]
				list[1+keepPos[i]] = Part{Kind: "audio", Cls: a.Cls, Ch: a.Channels, Lang: a.Lang, VFQ: a.IsVFQ(), Pct: 60, Note: "Kept"}
			}
		}
	}
	for k, d := range plan.Donors {
		for i, t := range d.Tracks {
			list[1+donorPos[k][i]] = Part{Kind: "audio", Cls: t.Cls, Ch: at(donorCh[k], t.Ordinal), Lang: t.Lang, Pct: 60, Note: "Synced"}
		}
	}
	if config.Bool(c.Config(), "integrity.new") {
		p := Part{Kind: "check", Note: "Waiting"}
		if plan.Base.ID == "existing" {
			p.Cls = "audio" // your own picture did not change: only the added sound is decoded
		}
		list = append(list, p)
	}
	c.mu.Lock()
	if c.parts == nil {
		c.parts = map[string]*partState{}
	}
	c.parts[key] = &partState{list: list}
	c.mu.Unlock()
}

// Parts returns the pieces of a file being built and the reading under way.
func (c *Ctx) Parts(key string) ([]Part, *Reading) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.parts[key]
	if p == nil {
		return nil, nil
	}
	return append([]Part(nil), p.list...), p.reading
}

func (c *Ctx) partsMean(key string) float64 {
	list, _ := c.Parts(key)
	if len(list) == 0 {
		return 0
	}
	sum := 0.0
	for _, p := range list {
		sum += p.Pct
	}
	return sum / float64(len(list))
}

// Places of the last two pieces, for part.
const (
	partFinal = -1
	partCheck = -2
)

// part moves one piece (a track, partFinal or partCheck) and tells the page. Kept tracks are done once everything is in place.
func (c *Ctx) part(key, step string, i int, pct float64, note string) {
	c.builds.move(key, float64(i*1000)+pct)
	c.mu.Lock()
	if p := c.parts[key]; p != nil {
		last := len(p.list) - 1
		hasCheck := p.list[last].Kind == "check"
		if i < 0 && hasCheck == (i == partCheck) {
			i = last
		} else if i == partFinal {
			i = last - 1
		} else if i == partCheck {
			i = len(p.list) // there is none
		} else if note == "Verified" || note == "Verifying" { // the pieces already exist in the new file
			f := last
			if hasCheck {
				f--
			}
			p.list[f].Pct, p.list[f].Note = 95, "Verifying"
		}
		if i < len(p.list) {
			p.list[i].Pct, p.list[i].Note = pct, note
		}
		p.reading = nil
		if hasCheck && i == last || note == "Putting in place" { // from here everything has been compared with its source
			for k := range p.list {
				if x := &p.list[k]; k != i && x.Kind != "check" {
					x.Pct, x.Note = 100, "Verified"
					if x.Kind == "final" {
						x.Note = "Done"
					}
				}
			}
		}
	}
	c.mu.Unlock()
	c.Step(key, step, c.partsMean(key))
	c.mu.Lock()
	if r := c.rails[key]; r != nil && !strings.HasPrefix(step, "Waiting") {
		r.progress(i, pct)
	}
	c.mu.Unlock()
}

// partRead follows one long reading: it moves the piece from `from` to `to` and notes the speed and the time left.
func (c *Ctx) partRead(key, step string, i int, from, to float64, path string) media.Progress {
	start, size := time.Now(), 0.0
	if fi, err := os.Stat(path); err == nil {
		size = float64(fi.Size())
	}
	return func(frac float64) {
		c.part(key, step, i, from+(to-from)*frac, "Verifying")
		c.going(key, step, "mbs", size*frac/1e6)
		if el := time.Since(start).Seconds(); el > 3 && frac > 0.01 {
			c.mu.Lock()
			if p := c.parts[key]; p != nil {
				p.reading = &Reading{MBs: size * frac / el / 1e6, ETA: int(el * (1 - frac) / frac)}
			}
			c.mu.Unlock()
		}
	}
}
