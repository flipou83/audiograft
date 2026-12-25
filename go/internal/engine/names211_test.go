//go:build cgo

package engine

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/releases"
)

// "The French Dispatch" is no French version: its French was never looked for, every version seemed to have it.
func TestATitleIsNoLanguage(t *testing.T) {
	fra := []string{"fra"}
	for name, want := range map[string]bool{
		"The.French.Dispatch.2021.1080p.BluRay.x264-GRP":            false,
		"The.French.Dispatch.2021.MULTi.VFF.1080p.BluRay.x264-GRP":  true,
		"The.French.Dispatch.2021.TRUEFRENCH.1080p.BluRay.x264-GRP": true,
		"French.Kiss.1995.1080p.WEB.H264-GRP":                       false,
		"Dual.2022.1080p.WEB.H264-GRP":                              false,
		"Dual.2022.MULTi.1080p.WEB.H264-GRP":                        true,
		"Film.FRENCH.BluRay.720p.2016":                              true,
		"Show.French.Village.S01E02.1080p.WEB.H264-GRP":             false,
		"Show.S01E02.FRENCH.1080p.WEB.H264-GRP":                     true,
	} {
		if got := HasNeededLanguage(Rel{Title: name}, "eng", fra); got != want {
			t.Errorf("%s: French %v", name, got)
		}
	}
	r := Rel{Title: "Dual.2022.1080p.WEB.H264-GRP"}
	if c := curiosityClass(r, releases.ParseTitle(r.Title, nil, "eng", nil), "eng", fra); c != 2 {
		t.Errorf("nothing is known of its sound: %d", c)
	}
	v := huntVersion{r: Rel{Title: "Cam.2018.1080p.NF.WEB-DL.DDP5.1.H.264-GRP", Protocol: "usenet"}, audio: []media.AudioTrack{{Lang: "eng", Cls: "ddp", Channels: 6}}}
	if n := huntRank(v, []string{"eng"}, map[string]map[string]bool{}, map[string]map[string]bool{}, "eng"); n != 1 {
		t.Errorf("'Cam' is a film, not a copy made in a cinema: %d", n)
	}
}

// What was understood of a name is worked out again at each search: only what was read in the file is kept.
func TestANameIsReadAgainAtEachSearch(t *testing.T) {
	c, _ := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"sabnzbd": config.Map{"enabled": true, "url": "http://127.0.0.1:1", "api_key": "k"}})
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film (2020)", "path": "/x.mkv"})
	r := Rel{GUID: "g", Title: "Film.2020.1080p.WEB-DL.AAC2.0.H.264-GRP", Protocol: "usenet", DownloadURL: "http://x/1", Size: 5 << 30}
	seen := Rel{GUID: "m", Title: "Film.2020.1080p.WEB-DL.DDP5.1.H.264-GRP", Protocol: "usenet", DownloadURL: "http://x/2", Size: 6 << 30}
	c.DB.SaveRelease("radarr-1", r)
	c.DB.SaveRelease("radarr-1", seen)
	old := releases.View{Video: releases.VideoGuess{Codec: "h264", Res: "1080p"}, Audio: []media.AudioTrack{}} // written by an older Audiograft
	c.DB.SetReleaseInfo("radarr-1", "g", old, -1)
	read := releases.View{Video: releases.VideoGuess{Codec: "h264", Res: "1080p"}, Audio: []media.AudioTrack{{Lang: "fra", Cls: "ddp_atmos"}}, Probed: 2}
	c.DB.SetReleaseInfo("radarr-1", "m", read, 2)
	l := &shortlist{c: c, cfg: c.Config(), key: "radarr-1", item: *c.DB.GetItem("radarr-1"), orig: "eng"}
	if err := l.filter([]Rel{r, seen}, func(string) bool { return false }); err != nil {
		t.Fatal(err)
	}
	if len(l.keep) != 2 || soundsOf(l.keep[0].view) != "eng aac" || soundsOf(l.keep[1].view) != "fra ddp_atmos" {
		t.Errorf("%+v", l.keep)
	}
}

