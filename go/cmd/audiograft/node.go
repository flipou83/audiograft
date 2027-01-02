package main

import (
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/flipou83/audiograft/internal/engine"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/tools"
)

// runNode is "audiograft node": this computer only lends its processor and its graphics chip to another Audiograft.
func runNode(addr, dir string) {
	n := &engine.FarmNode{Hub: strings.TrimSpace(os.Getenv("AUDIOGRAFT_URL")), Code: strings.TrimSpace(os.Getenv("AUDIOGRAFT_CODE")), Name: strings.TrimSpace(os.Getenv("NODE_NAME")), Dir: filepath.Join(dir, "node")}
	if n.Name == "" {
		n.Name, _ = os.Hostname()
	}
	if n.Hub == "" || n.Code == "" {
		log.Fatal("AUDIOGRAFT_URL and AUDIOGRAFT_CODE are missing: copy the text given by the page of the main Audiograft")
	}
	_ = syscall.Setpriority(syscall.PRIO_PGRP, 0, 15) // it gives way to everything else on this computer
	if os.Getenv(engine.EnvNode) == "" {
		_ = os.RemoveAll(n.Dir) // what an older version had received
	}
	_ = os.MkdirAll(n.Dir, 0o755)
	media.InstallGPUDriver = tools.GPUDriver
	media.ToolDir = filepath.Join(n.Dir, "bin")
	go func() { // for the health check of Docker
		m := http.NewServeMux()
		m.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"ok":true,"node":true}`)) })
		s := &http.Server{Addr: addr, Handler: m, ReadHeaderTimeout: 10 * time.Second}
		log.Print(s.ListenAndServe())
	}()
	stop := make(chan struct{})
	go func() {
		c := make(chan os.Signal, 1)
		signal.Notify(c, syscall.SIGINT, syscall.SIGTERM)
		<-c
		close(stop)
	}()
	log.Printf("Audiograft %s helps %s as '%s'", engine.ProgramVersion, n.Hub, n.Name)
	n.Run(stop)
}
