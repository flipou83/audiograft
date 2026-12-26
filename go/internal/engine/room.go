//go:build cgo

package engine

import (
	"math"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// RoomState is the free room of the drives that hold the films, which are often not the drive of the downloads.
type RoomState struct {
	FreeGB  float64 `json:"free_gb"`
	TotalGB float64 `json:"total_gb"`
	Same    bool    `json:"same,omitempty"` // the films and the downloads are on the same drive
}

type roomProbe struct {
	mu     sync.Mutex
	st     *RoomState
	busy   bool
	at     time.Time
	dirs   []string // one folder of films per drive
	dirsAt time.Time
}

// LibraryRoom is the last answer. The drives are asked aside, once a minute: a network share that is gone keeps the question for
// ever, and the page must not wait for it.
func (c *Ctx) LibraryRoom() *RoomState {
	p := &c.libRoom
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.busy && time.Since(p.at) > time.Minute {
		p.busy = true
		go func() {
			st := c.readRoom()
			p.mu.Lock()
			p.st, p.at, p.busy = st, time.Now(), false
			p.mu.Unlock()
		}()
	}
	return p.st
}

func (c *Ctx) readRoom() *RoomState {
	p := &c.libRoom // (one reading at a time: busy)
	if time.Since(p.dirsAt) > time.Hour || len(p.dirs) == 0 {
		p.dirs, p.dirsAt = c.libraryDrives(), time.Now()
	}
	down := ""
	if d := c.Disk(); d != nil {
		down = mountOf(d.Path).source
	}
	var rooms []RoomState
	for _, dir := range p.dirs {
		if free, total, ok := statDrive(dir); ok {
			rooms = append(rooms, RoomState{free, total, down != "" && mountOf(dir).source == down})
		}
	}
	return addRooms(rooms)
}

// addRooms adds the drives up. Two shares of one pool say the same free room: it counts once.
func addRooms(rooms []RoomState) *RoomState {
	var each []RoomState
	for _, r := range rooms {
		i := slices.IndexFunc(each, func(o RoomState) bool { return math.Abs(o.FreeGB-r.FreeGB) <= 0.001*r.FreeGB })
		if i < 0 {
			each = append(each, r)
			continue
		}
		each[i].TotalGB = max(each[i].TotalGB, r.TotalGB)
	}
	if len(each) == 0 {
		return nil
	}
	sum := RoomState{Same: len(each) == 1 && each[0].Same}
	for _, r := range each {
		sum.FreeGB += r.FreeGB
		sum.TotalGB += r.TotalGB
	}
	return &sum
}

// libraryDrives is one folder of films per drive or network share.
func (c *Ctx) libraryDrives() (out []string) {
	seen, tried := map[string]bool{}, map[string]bool{}
	for _, it := range c.DB.ListItems() {
		dir := filepath.Dir(filepath.Dir(c.Local(it.Path)))
		if tried[dir] || !filepath.IsAbs(dir) || len(tried) >= 200 {
			continue
		}
		tried[dir] = true
		if m := mountOf(dir); m.point != "" && !seen[m.source] {
			seen[m.source] = true
			out = append(out, dir)
		}
	}
	return out
}
