//go:build cgo

package engine

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
)

// The problems people report in Seerr ("the picture freezes", "no sound") are taken care of: for a picture or a sound,
// another version is looked for, and the file of today stays until it is ready; for subtitles, Bazarr looks again. Seerr
// is told what is done, and the problem is closed once it is.

const (
	reportsKey  = "reports"
	whyReported = "reported"
)

// Report is one problem being taken care of.
type Report struct {
	Key  string  `json:"key"` // "" = nothing could be done with it
	Type int     `json:"type"`
	At   float64 `json:"at"`
	Told bool    `json:"told"` // Seerr knows that nothing better was found
}

func (c *Ctx) seerr() *clients.Seerr {
	cfg := c.Config()
	if !config.Bool(cfg, "seerr.enabled") || config.Str(cfg, "seerr.url") == "" {
		return nil
	}
	return clients.NewSeerr(config.Str(cfg, "seerr.url"), config.Str(cfg, "seerr.api_key"))
}

// inTheirWords: the comments are read by the family, in the language of the house.
func (c *Ctx) inTheirWords(en, fr string) string {
	if l, _ := config.At(c.Config(), "preferences.audio.languages").([]any); slices.ContainsFunc(l, func(x any) bool { s := fmt.Sprint(x); return s == "fra" || s == "fr" }) {
		return fr
	}
	return en
}

// reported finds the file a problem is about.
func (c *Ctx) reported(i clients.Issue) *Item {
	if i.Media.ID == 0 {
		return nil
	}
	for _, it := range c.DB.ListItems() {
		switch {
		case i.Media.Kind == "movie" && it.App == "radarr" && it.ArrID == i.Media.ID:
			return &it
		case i.Media.Kind == "tv" && it.App == "sonarr" && it.SeriesID == i.Media.ID && i.Episode > 0 && it.Season != nil && *it.Season == i.Season && it.Episode != nil && *it.Episode == i.Episode:
			return &it
		}
	}
	return nil
}

func (c *Ctx) reportsRound() error {
	s := c.seerr()
	if s == nil {
		return nil
	}
	open, err := s.Issues()
	if err != nil {
		return err
	}
	book := map[string]Report{}
	c.DB.KVGet(reportsKey, &book)
	still := map[string]bool{}
	for _, i := range open {
		id := strconv.Itoa(i.ID)
		still[id] = true
		r, known := book[id]
		if !known {
			r, err = c.takeReport(s, i)
			if errors.Is(err, clients.ErrSeerr) || errors.Is(err, clients.ErrBazarr) || errors.Is(err, errBusyFile) {
				continue // tried again at the next round
			} else if err != nil {
				c.Warn("", "Seerr, problem %d: %v", i.ID, err) // said once: a person has to look
			}
			book[id] = r
			c.DB.KVSet(reportsKey, book)
			continue
		}
		c.followReport(s, i.ID, &r)
		book[id] = r
	}
	for id := range book {
		if !still[id] { // closed, by us or by somebody
			delete(book, id)
		}
	}
	c.DB.KVSet(reportsKey, book)
	return nil
}

// takeReport starts the repair.
func (c *Ctx) takeReport(s *clients.Seerr, i clients.Issue) (Report, error) {
	r := Report{Type: i.Type, At: Now()}
	it := c.reported(i)
	if it == nil || i.Type > 3 || i.Type < 1 { // not a file of here, a whole season, or words only a person understands
		return r, nil
	}
	switch i.Type {
	case 1, 2:
		if err := c.AskReplacement(it.Key, whyReported, "Problem reported in Seerr: another version is looked for; this one stays until the new one is ready"); err != nil {
			return r, err
		}
		r.Key = it.Key
		c.tellSeerr(s, i.ID, c.inTheirWords("Audiograft is looking for another version. The present one stays until it is ready.", "Audiograft cherche une autre version. Celle d'aujourd'hui reste en place jusqu'à ce qu'elle soit prête."))
		return r, nil
	default:
		cfg := c.Config()
		if !config.Bool(cfg, "bazarr.enabled") || config.Str(cfg, "bazarr.url") == "" {
			return r, nil
		}
		kind, field, id := "movies", "radarrid", it.ArrID
		if it.App == "sonarr" {
			kind, field, id = "series", "seriesid", it.SeriesID
		}
		if err := c.bazarr().Do("PATCH", kind, url.Values{field: {strconv.Itoa(id)}, "action": {"search-missing"}}, nil, 10*time.Minute, nil); err != nil {
			return r, err
		}
		c.tellSeerr(s, i.ID, c.inTheirWords("The subtitles are being searched again.", "Les sous-titres sont cherchés de nouveau."))
		return r, nil
	}
}

func (c *Ctx) tellSeerr(s *clients.Seerr, id int, text string) {
	if err := s.Say(id, text); err != nil {
		c.Warn("", "Seerr could not be answered about problem %d: %v", id, err)
	}
}

// followReport closes a problem once its file was replaced.
func (c *Ctx) followReport(s *clients.Seerr, id int, r *Report) {
	if r.Key == "" {
		return
	}
	it := c.DB.GetItem(r.Key)
	if it == nil {
		return
	}
	switch {
	case it.LastModified > r.At:
		if s.Say(id, c.inTheirWords("Done: the file was replaced by another version, checked from start to end.", "C'est fait : le fichier a été remplacé par une autre version, vérifiée.")) == nil {
			_ = s.Resolve(id)
			c.Logf(r.Key, "Seerr: problem %d is solved", id)
		}
	case it.Status == "no_source" && !r.Told && it.Updated > r.At:
		if s.Say(id, c.inTheirWords("No other version was found for now. Audiograft will look again by itself.", "Aucune autre version n'a été trouvée pour l'instant. Audiograft cherchera encore tout seul.")) == nil {
			r.Told = true
		}
	}
}

func (w *Worker) reportsLoop() {
	c := w.c
	bad := 0
	for wait := 4 * time.Minute; ; wait = 10 * time.Minute {
		select {
		case <-w.stop:
			return
		case <-time.After(wait):
		}
		if w.Draining() {
			continue
		}
		c.movePlayer()
		if err := c.reportsRound(); err == nil {
			bad = 0
		} else if bad++; bad == 3 {
			c.Warn("", "The problems reported in Seerr could not be read: %v", err)
		}
	}
}
