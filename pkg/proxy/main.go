package main

import (
	"context"
	"flag"
	"log"
	"net/http"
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
	projectDir, err := relay.ProjectDirectoryOnVM()
	if err != nil {
		return err
	}
	shared, err := cfg.Queue.ProjectQueue(projectDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(shared.Host, 0700); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	keyCtx, cancel := context.WithTimeout(ctx, time.Duration(cfg.Proxy.Timeout))
	key, err := queue.WaitForWorkspaceKey(keyCtx, projectDir, cfg.Queue.EncryptKey, time.Duration(cfg.Proxy.PollInterval))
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
	server := &http.Server{
		Addr:              cfg.Proxy.Listen,
		Handler:           p,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
	}
	go p.readResponses(ctx, time.Duration(cfg.Proxy.PollInterval))
	stopped := make(chan error, 1)
	go func() {
		log.Printf("proxy listening on %s, shared directory %s, encrypted=%t", cfg.Proxy.Listen, shared.Host, logs.Encrypted())
		stopped <- server.ListenAndServe()
	}()
	select {
	case err := <-stopped:
		return err
	case <-ctx.Done():
		return server.Close()
	}
}
