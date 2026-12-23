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
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if cfg.Server.Listen != "" {
		return serveDirect(ctx, cfg)
	}
	if cfg.Relayer != nil && cfg.Relayer.Transport.Type == "direct" {
		return fmt.Errorf("direct Relay Server requires relayer.server.listen")
	}
	workspace, err := cfg.Queue.HostWorkspace()
	if err != nil {
		return err
	}
	shared, err := cfg.Queue.PrepareProjectQueue(workspace)
	if err != nil {
		return fmt.Errorf("transport.file.mbox_host_path: %w", err)
	}
	backends, err := cfg.Server.EffectiveBackends()
	if err != nil {
		return err
	}
	if _, err := newUpstreams(backends); err != nil {
		return err
	}
	key, err := queue.EnsureMailboxKey(shared.Host, workspace, cfg.Queue.EncryptKey)
	if err != nil {
		return fmt.Errorf("initialize workspace queue key: %w", err)
	}
	cfg.Queue.EncryptKey = key
	log.Printf("server scanning projects in %s, host mailbox %s", workspace, shared.Host)
	serveProjects(ctx, cfg)
	return nil
}

func serveDirect(ctx context.Context, cfg relay.Config) error {
	backends, err := cfg.Server.EffectiveBackends()
	if err != nil {
		return err
	}
	var workspace string
	var shared relay.SharedRoot
	for _, backend := range backends {
		if backend.URL != "" {
			continue
		}
		hasMailbox := cfg.Relayer == nil || cfg.Relayer.Transport.File != nil && cfg.Relayer.Transport.File.MboxHostPath != ""
		if hasMailbox {
			workspace, err = cfg.Queue.HostWorkspace()
		} else {
			workspace, err = os.Getwd()
		}
		if err != nil {
			return err
		}
		shared, err = cfg.Queue.PrepareProjectQueue(workspace)
		if err != nil {
			return err
		}
		if !hasMailbox {
			shared.VM = shared.Host
		}
		break
	}
	router, err := newRouter(cfg, workspace, shared)
	if err != nil {
		return err
	}
	defer router.close()
	log.Printf("HTTP relay server listening on %s", cfg.Server.Listen)
	return relay.ServeHTTP(ctx, cfg.Server.Listen, router.httpHandler())
}
