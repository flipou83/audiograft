//go:build cgo

package engine

import (
	"cmp"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
)

// Subtitles made by listening. When no site has the subtitles of a film for days, Whisper, a program that Bazarr knows how
// to use, writes them from the sound. It is slow and heavy, so: one file at a time, real subtitles always first, and
// calmly while films are being improved. English by default, from any language; French only from a French track (Whisper
// translates to English only), and only when asked, because it makes more mistakes.

const (
	whisperName  = "whisperai"
	whisperPlain = "http://127.0.0.1:9000" // the address Bazarr begins with: it says nothing
	hopeless     = 3 * 86400.0             // the sites have had their chance
	whisperTime  = 5 * 3600.0              // after that, it did not work
)

// Whispers is what is known of it (kept in Subs).
type Whispers struct {
	On    bool               `json:"on"`              // Bazarr can use it
	URL   string             `json:"url"`             //
	Since map[string]float64 `json:"since"`           // file and language -> first seen without subtitles
	Tried map[string]float64 `json:"tried"`           // ... -> last asked
	Now   string             `json:"now"`             // being written
	Title string             `json:"title,omitempty"` //
	At    float64            `json:"at"`
	Made  int                `json:"made"`
	Fails int                `json:"fails"`
}

type wantedSub struct {
	key, title, lang string
	id, series       int // Radarr or Sonarr numbers (series = 0 for a film)
}

func (c *Ctx) wantedSubs(b *clients.Bazarr) ([]wantedSub, error) {
	langs := []string{"en"}
	if config.At(c.Config(), "bazarr.whisper_french") == true {
		langs = append(langs, "fr")
	}
	keep := subLangs(c.Config())
	langs = slices.DeleteFunc(langs, func(l string) bool { return !slices.Contains(keep, l) })
	var out []wantedSub
	for _, kind := range []string{"movies", "episodes"} {
		var l struct {
			Data []struct {
				Title   string `json:"title"`
				Series  string `json:"seriesTitle"`
				Number  string `json:"episode_number"`
				Film    int    `json:"radarrId"`
				Show    int    `json:"sonarrSeriesId"`
				Episode int    `json:"sonarrEpisodeId"`
				Missing []struct {
					Code string `json:"code2"`
				} `json:"missing_subtitles"`
			} `json:"data"`
		}
		if err := b.Do("GET", kind+"/wanted", nil, nil, 300*time.Second, &l); err != nil {
			return nil, err
		}
		for _, x := range l.Data {
			w := wantedSub{title: x.Title, id: x.Film}
			if kind == "episodes" {
				w = wantedSub{title: strings.TrimSpace(x.Series + " " + x.Number), id: x.Episode, series: x.Show}
			}
			for _, lg := range langs {
				if w.id != 0 && slices.ContainsFunc(x.Missing, func(m struct {
					Code string `json:"code2"`
				}) bool {
					return m.Code == lg
				}) {
					w.lang, w.key = lg, kind+strconv.Itoa(w.id)+lg
					out = append(out, w)
				}
			}
		}
	}
	return out, nil
}

// whisperRound looks at the one under way, then asks for the next.
func (c *Ctx) whisperRound(s *Subs, calm bool) error {
	h := &s.Whisper
	for _, m := range []*map[string]float64{&h.Since, &h.Tried} {
		if *m == nil {
			*m = map[string]float64{}
		}
	}
	if config.At(c.Config(), "bazarr.whisper") == false || !h.On {
		return nil
	}
	b := c.bazarr()
	want, err := c.wantedSubs(b)
	if err != nil {
		return err
	}
	missing := map[string]bool{}
	for _, w := range want {
		missing[w.key] = true
		if h.Since[w.key] == 0 {
			h.Since[w.key] = Now()
		}
	}
	for k := range h.Since {
		if !missing[k] {
			delete(h.Since, k)
		}
	}
	if h.Now != "" {
		switch {
		case !missing[h.Now]:
			h.Made++
			h.Fails = 0
			s.say(c, "Subtitles written by listening: %s", h.Title)
		case Now()-h.At < whisperTime:
			return nil // still at work
		default:
			if h.Fails++; h.Fails == 3 {
				s.say(c, "Whisper wrote nothing three times in a row: is it running? (its address in Bazarr: %s)", h.URL)
			}
		}
		h.Now, h.Title = "", ""
	}
	pause := 0.0
	if !calm {
		pause = 6 * 3600 // films are being improved: a few a day
	}
	if h.Fails >= 3 {
		pause = 86400 // it does not answer: once a day is enough to notice that it is back
	}
	if Now()-h.At < pause {
		return nil
	}
	want = slices.DeleteFunc(want, func(w wantedSub) bool { return Now()-h.Since[w.key] < hopeless || Now()-h.Tried[w.key] < 30*86400 })
	slices.SortStableFunc(want, func(x, y wantedSub) int { return cmp.Compare(h.Since[x.key], h.Since[y.key]) })
	for n, w := range want {
		if n == 3 { // each look asks all the sites once more
			break
		}
		h.Tried[w.key] = Now()
		ok, err := c.whisperAsk(b, w)
		if err != nil {
			return err
		}
		if ok {
			h.Now, h.Title, h.At = w.key, w.title+" ("+w.lang+")", Now()
			c.Logf("", "Subtitles: no site has them, Whisper listens to %s", h.Title)
			return nil
		}
	}
	return nil
}

