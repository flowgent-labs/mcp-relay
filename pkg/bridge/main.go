package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"mcp-relay/pkg/relay"
	"mcp-relay/pkg/transport"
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
	if cfg.Server.Listen != "" {
		return fmt.Errorf("Relay Bridge requires transport.type: file")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	shared, err := cfg.Queue.PrepareProjectQueue(relay.VMProjectRoot)
	if err != nil {
		return err
	}
	keyCtx, cancel := context.WithTimeout(ctx, time.Duration(cfg.Proxy.Timeout))
	key, err := transport.WaitForMailboxKey(keyCtx, shared.Host, cfg.Queue.EncryptKey, time.Duration(cfg.Proxy.PollInterval))
	cancel()
	if err != nil {
		return err
	}
	logs, err := transport.OpenProject(shared.Host, key)
	if err != nil {
		return err
	}
	p, err := newBridge(logs, time.Duration(cfg.Proxy.Timeout))
	if err != nil {
		return err
	}
	go p.readResponses(ctx, time.Duration(cfg.Proxy.PollInterval))
	log.Printf("bridge listening on %s, shared directory %s, encrypted=%t", cfg.Proxy.Listen, shared.Host, logs.Encrypted())
	return relay.ServeHTTP(ctx, cfg.Proxy.Listen, p)
}