// "VF2" is the French of France and the one of Québec together (TRaSH Guides), and "VFF.VFQ" says so in full.
func TestTwoFrenchVoicesHoldTheVFQ(t *testing.T) {
	for name, want := range map[string]bool{
		"Is.God.Is.2026.MULTi.VF2.HDR.2160p.WEB.H265-SUPPLY": true,
		"Film.2020.MULTi.VFF.VFQ.1080p.BluRay.x264-GRP":      true,
		"Film.2020.MULTi.VFQ.1080p.BluRay.x264-GRP":          true,
		"Film.2020.VFQ.1080p.WEB.H264-GRP":                   true,
		"Film.2020.MULTi.VFF.1080p.BluRay.x264-GRP":          false,
		"Film.2020.MULTi.VFI.1080p.BluRay.x264-GRP":          false,
	} {
		for _, first := range []string{"English", "French"} {
			v := releases.ParseTitle(name, []string{first}, "eng", nil)
			vfq := false
			for _, a := range announcedVFQ(name, 0, v.Audio) {
				vfq = vfq || a.IsVFQ()
			}
			if vfq != want {
				t.Errorf("%s (%s first): VFQ %v", name, first, vfq)
			}
		}
		for _, a := range announcedVFQ(name, 2, []media.AudioTrack{{Lang: "eng", Cls: "ddp"}}) {
			if a.IsVFQ() {
				t.Errorf("%s was read: it has no French", name)
			}
		}
	}
}

