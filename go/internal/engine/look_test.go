//go:build cgo

package engine

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/planner"
	"github.com/flipou83/audiograft/internal/releases"
)

// a small news server holding one file, cut in articles; missing(i) says which ones are gone
type newsroom struct {
	bodies  map[string][]byte
	pass    string
	logins  int
	fetched int
}

func (n *newsroom) post(data []byte, missing func(i int) bool) string {
	n.bodies = map[string][]byte{}
	const art = 100_000
	var nzb strings.Builder
	nzb.WriteString(`<?xml version="1.0" encoding="iso-8859-1"?><nzb><file subject="&quot;a8f3.mkv&quot; yEnc"><segments>`)
	for i, p := 0, 0; p < len(data); i, p = i+1, p+art {
		d := data[p:min(len(data), p+art)]
		var o bytes.Buffer
		fmt.Fprintf(&o, "=ybegin part=%d line=128 size=%d name=a8f3.mkv\r\n=ypart begin=%d end=%d\r\n", i+1, len(data), p+1, p+len(d))
		col := 0
		for _, b := range d {
			c := b + 42
			if c == 0 || c == '\n' || c == '\r' || c == '=' || (col == 0 && c == '.') {
				o.WriteByte('=')
				c += 64
			}
			o.WriteByte(c)
			if col++; col >= 128 {
				o.WriteString("\r\n")
				col = 0
			}
		}
		o.WriteString("\r\n=yend size=1\r\n")
		id := fmt.Sprintf("%d@x", i)
		if !missing(i) {
			n.bodies[id] = o.Bytes()
		}
		fmt.Fprintf(&nzb, `<segment bytes="%d" number="%d">%s</segment>`, art, i+1, id)
	}
	nzb.WriteString(`</segments></file></nzb>`)
	return nzb.String()
}

func (n *newsroom) serve(l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			fmt.Fprint(c, "200 hi\r\n")
			s := bufio.NewScanner(c)
			for s.Scan() {
				w := strings.Fields(s.Text())
				id := strings.Trim(w[len(w)-1], "<>")
				b, ok := n.bodies[id]
				switch {
				case w[0] == "AUTHINFO" && w[1] == "USER":
					fmt.Fprint(c, "381 password?\r\n")
				case w[0] == "AUTHINFO":
					n.logins++
					if w[2] != n.pass {
						fmt.Fprint(c, "481 wrong password\r\n")
						return
					}
					fmt.Fprint(c, "281 ok\r\n")
				case !ok:
					fmt.Fprint(c, "430 no such article\r\n")
				case w[0] == "STAT":
					fmt.Fprint(c, "223 0\r\n")
				default:
					n.fetched++
					fmt.Fprint(c, "222 body\r\n")
					_, _ = c.Write(b)
					fmt.Fprint(c, ".\r\n")
				}
			}
		}()
	}
}

