//go:build cgo

package engine

import (
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
)

// A film being watched is never replaced: the new file waits, ready, until Jellyfin, Emby or Plex says that nobody
// watches the old one any more.

const (
	stepWatched  = "Somebody is watching it: the new file waits"
	watchedFor   = 12 * time.Hour // somebody fell asleep: the file is put off, not forced
	silentPlayer = 10 * time.Minute
)

func (c *Ctx) player() *clients.Player {
	cfg := c.Config()
	if !config.Bool(cfg, "player.enabled") || config.Str(cfg, "player.url") == "" {
		return nil
	}
	return clients.NewPlayer(config.Str(cfg, "player.url"), config.Str(cfg, "player.api_key"))
}

// watched says whether somebody is watching this file.
func (c *Ctx) watched(p *clients.Player, it Item, path string) (bool, error) {
	files, titles, err := p.Playing()
	if err != nil {
		return false, err
	}
	same := func(name string) func(string) bool { return func(x string) bool { return strings.EqualFold(x, name) } }
	return slices.ContainsFunc(files, same(filepath.Base(path))) || slices.ContainsFunc(files, same(filepath.Base(it.Path))) ||
		slices.ContainsFunc(titles, func(t string) bool { return nameKey(t) == nameKey(it.Title) }), nil
}

// waitWatched returns once nobody watches the file. A player that does not answer holds nothing back for long.
func (c *Ctx) waitWatched(it Item, path string) error {
	p := c.player()
	if p == nil {
		return nil
	}
	start, told := time.Now(), false
	for waited := time.Duration(0); ; waited += time.Minute {
		on, err := c.watched(p, it, path)
		switch {
		case err != nil && waited >= silentPlayer:
			c.Warn(it.Key, "Nobody can say whether this file is being watched (%v): it is replaced", err)
			return nil
		case err == nil && !on:
			if told {
				c.Logf(it.Key, "Nobody is watching it any more: it is replaced now (%d min of waiting)", int(time.Since(start).Minutes()))
			}
			return nil
		case waited >= watchedFor:
			return skipf("somebody has been watching this file for hours: the replacement is put off")
		case err == nil && !told:
			told = true
			c.Log(it.Key, "Somebody is watching this file: the new one is ready and waits")
		}
		c.Step(it.Key, stepWatched, 97)
		c.TouchStep(it.Key)
		c.sleep(time.Minute)
	}
}
