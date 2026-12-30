//go:build cgo

package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/flipou83/audiograft/internal/media"
)

// A trial (30 December 2026): is a 4K file really 4K, and is its HDR really bright? The picture itself is measured, one
// film every few minutes, and the figures go to the journal. Nothing is decided from them.

const pictureKey = "true_picture|"

type pictureSeen struct {
	Path string             `json:"path"`
	Size float64            `json:"size"`
	Told *media.TruePicture `json:"told"` // nil = it could not be measured
}

func (w *Worker) pictureLoop() {
	for {
		select {
		case <-w.stop:
			return
		case <-time.After(3 * time.Minute):
		}
		if w.Paused() || w.Draining() {
			continue
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					w.c.Warn("", "measure of the picture: %v", r)
				}
			}()
			w.c.lookAtNextPicture()
		}()
	}
}

func videoOf(it *Item) (v struct {
	Res, HDR, Codec string
	Kbps            float64
}) {
	var cur struct {
		Video struct {
			Res   string  `json:"res"`
			HDR   string  `json:"hdr"`
			Codec string  `json:"codec"`
			Kbps  float64 `json:"kbps"`
		} `json:"video"`
	}
	_ = json.Unmarshal([]byte(it.Current), &cur)
	v.Res, v.HDR, v.Codec, v.Kbps = cur.Video.Res, cur.Video.HDR, cur.Video.Codec, cur.Video.Kbps
	return v
}

// lookAtNextPicture measures one 4K film that has not been measured, or whose file has changed since.
func (c *Ctx) lookAtNextPicture() bool {
	seen := c.DB.KVPrefix(pictureKey)
	items := c.DB.ListItems()
	here := map[string]bool{}
	var next *Item
	for i := range items {
		it := &items[i]
		here[pictureKey+it.Key] = true
		if next != nil || it.App != "radarr" || it.Path == "" || videoOf(it).Res != "2160p" {
			continue
		}
		var s pictureSeen
		_ = json.Unmarshal([]byte(seen[pictureKey+it.Key]), &s)
		if s.Path != it.Path || s.Size != float64(it.Size) {
			next = it
		}
	}
	for k := range seen {
		if len(items) > 0 && !here[k] {
			c.DB.KVDel(k)
		}
	}
	if next == nil {
		return false
	}
	s := pictureSeen{Path: next.Path, Size: float64(next.Size)}
	if mi, err := media.Probe(c.Local(next.Path), media.DefaultOptions); err == nil {
		s.Told = media.LookAtPicture(context.Background(), mi.Path, mi.Video, mi.Duration)
	}
	c.DB.KVSet(pictureKey+next.Key, s)
	return true
}

// TruePictureText is the part of the journal about it.
func (c *Ctx) TruePictureText() string {
	type row struct {
		drop float64
		text string
	}
	var rows []row
	seen := c.DB.KVPrefix(pictureKey)
	all, failed, enlarged, unsure, dark, hdr := 0, 0, 0, 0, 0, 0
	for _, it := range c.DB.ListItems() {
		v := videoOf(&it)
		if it.App != "radarr" || v.Res != "2160p" {
			continue
		}
		all++
		var s pictureSeen
		if json.Unmarshal([]byte(seen[pictureKey+it.Key]), &s) != nil {
			continue
		}
		p := s.Told
		if p == nil {
			failed++
			continue
		}
		mark := ""
		switch {
		case p.Drop >= .85:
			enlarged++
			mark = " ENLARGED?"
		case p.Drop > .65 || p.Curve <= -.2 && p.Drop > .5:
			unsure++
			mark = " unsure"
		}
		light := ""
		if p.Peak > 0 {
			hdr++
			light = fmt.Sprintf(" · peak %.0f, average %.0f (written: %.0f, %.0f)", p.Peak, p.Average, p.MaxCLL, p.MaxFALL)
			if p.Peak < 400 && p.Average < 120 {
				dark++
				mark += " DARK HDR?"
			}
		}
		rows = append(rows, row{p.Drop, fmt.Sprintf("  %.2f %+.2f %s: %s %s %.0f Mbps%s%s", p.Drop, p.Curve, short(it.Title, 60), v.Codec, v.HDR, v.Kbps/1000, light, mark)})
	}
	if len(rows) == 0 {
		return ""
	}
	slices.SortFunc(rows, func(a, b row) int { return int(1000 * (b.drop - a.drop)) })
	var b strings.Builder
	fmt.Fprintf(&b, "TRUE 4K, TRUE HDR (a trial, nothing is decided from it): %d of %d films measured, %d could not be; %d look enlarged, %d unsure; %d of %d with little light in HDR\n", len(rows), all, failed, enlarged, unsure, dark, hdr)
	for _, r := range rows {
		b.WriteString(r.text + "\n")
	}
	return b.String()
}
