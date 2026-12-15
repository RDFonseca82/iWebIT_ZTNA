package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/RDFonseca82/iWebIT_ZTNA/internal/agent"
	"github.com/RDFonseca82/iWebIT_ZTNA/internal/config"
	"github.com/RDFonseca82/iWebIT_ZTNA/internal/updates"
)

var version = "dev"

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}
	if cfg.Version == "" || cfg.Version == "dev" {
		cfg.Version = version
	}
	if len(os.Args) == 2 && os.Args[1] == "--update" {
		runUpdate(cfg)
		return
	}
	if err := cfg.EnsureDataDir(); err != nil {
		log.Fatal(err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	log.Printf("starting iWebIT ZTNA connector version=%s", cfg.Version)
	if err := agent.New(cfg).Run(ctx); err != nil {
		log.Fatal(err)
	}
}

// runUpdate is called by the independent systemd timer.  It does not need a
// healthy relay, an approved gateway or a Portal config response: it only
// fetches the signed GitHub release assets and checks their SHA-256 value.
func runUpdate(cfg config.Config) {
	if !cfg.AutoUpdate {
		log.Println("automatic ZTNA gateway updates are disabled locally")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	updates.New(updates.Config{
		Repository:   cfg.GitHubRepository,
		Channel:      cfg.UpdateChannel,
		Version:      cfg.Version,
		RestartAfter: true,
		Report: func(severity, eventType, message string) {
			log.Printf("%s %s: %s", severity, eventType, message)
		},
	}).Check(ctx)
}
