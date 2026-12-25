//go:build cgo

package web

import (
	"archive/zip"
	"bufio"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/engine"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/sqlite"
)

// The start-up assistant: what it needs from the server. It finds the other programs on the network, reads their
// backups, looks at the machine, and says whether it should open by itself. Its answers are ordinary settings.

const (
	backupPath = "/api/setup/backup"
	backupMax  = 2 << 30 // the database of a big library
)

// setupNeeded: the assistant opens by itself only on a new installation. One that already works is never disturbed.
func setupNeeded(cfg config.Map) bool {
	return !config.Bool(cfg, "radarr.enabled") && !config.Bool(cfg, "sonarr.enabled") && !config.Bool(cfg, "search_confirmed") && !config.Bool(cfg, "setup.done")
}

// connected says whether a program is set up. qBittorrent has no switch: the address every new installation begins with
// does not count, unless its test succeeded.
func connected(cfg config.Map, svc string) bool {
	sec, _ := cfg[svc].(config.Map)
	if svc != "qbittorrent" {
		return sec["enabled"] == true && str(sec["url"]) != ""
	}
	u := str(sec["url"])
	return u != "" && (sec["enabled"] == true || u != config.Str(config.Defaults(), "qbittorrent.url") || str(sec["username"]) != "" || str(sec["password"]) != "")
}

func (s *Server) setupRoutes(mux *http.ServeMux) {
	if left, _ := filepath.Glob(filepath.Join(ConfigDir, "import-*")); ConfigDir != "" { // a backup that was being read when the program stopped
		for _, d := range left {
			_ = os.RemoveAll(d)
		}
	}
	mux.HandleFunc("GET /api/setup", func(w http.ResponseWriter, r *http.Request) {
		cfg := s.Cfg.Get()
		on := map[string]any{}
		for _, svc := range programs {
			sec, _ := cfg[svc].(config.Map)
			on[svc] = map[string]any{"url": str(sec["url"]), "on": connected(cfg, svc), "key": str(sec["api_key"]) != "" || str(sec["password"]) != "", "user": str(sec["username"])}
		}
		own, _ := cfg["indexers"].([]any)
		writeJSON(w, 200, map[string]any{"needed": setupNeeded(cfg), "programs": on, "indexers": len(own)})
	})
	mux.HandleFunc("GET /api/setup/machine", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, s.machine()) })
	mux.HandleFunc("GET /api/bench", func(w http.ResponseWriter, r *http.Request) {
		if s.Engine == nil {
			writeJSON(w, 200, map[string]any{})
			return
		}
		writeJSON(w, 200, map[string]any{"bench": s.Engine.LastBench(), "pace": s.Engine.PaceNow()})
	})
	mux.HandleFunc("POST /api/bench", func(w http.ResponseWriter, r *http.Request) {
		if s.Engine == nil {
			writeJSON(w, 200, map[string]any{"ok": false})
			return
		}
		switch d := body(r); {
		case d["stop"] == true:
			s.Engine.StopLongTest()
			writeJSON(w, 200, map[string]any{"ok": true})
			return
		case d["long"] == true:
			writeJSON(w, 200, map[string]any{"ok": s.Engine.StartLongTest()})
			return
		}
		var more []engine.DriveSpeed
		for _, p := range s.pathsReport() {
			if ok, _ := p["ok"].(bool); ok {
				what := "downloads"
				if strings.HasSuffix(str(p["what"]), "root folder") {
					what = "library"
				}
				more = append(more, engine.DriveSpeed{What: what, Path: str(p["seen_as"])})
			}
		}
		writeJSON(w, 200, map[string]any{"ok": s.Engine.StartBench(more...)})
	})
	mux.HandleFunc("POST /api/setup/find", func(w http.ResponseWriter, r *http.Request) {
		wide := body(r)["wide"] == true
		ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
		defer cancel()
		writeJSON(w, 200, map[string]any{"found": findPrograms(ctx, s.hosts(r), wide)})
	})
	mux.HandleFunc("POST "+backupPath, s.readBackup)
	mux.HandleFunc("POST /api/setup/indexer", func(w http.ResponseWriter, r *http.Request) {
		b := body(r)
		d := clients.Direct{ID: -1, Name: str(b["name"]), URL: str(b["url"]), Key: str(b["api_key"]), Proto: str(b["protocol"])}
		if strings.TrimSpace(d.URL) == "" {
			writeJSON(w, 200, map[string]any{"ok": false, "message": "Fill in the address first."})
			return
		}
		m, err := d.Test()
		if err != nil {
			writeJSON(w, 200, map[string]any{"ok": false, "message": friendly(err, d.URL)})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "message": m})
	})
}

