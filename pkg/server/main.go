package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"mcp-relay/pkg/queue"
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
	workspace, err := cfg.Queue.HostWorkspace()
	if err != nil {
		return err
	}
	shared, err := cfg.Queue.PrepareProjectQueue(workspace)
	if err != nil {
		return fmt.Errorf("queue.mbox_host_path: %w", err)
	}
	if _, err := newUpstreams(cfg.Server.Upstream); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	key, err := queue.EnsureMailboxKey(shared.Host, workspace, cfg.Queue.EncryptKey)
	if err != nil {
		return fmt.Errorf("initialize workspace queue key: %w", err)
	}
	cfg.Queue.EncryptKey = key
	log.Printf("server scanning projects in %s, host mailbox %s", workspace, shared.Host)
	serveProjects(ctx, cfg)
	return nil
}
