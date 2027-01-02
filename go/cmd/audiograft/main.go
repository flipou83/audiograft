// Command audiograft is the Go version of Audiograft: one program, no runtime to install.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/flipou83/audiograft/internal/backup"
	"github.com/flipou83/audiograft/internal/config"
	"github.com/flipou83/audiograft/internal/engine"
	"github.com/flipou83/audiograft/internal/jobs"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/scoring"
	"github.com/flipou83/audiograft/internal/selfupdate"
	"github.com/flipou83/audiograft/internal/store"
	"github.com/flipou83/audiograft/internal/tools"
	"github.com/flipou83/audiograft/internal/web"
)

// healthcheck returns 0 when the running program answers /api/health.
func healthcheck(addr string) int {
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	c := http.Client{Timeout: 4 * time.Second}
	resp, err := c.Get("http://" + addr + "/api/health")
	if err != nil || resp.StatusCode != 200 {
		return 1
	}
	return 0
}

func main() {
	addr := flag.String("addr", ":8201", "address to listen on")
	health := flag.Bool("healthcheck", false, "ask the running program if it is well, exit 0 when it is (for Docker)")
	showVersion := flag.Bool("version", false, "print the version and exit (used by the in-app update to check a download)")
	flag.Parse()
	if *showVersion {
		fmt.Println(web.Version)
		return
	}
	if v := os.Getenv("AUDIOGRAFT_PORT"); v != "" && *addr == ":8201" { // same variable as the Python version
		*addr = ":" + v
	}
	if *health {
		os.Exit(healthcheck(*addr))
	}
	dir := config.Dir()
	engine.ProgramVersion = web.Version
	if flag.Arg(0) == "node" {
		runNode(*addr, dir)
		return
	}
	// an updated program downloaded by the in-app update takes over here (the image's own program otherwise runs)
	builtIn := web.Version
	if os.Getenv(selfupdate.EnvOverlay) == "1" {
		if b, err := os.ReadFile(filepath.Join(selfupdate.Dir(dir), "BASE")); err == nil {
			builtIn = strings.TrimSpace(string(b))
		}
	} else {
		selfupdate.HandOver(dir, builtIn)
	}
	web.ConfigDir, web.BuiltIn = dir, builtIn
	go func() { // the program has run long enough: a bad update would have stopped by now
		time.Sleep(15 * time.Minute) // well past the first update check and the resumed work
		for n := 0; healthcheck(*addr) != 0; n++ {
			if n == 5 { // running, but dead: Docker starts it again, and after three times the previous version comes back
				log.Fatal("the page has not answered for 5 minutes: starting again")
			}
			time.Sleep(time.Minute)
		}
		selfupdate.MarkHealthy(dir)
	}()
	tools.Use(dir)
	media.InstallGPUDriver = tools.GPUDriver
	media.ToolDir = filepath.Join(dir, "bin")
	cfg := config.Open("")
	st, err := store.Open(filepath.Join(dir, "audiograft-go.db"))
	if err != nil {
		web.ShowTrouble(*addr, dir, err, web.AutoUpdateOn(cfg.Get()), func() error { // never comes back: the program restarts once the database opens
			s, e := store.Open(filepath.Join(dir, "audiograft-go.db"))
			if e == nil {
				s.Close()
			}
			return e
		})
	}
	defer st.Close()
	sc := &scoring.Store{Path: filepath.Join(dir, "scoring.json")}
	runner := jobs.New(cfg, st, sc)
	runner.Start()
	// the search/assemble engine shares the database file (its own tables) and the inventory
	edb, err := engine.OpenDB(filepath.Join(dir, "audiograft-go.db"))
	if err != nil {
		web.ShowTrouble(*addr, dir, err, web.AutoUpdateOn(cfg.Get()), func() error {
			d, e := engine.OpenDB(filepath.Join(dir, "audiograft-go.db"))
			if e == nil {
				d.Close()
			}
			return e
		})
	}
	defer edb.Close()
	edb.ResetStale()
	ectx := engine.NewCtx(cfg, edb, sc)
	backups := filepath.Join(dir, "backups")
	worker := engine.NewWorker(ectx, engine.Hooks{
		Scan:    runner.ScanSync,
		Entries: st.List,
		Backup: func() error {
			p, err := backup.Make(st, backups, 7, time.Now())
			if err == nil {
				backup.WithSettings(p, cfg.Path)
			}
			return err
		},
	})
	worker.BackupDone(backup.Newest(backups)) // a restart does not make one more copy when the last one is recent
	ectx.Listen = func(wav string) (string, error) {
		if !tools.ListenReady(dir) {
			return "", engine.ErrNotInstalled
		}
		return tools.Listen(dir, wav)
	}
	ectx.StartFarm()
	worker.Start()
	go func() { // keep the Audiograft tag (custom format + score) in place in Radarr/Sonarr
		time.Sleep(time.Minute)
		for {
			ectx.ZeroFormats()
			ectx.EnsureMarkAll()
			time.Sleep(6 * time.Hour)
		}
	}()
	go tools.KeepRecent(dir, ectx.FinalizeRunning)
	go func() { // downloaded once, a while after the start
		for wait := 5 * time.Minute; !tools.ListenReady(dir); wait = 12 * time.Hour {
			time.Sleep(wait)
			if err := tools.InstallListen(dir); err != nil {
				ectx.Warn("", "The language recogniser could not be installed: %v", err)
				continue
			}
			ectx.Log("", "The language recogniser is installed: the language of doubtful tracks is now listened to")
		}
	}()
	defer worker.Stop()
	server := web.New(cfg, st, sc, runner)
	server.Engine = ectx
	server.ResetPassword()
	server.StartAutoUpdate(worker)
	server.StartWatch()
	go ectx.ResumeSabAfterUpdate() // an update that interrupted the downloads paused SABnzbd: start it again
	srv := &http.Server{Addr: *addr, Handler: server.Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 2 * time.Minute, IdleTimeout: 2 * time.Minute}
	go func() {
		log.Printf("Audiograft (Go) listening on %s, config in %s", *addr, dir)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatal(err)
		}
	}()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	log.Print("stopping...")
	selfupdate.MarkHealthy(dir) // stopped on purpose: not a crash, however short the run was
	runner.Stop()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	server.EndStreams()
	_ = srv.Shutdown(ctx)
}