// ---- the machine

// machine is what the assistant shows of the server, and what it chooses from it.
func (s *Server) machine() map[string]any {
	cfg := s.Cfg.Get()
	out := map[string]any{"cores": runtime.NumCPU(), "gpus": media.Chips()}
	if s.Engine != nil {
		st := s.Engine.Server()
		out["mem_gb"] = st.MemTotal
	}
	if config.Bool(cfg, "sabnzbd.enabled") {
		if _, dir, err := clients.NewSAB(config.Str(cfg, "sabnzbd.url"), config.Str(cfg, "sabnzbd.api_key")).Folders(); err == nil {
			s.addDisk(out, cfg, dir)
		}
	}
	if out["free_gb"] == nil && connected(cfg, "qbittorrent") {
		q := clients.NewQBit(config.Str(cfg, "qbittorrent.url"), config.Str(cfg, "qbittorrent.username"), config.Str(cfg, "qbittorrent.password"))
		if dir, err := q.DefaultSavePath(); err == nil {
			s.addDisk(out, cfg, dir)
		}
	}
	paths := []map[string]any{}
	for _, p := range s.pathsReport() {
		if connected(cfg, "qbittorrent") || !strings.HasPrefix(str(p["what"]), "qBittorrent") { // (every new installation begins with an address for it)
			paths = append(paths, p)
		}
	}
	out["paths"] = paths
	return out
}

func diskSpace(dir string) (free, total float64, ok bool) {
	var s syscall.Statfs_t
	if dir == "" || syscall.Statfs(dir, &s) != nil || s.Blocks == 0 {
		return 0, 0, false
	}
	return float64(s.Bavail) * float64(s.Bsize) / (1 << 30), float64(s.Blocks) * float64(s.Bsize) / (1 << 30), true
}

func (s *Server) addDisk(out map[string]any, cfg config.Map, dir string) {
	maps, _ := config.At(cfg, "path_maps.download").([]any)
	if free, total, ok := diskSpace(config.MapPath(dir, maps)); ok {
		out["free_gb"], out["total_gb"] = free, total
		out["keep_gb"] = float64(int(min(200, max(20, total/10))))
	}
}

// ---- finding the programs

var programs = []string{"radarr", "sonarr", "prowlarr", "sabnzbd", "qbittorrent", "tdarr", "bazarr"}

// ports: the usual one of each program, then the one the TrueNAS catalogue gives it. Whatever answers says who it is.
var ports = []int{7878, 8989, 9696, 8080, 6767, 30046, 8265, 8081, 8085, 8090, 30025, 30027, 30050, 30055, 30024, 30028, 10095}

type foundProgram struct {
	Svc     string `json:"svc"`
	URL     string `json:"url"`
	Version string `json:"version,omitempty"`
}

func privateIP(ip net.IP) bool {
	return ip != nil && ip.To4() != nil && (ip.IsPrivate() || ip.IsLoopback())
}

// hosts are the places where the other programs may be: the address typed to open this page (they often run on the same
// server), the names of the containers, the addresses already known, and the way out of the container.
func (s *Server) hosts(r *http.Request) []string {
	var out []string
	add := func(h string) {
		if h != "" && !containsStr(out, h) {
			out = append(out, h)
		}
	}
	h := r.Host
	if x, _, err := net.SplitHostPort(h); err == nil {
		h = x
	}
	if ip := net.ParseIP(h); ip != nil {
		if privateIP(ip) {
			add(h)
		}
	} else if l, err := net.LookupIP(h); err == nil {
		for _, ip := range l {
			if privateIP(ip) {
				add(ip.String())
			}
		}
	}
	cfg := s.Cfg.Get()
	for _, svc := range programs {
		if u, err := url.Parse(config.Str(cfg, svc+".url")); err == nil && config.Bool(cfg, svc+".enabled") {
			add(u.Hostname())
		}
	}
	add(gateway("/proc/net/route"))
	for _, svc := range programs {
		add(svc)
	}
	add("host.docker.internal")
	return out
}

