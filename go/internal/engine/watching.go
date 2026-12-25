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

// A film being watched is never replaced: the new file waits, ready, until Jellyfin, Emby and Plex (those in the
// settings) all say that nobody watches the old one any more.

const (
	stepWatched  = "Somebody is watching it: the new file waits"
	watchedFor   = 12 * time.Hour // somebody fell asleep: the file is put off, not forced
	silentPlayer = 10 * time.Minute
)

// players are those switched on in the settings: there can be all three. ("player" is the only one the 2.15 knew.)
func (c *Ctx) players() (out []*clients.Player) {
	cfg := c.Config()
	for _, k := range []string{"jellyfin", "emby", "plex", "player"} {
		if u := config.Str(cfg, k+".url"); u != "" && config.Bool(cfg, k+".enabled") {
			out = append(out, clients.NewPlayer(u, config.Str(cfg, k+".api_key")))
		}
	}
	return out
}

// movePlayer gives the one typed in the 2.15 its own place, once it has said which program it is.
func (c *Ctx) movePlayer() {
	old, _ := c.Config()["player"].(config.Map)
	u, _ := old["url"].(string)
	if u == "" {
		return
	}
	key, _ := old["api_key"].(string)
	v, err := clients.NewPlayer(u, key).Version()
	if err != nil {
		return
	}
	k := clients.PlayerKind(v)
	nw := config.Map{"player": config.Map{"enabled": false, "url": "", "api_key": ""}}
	if config.Str(c.Config(), k+".url") == "" {
		nw[k] = config.Map{"enabled": old["enabled"] == true, "url": u, "api_key": key}
	}
	if err := c.Cfg.Update(nw); err != nil {
		c.Warn("", "The settings could not be saved: %v", err)
	}
}

// watched says whether somebody is watching this file on one of the players. err: one of them did not answer (and the
// others say no). A player that has been silent for long is not waited for again before some hours.
func (c *Ctx) watched(it Item, path string, giveUp bool) (on bool, err error) {
	same := func(name string) func(string) bool { return func(x string) bool { return strings.EqualFold(x, name) } }
	for _, p := range c.players() {
		files, titles, e := p.Playing()
		if e != nil {
			if t, ok := c.mute.Load(p.Base); ok && time.Since(t.(time.Time)) < 6*time.Hour {
				continue
			}
			if giveUp {
				c.mute.Store(p.Base, time.Now())
			}
			err = e
			continue
		}
		c.mute.Delete(p.Base)
		if slices.ContainsFunc(files, same(filepath.Base(path))) || slices.ContainsFunc(files, same(filepath.Base(it.Path))) ||
			slices.ContainsFunc(titles, func(t string) bool { return nameKey(t) == nameKey(it.Title) }) {
			return true, nil
		}
	}
	return false, err
}

// waitWatched returns once nobody watches the file. A player that does not answer holds nothing back for long.
func (c *Ctx) waitWatched(it Item, path string) error {
	start, told := time.Now(), false
	for waited := time.Duration(0); ; waited += time.Minute {
		on, err := c.watched(it, path, waited >= silentPlayer)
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
		c.aside(it.Key, func() { c.sleep(time.Minute) })
	}
}
