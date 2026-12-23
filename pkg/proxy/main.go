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
	if cfg.Proxy.ServerEndpoint != "" {
		handler, err := newHTTPProxy(cfg.Proxy.ServerEndpoint)
		if err != nil {
			return err
		}
		log.Printf("HTTP relay proxy listening on %s", cfg.Proxy.Listen)
		return relay.ServeHTTP(ctx, cfg.Proxy.Listen, handler)
	}
	if cfg.Relayer != nil && cfg.Relayer.Transport.Type == "direct" {
		return fmt.Errorf("direct Relay Proxy requires relayer.transport.direct.server_endpoint")
	}
	shared, err := cfg.Queue.PrepareProjectQueue(relay.VMProjectRoot)
	if err != nil {
		return err
	}
	keyCtx, cancel := context.WithTimeout(ctx, time.Duration(cfg.Proxy.Timeout))
	key, err := queue.WaitForMailboxKey(keyCtx, shared.Host, cfg.Queue.EncryptKey, time.Duration(cfg.Proxy.PollInterval))
	cancel()
	if err != nil {
		return err
	}
	logs, err := queue.OpenProject(shared.Host, key)
	if err != nil {
		return err
	}
	p, err := newProxy(logs, time.Duration(cfg.Proxy.Timeout))
	if err != nil {
		return err
	}
	go p.readResponses(ctx, time.Duration(cfg.Proxy.PollInterval))
	log.Printf("proxy listening on %s, shared directory %s, encrypted=%t", cfg.Proxy.Listen, shared.Host, logs.Encrypted())
	return relay.ServeHTTP(ctx, cfg.Proxy.Listen, p)
}