func containsStr(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// gateway is the way out of the container (the server itself, most of the time).
func gateway(file string) string {
	b, _ := os.ReadFile(file)
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) > 2 && f[1] == "00000000" {
			if x, err := hex.DecodeString(f[2]); err == nil && len(x) == 4 {
				ip := make(net.IP, 4)
				binary.BigEndian.PutUint32(ip, binary.LittleEndian.Uint32(x))
				return ip.String()
			}
		}
	}
	return ""
}

var reTitle = regexp.MustCompile(`(?is)<title>\s*([^<]{1,60}?)\s*</title>`)

var finder = &http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{
	DialContext: (&net.Dialer{Timeout: 900 * time.Millisecond}).DialContext, DisableKeepAlives: true}}

func fetchSmall(ctx context.Context, u string) string {
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return ""
	}
	resp, err := finder.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return string(b)
}

// whoIs asks a page who it is, without any key.
func whoIs(ctx context.Context, base string) (svc, version string) {
	page := fetchSmall(ctx, base+"/")
	title := ""
	if m := reTitle.FindStringSubmatch(page); m != nil {
		title = strings.ToLower(m[1])
	}
	for _, x := range []string{"radarr", "sonarr", "prowlarr", "qbittorrent", "sabnzbd", "tdarr", "bazarr"} {
		if strings.Contains(title, x) {
			svc = x
			break
		}
	}
	if svc == "" || svc == "sabnzbd" { // SABnzbd gives its version to anybody
		var v struct {
			Version string `json:"version"`
		}
		if json.Unmarshal([]byte(fetchSmall(ctx, base+"/api?mode=version&output=json")), &v) == nil && v.Version != "" {
			return "sabnzbd", v.Version
		}
	}
	return svc, ""
}

// findPrograms tries the usual ports on each host. wide: also every address of the home network.
func findPrograms(ctx context.Context, hosts []string, wide bool) []foundProgram {
	if wide {
		for _, h := range append([]string(nil), hosts...) {
			ip := net.ParseIP(h)
			if ip = ip.To4(); ip == nil || !ip.IsPrivate() || (ip[0] == 172 && ip[1] >= 16 && ip[1] < 32) { // (172.16-31: the networks of the containers)
				continue
			}
			for i := 1; i < 255; i++ {
				if x := fmt.Sprintf("%d.%d.%d.%d", ip[0], ip[1], ip[2], i); !containsStr(hosts, x) {
					hosts = append(hosts, x)
				}
			}
			break
		}
	}
	type spot struct{ host, addr string }
	in := make(chan spot)
	var mu sync.Mutex
	var out []foundProgram
	rank := map[string]int{}
	for i, h := range hosts {
		rank[h] = i
	}
	at := map[string]int{} // program and port -> place of its host in the list
	var wg sync.WaitGroup
	for range 96 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d := net.Dialer{Timeout: 900 * time.Millisecond}
			for x := range in {
				c, err := d.DialContext(ctx, "tcp4", x.addr)
				if err != nil {
					continue
				}
				c.Close()
				base := "http://" + x.addr
				svc, v := whoIs(ctx, base)
				if svc == "" {
					continue
				}
				mu.Lock()
				_, port, _ := net.SplitHostPort(x.addr)
				if n, dup := at[svc+port]; !dup || rank[x.host] < n { // the same program seen under several names: the first name wins
					if dup {
						for i := range out {
							if out[i].Svc == svc && strings.HasSuffix(out[i].URL, ":"+port) {
								out[i].URL = base
							}
						}
					} else {
						out = append(out, foundProgram{svc, base, v})
					}
					at[svc+port] = rank[x.host]
				}
				mu.Unlock()
			}
		}()
	}
