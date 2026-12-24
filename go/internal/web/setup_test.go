//go:build cgo

package web

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/sqlite"
)

func TestTheAssistantOnlyOpensOnANewInstallation(t *testing.T) {
	c := config.Defaults()
	if !setupNeeded(c) || connected(c, "qbittorrent") {
		t.Fatal("a new installation needs it, and nothing is connected")
	}
	for _, m := range []config.Map{{"radarr": config.Map{"enabled": true}}, {"sonarr": config.Map{"enabled": true}}, {"search_confirmed": true}, {"setup": config.Map{"done": true}}} {
		if setupNeeded(m) {
			t.Fatal(m)
		}
	}
}

func radarrZip(t *testing.T) []byte {
	p := filepath.Join(t.TempDir(), "radarr.db")
	d, err := sqlite.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"CREATE TABLE DownloadClients(Id INTEGER, Enable INTEGER, Implementation TEXT, Settings TEXT)",
		`INSERT INTO DownloadClients VALUES(1,1,'Sabnzbd','{"host":"127.0.0.1","port":1,"apiKey":"sabkey","useSsl":false}')`,
		`INSERT INTO DownloadClients VALUES(2,0,'QBittorrent','{"host":"off"}')`,
		`INSERT INTO DownloadClients VALUES(3,1,'QBittorrent','{"host":"box","port":"8099","username":"me","password":"pw"}')`} {
		if err := d.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	_ = d.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	d.Close()
	b, _ := os.ReadFile(p)
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	w, _ := z.Create("radarr.db")
	w.Write(b)
	w, _ = z.Create("config.xml")
	w.Write([]byte("<Config><Port>7878</Port><UrlBase>/radarr</UrlBase><ApiKey>arrkey</ApiKey></Config>"))
	z.Close()
	return buf.Bytes()
}

func TestBackupsAreRead(t *testing.T) {
	dir := t.TempDir()
	read := func(b []byte) []imported {
		p := filepath.Join(dir, "f")
		os.WriteFile(p, b, 0o600)
		l, _ := parseBackup(p, dir)
		return l
	}
	l := read(radarrZip(t))
	if len(l) != 3 || l[0].Svc != "radarr" || l[0].Key != "arrkey" || l[0].Base != "/radarr" || l[1].Key != "sabkey" || l[1].URLs[0] != "http://127.0.0.1:1" ||
		l[2].URLs[0] != "http://box:8099" || l[2].Pass != "pw" {
		t.Fatalf("%+v", l)
	}
	l = read([]byte("__version__ = 19\n[misc]\nport = 8080\napi_key = abc\n[servers]\n[[news.x]]\nhost = news.x\nusername = u\npassword = \"p w\"\n[categories]\n[[a]]\npassword = no\n"))
	if len(l) != 2 || l[0].Key != "abc" || l[1].Svc != "usenet" || l[1].Pass != "p w" {
		t.Fatalf("%+v", l)
	}
	l = read([]byte("[Preferences]\nWebUI\\Port=8085\nWebUI\\Username=joe\nWebUI\\Password_PBKDF2=\"@x\"\n"))
	if len(l) != 1 || l[0].Port != "8085" || l[0].User != "joe" || l[0].Pass != "" {
		t.Fatalf("%+v", l)
	}
	if _, err := parseBackup(func() string { p := filepath.Join(dir, "g"); os.WriteFile(p, []byte("hello"), 0o600); return p }(), dir); err == nil {
		t.Fatal("anything else is refused")
	}
}

func TestABackupNeverReplacesAConnectionThatWorks(t *testing.T) {
	s, _ := protectServer(t)
	old := ConfigDir
	ConfigDir = t.TempDir()
	defer func() { ConfigDir = old }()
	_ = s.Cfg.Update(config.Map{"radarr": config.Map{"enabled": true, "url": "http://mine:7878", "api_key": "mykey"}, "sabnzbd": config.Map{"enabled": false}})
	req := httptest.NewRequest("POST", backupPath, bytes.NewReader(radarrZip(t)))
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	out := rec.Body.String()
	var j struct {
		OK    bool
		Found []map[string]any
	}
	if json.Unmarshal([]byte(out), &j) != nil || !j.OK || len(j.Found) != 3 {
		t.Fatal(out)
	}
	if strings.Contains(out, "arrkey") || strings.Contains(out, "sabkey") || strings.Contains(out, "\"pw\"") {
		t.Fatal("a secret was sent to the page: " + out)
	}
	c := s.Cfg.Get()
	if config.Str(c, "radarr.url") != "http://mine:7878" || config.Str(c, "radarr.api_key") != "mykey" || j.Found[0]["state"] != "kept" {
		t.Fatal("the working connection was changed")
	}
	if config.Str(c, "sabnzbd.api_key") != "sabkey" || config.Bool(c, "sabnzbd.enabled") || j.Found[1]["state"] != "address" {
		t.Fatal("a program that does not answer keeps its key but is not turned on", out)
	}
	if connected(c, "qbittorrent") {
		t.Fatal("a qBittorrent that does not answer is not set up")
	}
	if l, _ := filepath.Glob(filepath.Join(ConfigDir, "import-*")); len(l) != 0 {
		t.Fatal("the file sent is not kept", l)
	}
}

func TestTheProgramsAreFound(t *testing.T) {
	fake := func(title, api string) (string, int) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api" {
				io.WriteString(w, api)
				return
			}
			io.WriteString(w, "<html><head><title>"+title+"</title></head></html>")
		}))
		t.Cleanup(srv.Close)
		_, p, _ := net.SplitHostPort(srv.Listener.Addr().String())
		n, _ := strconv.Atoi(p)
		return srv.URL, n
	}
	old := ports
	defer func() { ports = old }()
	ru, rp := fake("Radarr", "")
	_, xp := fake("Router", "nothing")
	su, sp := fake("Login", `{"version":"4.5.1"}`)
	ports = []int{rp, xp, sp, 1}
	l := findPrograms(context.Background(), []string{"127.0.0.1", "localhost"}, false)
	if len(l) != 2 || l[0].Svc != "radarr" || l[0].URL != ru || l[1].Svc != "sabnzbd" || l[1].URL != su || l[1].Version != "4.5.1" {
		t.Fatalf("%+v", l)
	}
	f := filepath.Join(t.TempDir(), "route")
	os.WriteFile(f, []byte("Iface\tDestination\tGateway\neth0\t00000000\t0100A8C0\t0003\n"), 0o600)
	if g := gateway(f); g != "192.168.0.1" {
		t.Fatal(g)
	}
}
