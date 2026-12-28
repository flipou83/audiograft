package mux

import (
	"fmt"
	"strings"
	"testing"
)

const treatDoc = `{"container":{"properties":{"title":"www.site.com"}},"tracks":[
{"id":0,"type":"video","codec":"HEVC","properties":{"track_name":"RLS"}},{"id":1,"type":"audio","codec":"DTS","properties":{}},
{"id":2,"type":"subtitles","properties":{"language":"eng","codec_id":"S_TEXT/UTF8","flag_hearing_impaired":true}},
{"id":3,"type":"subtitles","properties":{"language":"eng","codec_id":"S_TEXT/ASS"}},
{"id":4,"type":"subtitles","properties":{"language":"fre","codec_id":"S_HDMV/PGS"}},
{"id":5,"type":"subtitles","properties":{"language":"fre","codec_id":"S_TEXT/UTF8","forced_track":true}},
{"id":6,"type":"subtitles","properties":{"language":"ger","codec_id":"S_TEXT/UTF8"}},
{"id":7,"type":"subtitles","properties":{"language":"eng","codec_id":"S_TEXT/UTF8","track_name":"Commentary"}}],
"attachments":[{"id":1,"content_type":"font/ttf","file_name":"a.ttf"},{"id":2,"content_type":"image/jpeg","file_name":"cover.jpg"}]}`

func TestTheTreatmentOfTheSubtitles(t *testing.T) {
	plan := func(w Treat) *Clean {
		c, err := planTreat([]byte(treatDoc), w)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	c := plan(Treat{Subs: true, Langs: []string{"fra", "eng"}, NoSDH: true, NoImages: true, InOrder: true})
	if fmt.Sprint(c.KeepSubs, c.SubOrder, c.DropSubs) != "[3 4 5] [4 5 3] 3" { // the only complete French one stays, although it is made of images
		t.Fatal(c.KeepSubs, c.SubOrder, c.DropSubs)
	}
	if c = plan(Treat{Subs: true, Langs: []string{"eng"}, Refused: []string{"fra"}, Others: true, NoForced: true}); fmt.Sprint(c.KeepSubs) != "[2 3 6]" || c.SubOrder != nil {
		t.Fatal(c)
	}
	if c = plan(Treat{Fonts: true}); c.DropFonts != 0 || c.Any() {
		t.Fatal("a subtitle uses the fonts", c)
	}
	c = plan(Treat{Subs: true, Langs: []string{"fra"}, Fonts: true, Title: true, Tags: true, Posters: true})
	if p, a := c.Left(1, 1); c.DropFonts != 1 || !c.Titled || p != 0 || a != 0 {
		t.Fatal(c, p, a)
	}
	if s := strings.Join(c.args(), "|"); s != "--subtitle-tracks|4,5|--no-attachments|--title||--track-name|0:|--no-global-tags|--no-track-tags" {
		t.Fatal(s)
	}
	if c = plan(Treat{Title: true}); c.Any() || len(c.args()) == 0 {
		t.Fatal("a title alone is no reason to write the film again")
	}
}