// The numbers of the episodes, as Sonarr reads them.
func TestTheEpisodesOfAName(t *testing.T) {
	for name, want := range map[string]string{
		"Show.S02E05.1080p":                           "2:5,",
		"Show.S02E05E06.1080p":                        "2:5,6,",
		"Show.S02E05-E06.1080p":                       "2:5,6,",
		"Show.S02E05-06.1080p":                        "2:5,6,",
		"Show - S07E22 - S07E23 - Title [HDTV-720p]":  "7:22,23,",
		"Show.S03E01.S03E02.720p.HDTV.X264-DIMENSION": "3:1,2,",
		"S02E03-04-05.720p.BluRay-FUTV":               "2:3,4,5,",
		"Show - S41 E10478 - 2014-08-15":              "41:10478,",
		"Show.S2024E05.1080p":                         "2024:5,",
		"Show.S01E05-1080p.WEB":                       "1:5,",
		"Show.S01E05-2160p.WEB":                       "1:5,",
		"Film.2020.1080p":                             "",
	} {
		if got := episodesIn(name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}

// A series counted by years is announced like the others.
func TestTheNewsOfASeriesCountedByYears(t *testing.T) {
	for title, name := range map[string]string{"Show S2024E05": "Show.S2024E05.1080p.WEB.H264-GRP", "Soap S41E10478": "Soap.S41E10478.1080p.WEB.H264-GRP"} {
		of := newsKeysOf(Item{App: "sonarr", Title: title})
		if in := newsKeysIn(name); len(in) == 0 || !slices.Contains(of, in[0]) {
			t.Errorf("%s: %v, the file is %v", name, in, of)
		}
	}
}

func TestARangeOfEpisodesHoldsThemAll(t *testing.T) {
	for name, want := range map[string]string{"Show.S01E01-E03": "1:1,2,3,", "Show (S15E06-08) City": "15:6,7,8,", "Show-S12E13-3_Acts_of_God": "12:13,",
		"Show.S01E00.S01E01": "1:0,1,", "Show.S01E05.S02E06": "1:5,", "Show.S01E05.720": "1:5,", "Show.S01E05-1080": "1:5,"} {
		if got := episodesIn(name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}

// The map promises only what the search would take: not the picture of a refused version, nor another cut of the film.
func TestTheMapPromisesWhatWouldBeTaken(t *testing.T) {
	c, _, _ := setup(t, nil)
	now := `{"duration":5400,"video":{"codec":"h264","res":"1080p","hdr":"sdr","kbps":3000},"audio":[{"cls":"ddp","lang":"eng","channels":6,"bitrate":640000}]}`
	better := func(path string, r Rel) string {
		r.Protocol, r.Size, r.DownloadURL, r.Languages = "usenet", 9e9, "http://x", []string{"English"}
		c.DB.UpdateItem("radarr:1", F{"current": now, "path": path})
		return c.mapOne(*c.DB.GetItem("radarr:1"), []Rel{r}).Text
	}
	if better("/x/Film.2000.1080p.mkv", Rel{GUID: "a", Title: "Film.2000.1080p.BluRay.DDP5.1.x265-NEW"}) == "" {
		t.Fatal("an ordinary better version is promised")
	}
	if s := better("/x/Film.2000.1080p.mkv", Rel{GUID: "b", Title: "Film.2000.2160p.AI.Upscaled.HDR.DDP5.1.x265-NEW"}); s != "" {
		t.Error("an upscale is promised:", s)
	}
	if s := better("/x/Film.2000.1080p.mkv", Rel{GUID: "c", Title: "Film.2000.1080p.BluRay.DDP5.1.x265-BAD", CFScore: -10000}); s != "" {
		t.Error("a version the profile refuses is promised:", s)
	}
	if s := better("/x/Film.2000.Extended.1080p.mkv", Rel{GUID: "d", Title: "Film.2000.1080p.BluRay.DDP5.1.x265-NEW"}); s != "" {
		t.Error("another cut is promised:", s)
	}
	if better("/x/Film.2000.Extended.1080p.mkv", Rel{GUID: "e", Title: "Film.2000.Extended.1080p.BluRay.DDP5.1.x265-NEW"}) == "" {
		t.Error("the same cut is promised")
	}
}

// What the first questions brought from the indexers at home is kept when a later one finds the language.
func TestTheFirstAnswersFromHomeAreKept(t *testing.T) {
	c, _ := newTestCtx(t)
	pr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch q := r.URL.Query().Get("query"); {
		case strings.HasSuffix(r.URL.Path, "/indexer"):
			fmt.Fprint(w, `[{"id":1,"name":"Spottarr","enable":true,"protocol":"usenet","fields":[{"name":"baseUrl","value":"http://192.168.1.19:8383"}]}]`)
		case strings.HasSuffix(r.URL.Path, "/search") && q == "q1":
			fmt.Fprint(w, `[{"guid":"a","title":"Film.2000.2160p.WEB-GRP","size":9,"protocol":"usenet","indexerId":1}]`)
		case strings.HasSuffix(r.URL.Path, "/search") && q == "q2":
			fmt.Fprint(w, `[{"guid":"b","title":"Film.2000.FRENCH.1080p.WEB-GRP","size":9,"protocol":"usenet","indexerId":1}]`)
		case strings.HasSuffix(r.URL.Path, "/parse"):
			fmt.Fprint(w, `{"movie":{"id":7}}`)
		default:
			fmt.Fprint(w, `[]`)
		}
	}))
	defer pr.Close()
	_ = c.Cfg.Update(config.Map{"prowlarr": config.Map{"enabled": true, "url": pr.URL, "api_key": "k"}, "radarr": config.Map{"url": pr.URL, "api_key": "k"}})
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film", "arr_id": 7})
	got := c.tierSearch("radarr-1", *c.DB.GetItem("radarr-1"), tier{"words", []string{"q1", "q2"}}, func(l []Rel) bool {
		return slices.ContainsFunc(l, func(r Rel) bool { return HasNeededLanguage(r, "eng", []string{"fra"}) })
	})
	if len(got) != 2 {
		t.Errorf("%+v", got)
	}
}

// The question is written like the names of the versions, as Radarr and Sonarr do: no accent, no apostrophe, no sign.
func TestTheQuestionIsWrittenLikeTheNames(t *testing.T) {
	for title, want := range map[string]string{
		"Mr. Holland's Opus (1995)":            "Mr Hollands Opus 1995",
		"Fast & Furious (2009)":                "Fast and Furious 2009",
		"OSS 117: Cairo, Nest of Spies (2006)": "OSS 117 Cairo Nest of Spies 2006",
		"Les Évadés":                           "Les Evades",
		"L'Arnacœur":                           "L Arnacoeur", // L.Arnacoeur.2010.FRENCH
		"Jusqu’à toi":                          "Jusqua toi",
		"I'm Not There (2007)":                 "Im Not There 2007",
		"WALL·E (2008)":                        "WALL E 2008",
		"50/50 (2011)":                         "50 50 2011",
		"The Man from U.N.C.L.E. (2015)":       "The Man from U N C L E 2015",
		"Show S02E05":                          "Show S02E05",
		"千と千尋 (2001)":                          "千と千尋 2001",
	} {
		if got := SearchQuery(title); got != want {
			t.Errorf("%s: %q, want %q", title, got, want)
		}
	}
}

// tvServer is Sonarr and Prowlarr at once: an indexer that only answers when all the words asked for are in the name.
func tvServer(t *testing.T, seriesType string, names []string, episodes string) (*Ctx, *[]string) {
	c, _ := newTestCtx(t)
	asked := &[]string{}
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, q := r.URL.Path, r.URL.Query()
		switch {
		case strings.HasSuffix(p, "/indexer"):
			fmt.Fprint(w, `[{"id":1,"name":"Geek","enable":true,"protocol":"usenet","fields":[{"name":"baseUrl","value":"https://geek.info"}]}]`)
		case strings.HasSuffix(p, "/search"):
			mu.Lock()
			*asked = append(*asked, q.Get("query"))
			mu.Unlock()
			var l []string
			for i, n := range names {
				all := true
				for _, x := range strings.Fields(strings.ToLower(q.Get("query"))) {
					all = all && slices.ContainsFunc(strings.Fields(newsName(n)), func(y string) bool { return strings.HasPrefix(y, x) })
				}
				if all {
					l = append(l, fmt.Sprintf(`{"guid":"g%d","title":%q,"size":9000,"protocol":"usenet","indexerId":1,"downloadUrl":"http://x/%d"}`, i, n, i))
				}
			}
			fmt.Fprintf(w, "[%s]", strings.Join(l, ","))
		case strings.HasSuffix(p, "/parse"):
			fmt.Fprintf(w, `{"series":{"id":3},"episodes":[%s],"languages":[{"name":"English"}]}`, episodes)
		case strings.HasSuffix(p, "/series/3"):
			fmt.Fprintf(w, `{"id":3,"title":"Show","seriesType":%q}`, seriesType)
		case strings.HasSuffix(p, "/episode/41"):
			fmt.Fprint(w, `{"id":41,"airDate":"2024-01-15","absoluteEpisodeNumber":27}`)
		default:
			fmt.Fprint(w, `[]`)
		}
	}))
	t.Cleanup(srv.Close)
	_ = c.Cfg.Update(config.Map{"prowlarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"},
		"sonarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}, "sabnzbd": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
	return c, asked
}