feed:
	for _, h := range hosts {
		for _, p := range ports {
			select {
			case in <- spot{h, net.JoinHostPort(h, strconv.Itoa(p))}:
			case <-ctx.Done():
				break feed
			}
		}
	}
	close(in)
	wg.Wait()
	sort.Slice(out, func(i, j int) bool { return out[i].Svc+out[i].URL < out[j].Svc+out[j].URL })
	if out == nil {
		out = []foundProgram{}
	}
	return out
}

// ---- reading a backup of another program

// imported is what a backup says of one program.
type imported struct {
	Svc  string
	URLs []string // the addresses to try, the most likely first
	Port string
	Base string
	Key  string
	User string
	Pass string
}

var errBackup = errors.New("This file is not a backup of Radarr, Sonarr, Prowlarr, SABnzbd or qBittorrent.")

func (s *Server) readBackup(w http.ResponseWriter, r *http.Request) {
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(20 * time.Minute))
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(25 * time.Minute))
	fail := func(err error) { writeJSON(w, 200, map[string]any{"ok": false, "message": err.Error()}) }
	dir, err := os.MkdirTemp(ConfigDir, "import-")
	if err != nil {
		fail(err)
		return
	}
	defer os.RemoveAll(dir)
	p := filepath.Join(dir, "sent")
	f, err := os.Create(p)
	if err != nil {
		fail(err)
		return
	}
	_, err = io.Copy(f, http.MaxBytesReader(w, r.Body, backupMax))
	f.Close()
	if err != nil {
		fail(err)
		return
	}
	got, err := parseBackup(p, dir)
	if err != nil {
		fail(err)
		return
	}
	rows := s.adopt(got, s.hosts(r))
	writeJSON(w, 200, map[string]any{"ok": true, "found": rows})
}