func TestLookAtTheStartOfAUsenetVersion(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	c, dir := newTestCtx(t)
	film := filepath.Join(dir, "film.mkv")
	if out, err := exec.Command("ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc2=s=1920x1080:d=12", "-f", "lavfi", "-i", "sine=d=12", "-f", "lavfi", "-i", "sine=f=900:d=12",
		"-map", "0", "-map", "1", "-map", "2", "-c:v", "mpeg4", "-q:v", "1", "-c:a:0", "ac3", "-ac:a:0", "6", "-c:a:1", "flac", "-metadata:s:a:0", "language=eng", "-metadata:s:a:1", "language=fra", film).CombinedOutput(); err != nil {
		t.Skip(string(out))
	}
	data, _ := os.ReadFile(film)
	if len(data) < 13<<20 {
		t.Fatalf("the test film is too small: %d", len(data))
	}
	news := &newsroom{pass: "good"}
	nzb := news.post(data, func(int) bool { return false })
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go news.serve(l)
	port := l.Addr().(*net.TCPAddr).Port
	grabs, downloads, uploads := 0, 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case r.URL.Path == "/nzb":
			grabs++
			fmt.Fprint(w, nzb)
		case r.Method == "POST":
			_ = r.ParseMultipartForm(1 << 20)
			if r.FormValue("mode") == "addfile" && r.FormValue("apikey") == "k" && len(r.MultipartForm.File["name"]) == 1 {
				uploads++
				fmt.Fprint(w, `{"status":true,"nzo_ids":["n1"]}`)
			}
		case q.Get("mode") == "get_config":
			fmt.Fprintf(w, `{"config":{"servers":[{"host":"127.0.0.1","port":%d,"ssl":0,"username":"me","password":"****","enable":1},{"host":"off","enable":0}]}}`, port)
		case q.Get("mode") == "addurl":
			downloads++
			fmt.Fprint(w, `{"status":false}`)
		default:
			fmt.Fprint(w, `{"queue":{"slots":[]},"history":{"slots":[]}}`)
		}
	}))
	defer srv.Close()
	// only the password was typed: the rest comes from SABnzbd
	_ = c.Cfg.Update(config.Map{"sabnzbd": config.Map{"enabled": true, "url": srv.URL, "api_key": "k", "category": "audiograft"},
		"usenet": config.Map{"enabled": true, "password": "good"}})
	lookOff.until = time.Time{}
	item := Item{Key: "radarr:1", App: "radarr", Title: "Film"}
	c.DB.UpsertItem(item.Key, F{"app": "radarr", "title": "Film"})
	name := "Film.2020.2160p.WEB-DL.DDP5.1.x265-GRP"
	raw := Rel{GUID: "g1", Title: name, Protocol: "usenet", Size: 5e9, DownloadURL: srv.URL + "/nzb"}
	c.DB.SaveRelease(item.Key, raw)
	guess := releases.ParseTitle(name, nil, "eng", nil)
	c.DB.SetReleaseInfo(item.Key, "g1", guess, -1)
	row := func() Release { return c.DB.ListReleases(item.Key)[0] }

	if m, err := c.TestUsenet("", "", "good"); err != nil {
		t.Fatal(m, err)
	}
	v, err := c.measure(item.Key, item, row())
	if err != nil {
		t.Fatal(err)
	}
	if v.Probed != 2 || len(v.Audio) != 2 || v.Audio[0].Cls != "ac3" || v.Audio[1].Lang != "fra" || v.Video.Res != "1080p" || v.Video.Kbps != nil {
		t.Fatalf("%+v", v)
	}
	if downloads+uploads != 0 || news.fetched*100_000 > 12<<20 {
		t.Fatalf("%d downloads, %d articles read", downloads+uploads, news.fetched)
	}

	// before a download: the name lied (4K HEVC, really 1080p MPEG4), so the plan is made again, once
	cand := &Cand{S: &planner.Source{ID: "g1", Title: name, Video: vidOfGuess(guess.Video), Tracks: guess.Audio}, Raw: raw}
	looked, failed := map[string]bool{}, map[string]bool{}
	if !c.lookBefore(item.Key, item, []*Cand{cand}, []string{"g1"}, looked, failed, 7000) {
		t.Fatal("the plan must be made again")
	}
	if cand.S.Video.Res != "1080p" || len(cand.S.Tracks) != 2 || len(failed) != 0 {
		t.Fatalf("%+v", cand.S)
	}
	if c.lookBefore(item.Key, item, []*Cand{cand}, []string{"g1"}, looked, failed, 7000) {
		t.Fatal("looked at twice")
	}
	if grabs != 1 {
		t.Fatalf("the indexer was asked %d times", grabs)
	}
	// the chosen version goes to SABnzbd with the NZB already here
	if h, err := c.StartDownload(raw, item, name, "t", "g1"); err != nil || h.ID != "n1" || uploads != 1 || grabs != 1 {
		t.Fatalf("%+v %v uploads=%d grabs=%d", h, err, uploads, grabs)
	}

	// a third of the articles are gone: SABnzbd could never finish it
	nzb = news.post(data, func(i int) bool { return i%3 == 1 })
	raw.GUID, raw.DownloadURL = "g2", srv.URL+"/nzb?2"
	c.DB.SaveRelease(item.Key, raw)
	cand2 := &Cand{S: &planner.Source{ID: "g2", Title: name}, Raw: raw}
	if !c.lookBefore(item.Key, item, []*Cand{cand2}, []string{"g2"}, looked, failed, 7000) || !failed["g2"] || !c.DB.TriedGuids(item.Key)["g2"] {
		t.Fatal("an incomplete version must be refused before the download")
	}

	// a wrong password is tried once, then nothing is asked for an hour
	_ = c.Cfg.Update(config.Map{"usenet": config.Map{"password": "bad"}})
	news.logins = 0
	if _, err := c.LookUsenet(item.Key, row()); err == nil {
		t.Fatal("a wrong password must fail")
	}
	if c.looksOn() || news.logins != 1 {
		t.Fatalf("still on after a refusal (%d logins)", news.logins)
	}
	lookOff.until = time.Time{}
	b, _ := json.Marshal(c.Cfg.Masked()["usenet"])
	if strings.Contains(string(b), "bad") {
		t.Fatal("the password reaches the page")
	}
}
