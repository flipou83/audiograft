package clients

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDirectIndexer(t *testing.T) {
	var last string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		last = r.URL.RawQuery
		if r.URL.Path != "/api" || r.FormValue("apikey") != "k" {
			w.Write([]byte(`<?xml version="1.0"?><error code="100" description="Incorrect user credentials"/>`))
			return
		}
		w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><rss xmlns:newznab="http://x"><channel>
<item><title>Film.2020.2160p &amp; more</title><guid>a1</guid><enclosure url="http://h/get?id=1&amp;apikey=k" length="10" type="application/x-nzb"/><newznab:attr name="size" value="5000"/></item>
<item><title>Torrent</title><link>magnet:?xt=1</link><newznab:attr name="seeders" value="7"/><newznab:attr name="infohash" value="ABC"/></item>
<item><title></title></item></channel></rss>`))
	}))
	defer srv.Close()
	d := &Direct{ID: -1000, Name: "mine", URL: srv.URL + "/", Key: "k", Proto: "usenet"}
	l, err := d.SearchOne(-1000, "{ImdbId:tt0133093}", false, 50, time.Second)
	if err != nil || len(l) != 2 {
		t.Fatal(l, err)
	}
	if !strings.Contains(last, "t=movie") || !strings.Contains(last, "imdbid=0133093") || strings.Contains(last, "q=") {
		t.Fatal(last)
	}
	if l[0].Size != 5000 || l[0].DownloadURL != "http://h/get?id=1&apikey=k" || *l[0].IndexerID != -1000 || l[0].Title != "Film.2020.2160p & more" {
		t.Fatalf("%+v", l[0])
	}
	if l[1].MagnetURL == "" || l[1].DownloadURL != "" || *l[1].Seeders != 7 {
		t.Fatalf("%+v", l[1])
	}
	d.SearchOne(-1000, "{TvdbId:71663} {Season:2}", true, 50, time.Second)
	if !strings.Contains(last, "t=tvsearch") || !strings.Contains(last, "season=2") {
		t.Fatal(last)
	}
	d.Key = "bad"
	if _, err := d.Test(); err == nil || strings.Contains(err.Error(), "bad") {
		t.Fatal(err)
	}
	x := Indexers{Own: []*Direct{d, {ID: -1001, Name: "b"}}, Skip: map[string]bool{"b": true}}
	if l, _ := x.List(); len(l) != 1 || l[0].Name != "mine" {
		t.Fatal(l)
	}
	x.Skip["mine"] = true
	if l, _ := x.List(); len(l) != 2 {
		t.Fatal("when all of them are left out, all are asked", l)
	}
}
