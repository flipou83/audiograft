package engine

import (
	"fmt"
	"strings"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/langs"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/mux"
)

// PlanSubs are the subtitles of the present file that the new one keeps, when its picture comes from another version.
type PlanSubs struct {
	IDs     []int   `json:"ids"`
	Langs   string  `json:"langs"`
	Styled  bool    `json:"styled,omitempty"` // they need the fonts of their file
	DelayMS float64 `json:"delay_ms"`
	Scale   *[2]int `json:"scale,omitempty"`
}

// subtitleLanguages are the languages whose subtitles you keep (French and English when nothing is set).
func subtitleLanguages(cfg config.Map) map[string]bool {
	out := map[string]bool{}
	if v, ok := config.At(cfg, "clean.subtitle_languages").([]any); ok {
		for _, x := range v {
			if s, _ := x.(string); strings.TrimSpace(s) != "" {
				out[langs.Norm(s)] = true
			}
		}
	}
	if len(out) == 0 {
		out["fra"], out["eng"] = true, true
	}
	return out
}

// missingSubs are the subtitles of the present file, in a language you read (or that do not say which), that the other version does not have. The
// forced ones and the full ones are two different things.
func missingSubs(have, other []mux.Sub, want map[string]bool) (out []mux.Sub) {
	type kind struct {
		lang   string
		forced bool
	}
	there := map[kind]bool{}
	for _, s := range other {
		there[kind{s.Lang, s.Forced}] = true
	}
	for _, s := range have {
		if (want[s.Lang] || s.Lang == "und") && !there[kind{s.Lang, s.Forced}] {
			out = append(out, s)
		}
	}
	return out
}

// keepSubs works out which subtitles of the present file go into the new one: only when both versions are proved to run
// in step. sync is the result already known for the present file, when it also lends its sound.
func (c *Ctx) keepSubs(key, orig, curPath, basePath string, cur, base *media.Info, sync *SyncResult) *PlanSubs {
	cfg := c.Config()
	if cur.NSub == 0 || config.At(cfg, "clean.keep_my_subtitles") == false {
		return nil
	}
	have, e1 := mux.Subtitles(curPath)
	other, e2 := mux.Subtitles(basePath)
	if e1 != nil || e2 != nil {
		c.Warn(key, "The subtitles of the present file could not be listed, they are not taken over")
		return nil
	}
	miss := missingSubs(have, other, subtitleLanguages(cfg))
	if len(miss) == 0 {
		return nil
	}
	p := &PlanSubs{}
	var l []string
	for _, s := range miss {
		p.IDs = append(p.IDs, s.ID)
		p.Styled = p.Styled || s.Styled
		n := s.Lang
		if s.Forced {
			n += " (forced)"
		}
		l = append(l, n)
	}
	p.Langs = strings.Join(l, ", ")
	if sync == nil {
		a, b := pickRef(base.Audio, cur.Audio, orig)
		if a == nil || b == nil || a.Lang != b.Lang {
			c.Warn(key, "Subtitles of the present file not taken over (%s): %s", p.Langs, "no common sound to check their timing")
			return nil
		}
		c.Step(key, "Checking that the subtitles line up", 0)
		r := c.sameSound(soundOf{basePath, a.Ordinal, base.Duration}, soundOf{curPath, b.Ordinal, cur.Duration},
			func(p float64) { c.Step(key, "Checking that the subtitles line up", p) })
		sync = &r
	}
	if !sync.OK {
		c.Warn(key, "Subtitles of the present file not taken over (%s): %s", p.Langs, sync.Reason)
		return nil
	}
	p.DelayMS, p.Scale = sync.DelayMS, sync.Scale
	c.Logf(key, "Subtitles of the present file kept in the new one: %s (delay %s ms)", p.Langs, fmt.Sprint(p.DelayMS))
	return p
}