// parseBackup reads a zip made by one of the programs, or one of their settings files alone.
func parseBackup(file, dir string) ([]imported, error) {
	z, err := zip.OpenReader(file)
	if err != nil {
		if st, err := os.Stat(file); err != nil || st.Size() > 4<<20 {
			return nil, errBackup
		}
		b, err := os.ReadFile(file)
		if err != nil {
			return nil, errBackup
		}
		t := string(b)
		switch {
		case strings.Contains(t, "<ApiKey>"):
			if x, ok := arrConfig(b, ""); ok {
				return []imported{x}, nil
			}
		case strings.Contains(t, "__version__") || strings.Contains(t, "[misc]"):
			return sabIni(t), nil
		case strings.Contains(t, `WebUI\`):
			return qbitConf(t), nil
		}
		return nil, errBackup
	}
	defer z.Close()
	var cfg []byte
	db, svc := "", ""
	var out []imported
	for _, f := range z.File {
		name := strings.ToLower(path.Base(strings.ReplaceAll(f.Name, `\`, "/")))
		switch name {
		case "config.xml":
			cfg = readZip(f, 4<<20)
		case "sabnzbd.ini":
			out = append(out, sabIni(string(readZip(f, 4<<20)))...)
		case "qbittorrent.conf":
			out = append(out, qbitConf(string(readZip(f, 4<<20)))...)
		case "radarr.db", "sonarr.db", "prowlarr.db", "nzbdrone.db":
			if svc = strings.TrimSuffix(name, ".db"); svc == "nzbdrone" {
				svc = "sonarr"
			}
			db = filepath.Join(dir, "copy.db")
			if err := unzipTo(f, db); err != nil {
				return nil, err
			}
		}
	}
	if x, ok := arrConfig(cfg, svc); ok {
		out = append(out, x)
	}
	if db != "" {
		out = append(out, arrDB(db)...)
	}
	if len(out) == 0 {
		return nil, errBackup
	}
	return out, nil
}

func readZip(f *zip.File, most int64) []byte {
	r, err := f.Open()
	if err != nil {
		return nil
	}
	defer r.Close()
	b, _ := io.ReadAll(io.LimitReader(r, most))
	return b
}

func unzipTo(f *zip.File, to string) error {
	r, err := f.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	w, err := os.Create(to)
	if err != nil {
		return err
	}
	defer w.Close()
	n, err := io.Copy(w, io.LimitReader(r, 2*backupMax+1))
	if err == nil && n > 2*backupMax {
		err = errBackup
	}
	return err
}

func arrConfig(b []byte, svc string) (imported, bool) {
	var x struct {
		Port    string `xml:"Port"`
		URLBase string `xml:"UrlBase"`
		APIKey  string `xml:"ApiKey"`
		Name    string `xml:"InstanceName"`
	}
	if len(b) == 0 || xml.Unmarshal(b, &x) != nil || x.APIKey == "" {
		return imported{}, false
	}
	if svc == "" { // the settings file alone: its name of instance, or its usual port, says which one it is
		n := strings.ToLower(x.Name)
		for _, k := range []string{"radarr", "sonarr", "prowlarr"} {
			if strings.Contains(n, k) || (n == "" && x.Port == map[string]string{"radarr": "7878", "sonarr": "8989", "prowlarr": "9696"}[k]) {
				svc = k
			}
		}
		if svc == "" {
			return imported{}, false
		}
	}
	return imported{Svc: svc, Port: x.Port, Base: x.URLBase, Key: x.APIKey}, true
}

// arrDB reads the programs that Radarr, Sonarr or Prowlarr use. Their databases keep the passwords their pages hide.
func arrDB(file string) (out []imported) {
	d, err := sqlite.Open(file)
	if err != nil {
		return nil
	}
	defer d.Close()
	text := func(v any) string {
		switch x := v.(type) {
		case string:
			return x
		case float64:
			return strconv.FormatFloat(x, 'f', -1, 64)
		}
		return ""
	}
	rows, _ := d.Query("SELECT Implementation, Settings FROM DownloadClients WHERE Enable=1 ORDER BY Id")
	for _, r := range rows {
		svc := map[string]string{"sabnzbd": "sabnzbd", "qbittorrent": "qbittorrent"}[strings.ToLower(r.Str(0))]
		var m map[string]any
		if svc == "" || json.Unmarshal([]byte(r.Str(1)), &m) != nil {
			continue
		}
		c := clients.DownloadClient{Host: text(m["host"]), Port: m["port"], SSL: m["useSsl"] == true, Base: text(m["urlBase"])}
		if c.Host == "" {
			continue
		}
		out = append(out, imported{Svc: svc, URLs: []string{clients.ClientURL(c)}, Port: text(m["port"]), Base: c.Base, Key: text(m["apiKey"]), User: text(m["username"]), Pass: text(m["password"])})
	}
	rows, _ = d.Query("SELECT Implementation, Settings FROM Applications ORDER BY Id") // Prowlarr only
	for _, r := range rows {
		svc := map[string]string{"radarr": "radarr", "sonarr": "sonarr"}[strings.ToLower(r.Str(0))]
		var m map[string]any
		if svc == "" || json.Unmarshal([]byte(r.Str(1)), &m) != nil || text(m["baseUrl"]) == "" {
			continue
		}
		out = append(out, imported{Svc: svc, URLs: []string{strings.TrimRight(text(m["baseUrl"]), "/")}, Key: text(m["apiKey"])})
	}
	return out
}

// sabIni reads sabnzbd.ini: SABnzbd itself, and the first news server (its account is the one used to read the start of
// the versions).
func sabIni(t string) []imported {
	sec, sub := "", 0
	misc, srv := map[string]string{}, map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(t))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(l, "[[") {
			sub++
			continue
		}
		if strings.HasPrefix(l, "[") {
			sec, sub = strings.Trim(l, "[]"), 0
			continue
		}
		k, v, ok := strings.Cut(l, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.Trim(strings.TrimSpace(v), `"`)
		switch {
		case sec == "misc" && sub == 0:
			misc[k] = v
		case sec == "servers" && sub == 1:
			srv[k] = v
		}
	}
	if misc["api_key"] == "" {
		return nil
	}
	out := []imported{{Svc: "sabnzbd", Port: misc["port"], Base: misc["url_base"], Key: misc["api_key"]}}
	if srv["host"] != "" && srv["password"] != "" && strings.Trim(srv["password"], "*") != "" {
		out = append(out, imported{Svc: "usenet", User: srv["username"], Pass: srv["password"]})
	}
	return out
}

// qbitConf reads qBittorrent.conf. The password is only there as a fingerprint: it has to be typed.
func qbitConf(t string) []imported {
	x := imported{Svc: "qbittorrent", Port: "8080", User: "admin"}
	for _, l := range strings.Split(t, "\n") {
		k, v, _ := strings.Cut(strings.TrimSpace(l), "=")
		switch strings.TrimPrefix(k, `Preferences\`) {
		case `WebUI\Port`:
			x.Port = strings.TrimSpace(v)
		case `WebUI\Username`:
			x.User = strings.TrimSpace(v)
		}
	}
	return []imported{x}
}

// adopt puts what was read in the settings: only for the programs that are not connected yet, and turned on only when
// they really answer. Nothing secret is sent back to the page.
func (s *Server) adopt(list []imported, hosts []string) []map[string]any {
	out := []map[string]any{}
	done := map[string]bool{}
	for _, x := range list {
		if done[x.Svc] {
			continue
		}
		done[x.Svc] = true
		cfg := s.Cfg.Get()
		row := map[string]any{"svc": x.Svc}
		out = append(out, row)
		sec, _ := cfg[x.Svc].(config.Map)
		if connected(cfg, x.Svc) || (x.Svc == "usenet" && sec["enabled"] == true) {
			row["state"] = "kept"
			row["url"] = str(sec["url"])
			continue
		}
		if x.Svc == "usenet" {
			ok := false
			if s.Engine != nil {
				_, err := s.Engine.TestUsenet("", x.User, x.Pass)
				ok = err == nil
			}
			_ = s.Cfg.Update(config.Map{"usenet": config.Map{"username": x.User, "password": x.Pass, "enabled": ok}})
			row["state"] = map[bool]string{true: "ok", false: "key"}[ok]
			continue
		}
		tries := append([]string(nil), x.URLs...)
		base := ""
		if b := strings.Trim(x.Base, "/"); b != "" {
			base = "/" + b
		}
		if x.Port != "" {
			for _, h := range hosts {
				tries = append(tries, "http://"+net.JoinHostPort(h, x.Port)+base)
			}
		}
		good := ""
		for i, u := range tries {
			if i > 0 && !reachable(u) {
				continue
			}
			if s.tryProgram(x, u) == nil {
				good = u
				break
			}
		}
		patch := config.Map{"api_key": x.Key}
		if x.Svc == "qbittorrent" {
			patch = config.Map{"username": x.User, "password": x.Pass, "enabled": true}
		}
		if good != "" {
			patch["url"] = good
		} else if len(tries) > 0 {
			patch["url"] = tries[0]
		}
		if x.Svc != "qbittorrent" {
			patch["enabled"] = good != ""
		}
		if good == "" && x.Svc == "qbittorrent" { // it has no switch: an address that does not answer is not kept
			row["state"], row["url"], row["user"] = "address", patch["url"], x.User
			continue
		}
		if err := s.Cfg.Update(config.Map{x.Svc: patch}); err != nil {
			row["state"], row["message"] = "error", err.Error()
			continue
		}
		row["url"], row["state"] = patch["url"], map[bool]string{true: "ok", false: "address"}[good != ""]
	}
	return out
}

func reachable(u string) bool {
	p, err := url.Parse(u)
	if err != nil {
		return false
	}
	c, err := net.DialTimeout("tcp4", p.Host, 900*time.Millisecond)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func (s *Server) tryProgram(x imported, u string) error {
	switch x.Svc {
	case "radarr", "sonarr":
		c := s.NewArr(x.Svc, u, x.Key)
		if _, err := c.Status(); err != nil {
			return err
		}
		s.Jobs.ImportFrom(x.Svc, c)
		return nil
	}
	if r := s.testOther(x.Svc, config.Map{"url": u, "api_key": x.Key, "username": x.User, "password": x.Pass}); r["ok"] != true {
		return errors.New(str(r["message"]))
	}
	return nil
}
