package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/RDFonseca82/iWebIT_ZTNA/internal/agent"
	"github.com/RDFonseca82/iWebIT_ZTNA/internal/config"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatal(err)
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