// whisperAsk has Bazarr write the subtitles of one file (false = it cannot: no track in that language).
func (c *Ctx) whisperAsk(b *clients.Bazarr, w wantedSub) (bool, error) {
	kind, q := "movies", url.Values{"radarrid": {strconv.Itoa(w.id)}}
	if w.series != 0 {
		kind, q = "episodes", url.Values{"episodeid": {strconv.Itoa(w.id)}}
	}
	var l struct {
		Data []struct {
			Provider string `json:"provider"`
			Language string `json:"language"`
			Subtitle string `json:"subtitle"`
			Forced   string `json:"forced"`
			HI       string `json:"hearing_impaired"`
		} `json:"data"`
	}
	if err := b.Do("GET", "providers/"+kind, q, nil, 10*time.Minute, &l); err != nil {
		return false, err
	}
	for _, x := range l.Data {
		if x.Provider != whisperName || !strings.HasPrefix(x.Language, w.lang) {
			continue
		}
		if w.series != 0 {
			q.Set("seriesid", strconv.Itoa(w.series))
		}
		for k, v := range map[string]string{"provider": x.Provider, "subtitle": x.Subtitle, "forced": or(x.Forced, "False"), "hi": or(x.HI, "False"), "original_format": "False"} {
			q.Set(k, v)
		}
		return true, b.Do("POST", "providers/"+kind, nil, q, 10*time.Minute, nil)
	}
	return false, nil
}

// whisperSet finds out whether Bazarr can use Whisper. One already set up there is used as it is; one that runs beside
// Bazarr and that it does not know yet is given to it.
func (c *Ctx) whisperSet(b *clients.Bazarr, s *Subs, on []string, endpoint string) ([]string, error) {
	h := &s.Whisper
	h.On, h.URL = slices.Contains(on, whisperName), endpoint
	if h.On || config.At(c.Config(), "bazarr.whisper") == false {
		return on, nil
	}
	if s.Gone[whisperName] > 0 { // it was switched on once and taken out by the person
		return on, nil
	}
	if endpoint == "" || endpoint == whisperPlain {
		endpoint = findWhisper(config.Str(c.Config(), "bazarr.url"))
	}
	if endpoint == "" {
		return on, nil
	}
	list := append(slices.Clone(on), whisperName)
	form := url.Values{"settings-general-enabled_providers": list, "settings-whisperai-endpoint": {endpoint}}
	if err := b.Do("POST", "system/settings", nil, form, 0, nil); err != nil {
		return on, err
	}
	h.On, h.URL = true, endpoint
	s.Gone[whisperName] = Now() // (remembered: not switched on a second time)
	s.say(c, "Bazarr: Whisper is switched on, for the subtitles no site has (%s)", endpoint)
	return list, nil
}

// findWhisper looks for it on the machine of Bazarr, at the port it always has.
var findWhisper = func(bazarr string) string {
	u, err := url.Parse(bazarr)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	at := "http://" + net.JoinHostPort(u.Hostname(), "9000")
	c := http.Client{Timeout: 5 * time.Second}
	r, err := c.Get(at + "/openapi.json")
	if err != nil {
		return ""
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if r.StatusCode == 200 && strings.Contains(string(b), `"/asr"`) {
		return at
	}
	return ""
}
