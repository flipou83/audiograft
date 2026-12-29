package engine

import (
	"encoding/json"
	"math"
	"path/filepath"
	"strconv"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/planner"
)

// Look adds to a line of the library what gives its colours and its flags: the video bit rate as a share of the Remux of the
// same film, and which French tracks are the ones of Québec.
func (c *Ctx) Look(it *Item, row map[string]any) {
	name, _ := row["path"].(string)
	list, _ := row["audio"].([]any)
	tracks := make([]media.AudioTrack, len(list))
	for i, x := range list {
		m, _ := x.(map[string]any)
		tracks[i].Lang, _ = m["lang"].(string)
		tracks[i].Title, _ = m["title"].(string)
	}
	for i, t := range media.MarkFrench(filepath.Base(name), tracks) {
		if m, ok := list[i].(map[string]any); ok && t.IsVFQ() {
			m["quebec"] = true
		}
	}
	v, _ := row["video"].(map[string]any)
	kbps, _ := v["kbps"].(float64)
	res, _ := v["res"].(string)
	length, _ := row["duration"].(float64)
	if kbps <= 0 || res == "" {
		return
	}
	if n := c.remuxShare(it, res, kbps, length); n > 0 {
		row["share"] = n
	}
}

// remuxShare is remembered: the versions of a film are read again only after another look at it.
func (c *Ctx) remuxShare(it *Item, res string, kbps, length float64) float64 {
	id := it.Key + "|" + res + "|" + strconv.FormatFloat(it.Checked, 'f', 0, 64)
	ref, ok := c.remuxOf.Load(id)
	if !ok {
		ref = c.remuxRates(it.Key, &planner.Source{Duration: length}, c.EffectivePrefs(*it), c.Config())[res].Ref
		c.remuxOf.Store(id, ref)
	}
	if r, _ := ref.(float64); r > 0 {
		return math.Round(kbps / r * 100)
	}
	return 0
}

const (
	sharesDone  = "shares_looked_at" // the shares it was done for
	sharesFirst = "shares_first"     // the files put back in line, before the others
	sharesView  = "shares_view"
)

// shareNow is the picture of a file already read, against the Remux.
type shareNow struct {
	v                  planner.Vid
	share, least, most float64 // in % (share 0 = no Remux is known)
}

func (s shareNow) thin() bool  { return s.share > 0 && s.share < s.least }
func (s shareNow) heavy() bool { return s.share > 1.02*s.most }

func (c *Ctx) shareOf(it *Item) (s shareNow) {
	var cur struct {
		Duration float64 `json:"duration"`
		Video    struct {
			Kbps  float64 `json:"kbps"`
			Res   string  `json:"res"`
			Codec string  `json:"codec"`
			HDR   string  `json:"hdr"`
		} `json:"video"`
	}
	if json.Unmarshal([]byte(it.Current), &cur) != nil || cur.Video.Kbps <= 0 {
		return
	}
	s.v = planner.Vid{Codec: cur.Video.Codec, Res: cur.Video.Res, HDR: cur.Video.HDR}
	rc := c.EffectivePrefs(*it).Video.RemuxCap
	s.least, s.most = planner.LeastShare(rc, s.v), planner.CapPercent(rc, s.v)
	s.share = c.remuxShare(it, s.v.Res, cur.Video.Kbps, cur.Duration)
	return
}

// lookAgainAtShares puts back in line, before the others, the files whose picture is under the least or over the most
// share of the Remux for its codec: once, and again when these shares are changed.
func (c *Ctx) lookAgainAtShares(cfg config.Map) {
	if !config.Bool(cfg, "preferences.video.remux_cap.enabled") || config.At(cfg, "preferences.video.remux_cap.mine") == false {
		return
	}
	b, _ := json.Marshal([]any{config.At(cfg, "preferences.video.remux_cap.shares"), config.At(cfg, "preferences.video.remux_cap.percent")})
	was := ""
	if c.DB.KVGet(sharesDone, &was); was == string(b) {
		return
	}
	var keys []string
	thin, heavy := 0, 0
	for _, it := range c.DB.DueItems(Now() + 1) {
		if it.Checked == 0 {
			continue
		}
		switch s := c.shareOf(&it); {
		case s.thin():
			thin++
		case s.heavy():
			heavy++
		default:
			continue
		}
		c.DB.UpdateItem(it.Key, F{"checked": 0, "last_names": 0})
		keys = append(keys, it.Key)
	}
	c.DB.KVSet(sharesFirst, keys)
	c.DB.KVSet(sharesDone, string(b))
	if len(keys) > 0 {
		c.Logf("", "%d files have a picture under your least share of the Remux and %d over the most: a better one is looked for, before the other files", thin, heavy)
	}
}

// SharesView is what the page of the shares shows: the usual Remux of the films here, and how many files stand at each
// share, by resolution and codec.
type SharesView struct {
	Kbps    map[string]float64          `json:"kbps"`  // the average video bit rate of the Remux, by resolution
	Films   map[string]int              `json:"films"` // of how many films
	Minutes float64                     `json:"minutes"`
	Files   map[string]map[string][]int `json:"files"` // [resolution][codec][share in %, 100 = and more]
	When    float64                     `json:"when"`
}

func (c *Ctx) Shares() (v SharesView) {
	c.DB.KVGet(sharesView, &v)
	return v
}

// measureShares works that out, once a day.
func (c *Ctx) measureShares() {
	if Now()-c.Shares().When < 86400 {
		return
	}
	v := SharesView{Kbps: map[string]float64{}, Films: map[string]int{}, Files: map[string]map[string][]int{}, When: Now()}
	long, films := 0.0, 0
	for _, it := range c.DB.ListItems() {
		s := c.shareOf(&it)
		if s.share <= 0 {
			continue
		}
		res, codec := planner.ShareGroup(s.v)
		if v.Files[res] == nil {
			v.Files[res] = map[string][]int{}
		}
		if v.Files[res][codec] == nil {
			v.Files[res][codec] = make([]int, 101)
		}
		v.Files[res][codec][min(100, int(s.share))]++
		var cur struct {
			Video struct {
				Kbps float64 `json:"kbps"`
			} `json:"video"`
		}
		_ = json.Unmarshal([]byte(it.Current), &cur)
		if it.App == "radarr" && (s.v.Res == "2160p" || s.v.Res == "1080p") {
			v.Kbps[res] += cur.Video.Kbps / s.share * 100
			v.Films[res]++
			long += lengthOf(it) / 60
			films++
		}
	}
	for res, n := range v.Films {
		v.Kbps[res] = math.Round(v.Kbps[res] / float64(n))
	}
	if films > 0 {
		v.Minutes = math.Round(long / float64(films))
	}
	c.DB.KVSet(sharesView, v)
}