// Anime are posted by the number of the episode since the beginning, daily shows by their date.
func TestAnimeAndDailyShowsAreAskedByTheirNumber(t *testing.T) {
	two := 2
	for _, x := range []struct {
		kind, name string
		found      int
	}{{"anime", "[Grp] Show - 27 (1080p HEVC FLAC)", 1}, {"daily", "Show.2024.01.15.1080p.WEB.H264-GRP", 1}, {"standard", "Show.2024.01.15.1080p.WEB.H264-GRP", 0},
		{"anime", "Show.S02E03.1080p.WEB.H264-GRP", 1}} {
		c, asked := tvServer(t, x.kind, []string{x.name}, `{"id":41}`)
		it := Item{Key: "sonarr-9", App: "sonarr", ArrID: 9, SearchID: 41, SeriesID: 3, Season: &two, Title: "Show S02E03"}
		c.DB.UpsertItem(it.Key, F{"app": "sonarr", "title": it.Title})
		if got := c.ProwlarrReleases(it.Key, it); len(got) != x.found {
			t.Errorf("%s, %s: %d found, asked %q", x.kind, x.name, len(got), *asked)
		}
	}
}

// A file that holds two episodes is improved by a version that holds the same two: that is no season.
func TestAVersionWithTheSameTwoEpisodesIsNoSeason(t *testing.T) {
	two := 2
	for path, season := range map[string]bool{"/tv/Show - S02E03-E04.mkv": false, "/tv/Show - S02E03.mkv": true, "/tv/Show - S02E03E04E05.mkv": true} {
		c, _ := tvServer(t, "standard", []string{"Show.S02E03E04.1080p.WEB.H264-GRP"}, `{"id":41},{"id":42}`)
		it := Item{Key: "sonarr-9", App: "sonarr", ArrID: 9, SearchID: 41, SeriesID: 3, Season: &two, Title: "Show S02E03", Path: path}
		c.DB.UpsertItem(it.Key, F{"app": "sonarr", "title": it.Title})
		if got := c.ProwlarrReleases(it.Key, it); len(got) != 1 || got[0].FullSeason != season {
			t.Errorf("%s: %+v", path, got)
		}
	}
}
