//go:build cgo

package engine

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
)

func TestTheOrderOfThePrograms(t *testing.T) {
	c, _ := newTestCtx(t)
	set := func(m config.Map) {
		if err := c.Cfg.Update(m); err != nil {
			t.Fatal(err)
		}
	}
	if l := TorrentClients(c.Config()); len(l) != 0 {
		t.Fatal("the address every new installation begins with is not a program:", l)
	}
	set(config.Map{"qbittorrent": config.Map{"url": "http://a:1", "username": "u"}, "qbittorrent2": config.Map{"url": "http://b:2"},
		"clients": config.Map{"t_x": config.Map{"kind": "deluge", "url": "http://c:3"}, "t_y": config.Map{"kind": "transmission", "url": "http://d:4", "rest": true},
			"t_z": config.Map{"kind": "qbittorrent", "url": "http://a:1/"}, "u_n": config.Map{"kind": "nzbget", "url": "http://e:5"}, "bad": config.Map{"kind": "x"}}})
	see := func(want string) {
		t.Helper()
		if got := fmt.Sprint(c.takers(true)); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
	if got := fmt.Sprint(TorrentClients(c.Config())); got != "[qbit qbit2 t_x t_y]" { // (t_z is the first one under another name)
		t.Fatal(got)
	}
	if got := fmt.Sprint(loaderIDs(UsenetLoaders(c.Config())), c.takers(false)); got != "[u_n] [u_n]" {
		t.Fatal(got)
	}
	see("[qbit qbit2 t_x]")
	// the fastest in the trial goes first, and a small difference afterwards changes nothing
	for id, v := range map[string]float64{"qbit": 10, "qbit2": 30, "t_x": 90} {
		c.DB.KVSet(loaderScore+id, loaderNote{Trial: v, At: Now()})
	}
	see("[t_x qbit2 qbit]")
	c.DB.KVSet(loaderScore+"qbit2", loaderNote{Trial: 95, At: Now()})
	see("[t_x qbit2 qbit]")
	// fast, but its VPN comes and goes
	c.DB.KVSet(clientHealth+"t_x", health{.4, Now()})
	see("[qbit2 qbit t_x]")
	// fast, but nothing ends well
	for range 20 {
		c.noteLoader("qbit2", false, 0)
		c.noteLoader("qbit", true, 20)
	}
	if l := c.takers(true); l[2] != "qbit2" {
		t.Error(l)
	}
	set(config.Map{"download": config.Map{"torrent_share": "order", "torrent_order": []any{"t_y", "t_x", "qbit2"}}})
	see("[t_x qbit2 qbit]")
	set(config.Map{"download": config.Map{"torrent_share": "share"}})
	c.DB.DlAdd("t_x", "h1", "radarr-1", "A", 1, "")
	c.DB.DlAdd("qbit2", "h2", "radarr-2", "B", 1, "")
	if l := c.takers(true); l[0] != "qbit" {
		t.Error("each in turn:", l)
	}
	// what it has is still its own when it rests, and one that is gone is not asked for anything
	if got := c.sameDownload("t_y"); len(got) != 4 {
		t.Error(got)
	}
	if err := c.Cfg.Forget("t_x"); err != nil || len(TorrentClients(c.Config())) != 3 {
		t.Error(err, TorrentClients(c.Config()))
	}
}

func TestTheSecretsOfThePrograms(t *testing.T) {
	c, _ := newTestCtx(t)
	_ = c.Cfg.Update(config.Map{"clients": config.Map{"t_x": config.Map{"kind": "deluge", "url": "http://c:3", "password": "very-secret"}}})
	if got := config.Str(c.Cfg.Masked(), "clients.t_x.password"); got != config.Mask {
		t.Error(got)
	}
	_ = c.Cfg.Update(config.Map{"clients": config.Map{"t_x": config.Map{"password": config.Mask, "name": "Two"}}})
	if config.Str(c.Config(), "clients.t_x.password") != "very-secret" || config.Str(c.Config(), "clients.t_x.name") != "Two" {
		t.Error(c.Config()["clients"])
	}
	found := false
	for _, s := range config.AllSecrets(c.Config()) {
		found = found || s == "very-secret"
	}
	if !found {
		t.Error("it would be written in the journal")
	}
}

func TestStrangeLoaders(t *testing.T) {
	q := func(host string, port int) clients.DownloadClient {
		return clients.DownloadClient{Kind: "qbittorrent", Enabled: true, Host: host, Port: port}
	}
	mine := []Loader{{Kind: "qbittorrent", URL: "http://192.168.1.19:8080"}}
	for i, x := range []struct {
		l    []clients.DownloadClient
		want int
	}{
		{[]clients.DownloadClient{q("qbittorrent", 9999)}, 0},                          // the only one on both sides
		{[]clients.DownloadClient{q("qbittorrent", 8080), q("192.168.1.19", 8085)}, 1}, // another one was added there
		{[]clients.DownloadClient{{Kind: "other", Enabled: true}}, 1},
		{[]clients.DownloadClient{{Kind: "deluge"}}, 0}, // switched off
	} {
		if got := StrangeLoaders(x.l, mine); len(got) != x.want {
			t.Error(i, got)
		}
	}
}

// Each one downloads the same torrent, its speed is noted, and nothing is left behind.
func TestTheTrial(t *testing.T) {
	c, _ := newTestCtx(t)
	file := []byte("d4:infod6:lengthi5e4:name1:a12:piece lengthi5e6:pieces20:aaaaaaaaaaaaaaaaaaaaee")
	hash := clients.TorrentHash(file)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			fmt.Fprint(w, `<a href="debian-edu-13.2.0-amd64-netinst.iso.torrent">x</a><a href="debian-13.2.0-amd64-netinst.iso.torrent">x</a>`)
			return
		}
		if r.URL.Path != "/debian-13.2.0-amd64-netinst.iso.torrent" {
			t.Error(r.URL.Path)
		}
		_, _ = w.Write(file)
	}))
	defer srv.Close()
	defer func(a string, b, d, e time.Duration) { trialPage, trialStart, trialRun, trialLook = a, b, d, e }(trialPage, trialStart, trialRun, trialLook)
	trialPage, trialStart, trialRun, trialLook = srv.URL+"/", 400*time.Millisecond, 500*time.Millisecond, 50*time.Millisecond
	type one struct {
		rate float64
		t0   time.Time
		in   bool
		log  []string
	}
	serve := func(o *one) string {
		return fakeQbitRaw(t, func(w http.ResponseWriter, r *http.Request) {
			_ = r.ParseMultipartForm(1 << 20)
			switch r.URL.Path {
			case "/api/v2/auth/login", "/api/v2/app/version":
				fmt.Fprint(w, "Ok.")
			case "/api/v2/torrents/add":
				o.in, o.t0 = true, time.Now()
				fmt.Fprint(w, "Ok.")
			case "/api/v2/torrents/delete":
				o.in = false
				o.log = append(o.log, r.FormValue("deleteFiles"))
			case "/api/v2/torrents/info":
				if !o.in {
					fmt.Fprint(w, "[]")
					return
				}
				fmt.Fprintf(w, `[{"hash":%q,"progress":0.1,"state":"downloading","downloaded":%d,"name":"a","category":"audiograft"}]`, hash, int(time.Since(o.t0).Seconds()*o.rate*1e6))
			default:
				fmt.Fprint(w, "{}")
			}
		})
	}
	a, b, d := &one{rate: 8}, &one{rate: 60}, &one{}
	_ = c.Cfg.Update(config.Map{"qbittorrent": config.Map{"url": serve(a), "username": "u"}, "qbittorrent2": config.Map{"url": serve(b)}, "clients": config.Map{"t_d": config.Map{"kind": "qbittorrent", "url": serve(d)}}})
	if !c.trialIsDue() {
		t.Error("none of them was ever tried")
	}
	if err := c.TryLoaders(); err != nil {
		t.Fatal(err)
	}
	if c.TryLoaders() == nil {
		t.Error("two at the same time")
	}
	for range 200 {
		if time.Sleep(50 * time.Millisecond); !c.Trial().On {
			break
		}
	}
	tr := c.Trial()
	if tr.On || tr.Error != "" || tr.MBs["qbit"] < 5 || tr.MBs["qbit"] > 11 || tr.MBs["qbit2"] < 40 || tr.MBs["qbit2"] > 80 || tr.MBs["t_d"] != -1 {
		t.Fatalf("%+v", tr)
	}
	for _, o := range []*one{a, b, d} {
		if o.in || fmt.Sprint(o.log) != "[true]" {
			t.Error("left behind:", o.in, o.log)
		}
	}
	if got := fmt.Sprint(c.takers(true)); got != "[qbit2 qbit t_d]" || c.trialIsDue() {
		t.Error(got)
	}
}
