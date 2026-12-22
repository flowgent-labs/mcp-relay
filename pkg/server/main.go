package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"mcp-relay/pkg/relay"
)

func main() {
	configPath := flag.String("config", "", "path to YAML configuration (uses relay.yaml if present)")
	flag.Parse()
	if err := run(*configPath); err != nil {
		log.Fatal(err)
	}
}

func run(configPath string) error {
	var cfg relay.Config
	if err := relay.LoadConfig(configPath, relay.DefaultConfigPath, &cfg); err != nil {
		return err
	}
	if err := relay.CheckDirectory(cfg.Queue.MboxHostPath); err != nil {
		return fmt.Errorf("queue.mbox_host_path: %w", err)
	}
	if _, err := cfg.Queue.ProjectQueue(cfg.Queue.MboxHostPath); err != nil {
		return err
	}
	if _, err := newUpstreams(cfg.Server.Upstream); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Printf("server scanning projects in %s", cfg.Queue.MboxHostPath)
	serveProjects(ctx, cfg)
	return nil
}
