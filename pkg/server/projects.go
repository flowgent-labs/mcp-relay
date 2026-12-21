package main

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"time"

	"mcp-relay/pkg/queue"
	"mcp-relay/pkg/relay"
)

type projectWorker struct {
	directory fs.FileInfo
	cancel    context.CancelFunc
	done      chan struct{}
}

func (w projectWorker) stop() {
	w.cancel()
	<-w.done
}

func serveProjects(ctx context.Context, cfg relay.Config) {
	interval := time.Duration(cfg.Queue.PollInterval)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	workers := make(map[string]projectWorker)
	defer func() {
		for _, worker := range workers {
			worker.stop()
		}
	}()
	for ctx.Err() == nil {
		if err := scanProjects(ctx, cfg, workers); err != nil && ctx.Err() == nil {
			log.Printf("scan projects: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func scanProjects(ctx context.Context, cfg relay.Config, workers map[string]projectWorker) error {
	root := cfg.Queue.InboxRootOnHost
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	seen := make(map[string]bool)
	for _, entry := range entries {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !entry.IsDir() {
			continue
		}
		projectDir := filepath.Join(root, entry.Name())
		shared, err := cfg.Queue.ProjectQueue(projectDir)
		if err != nil {
			return err
		}
		info, err := os.Lstat(shared.Host)
		if err != nil || !info.IsDir() {
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				seen[projectDir] = true
				log.Printf("inspect project %s: %v", entry.Name(), err)
			}
			continue
		}
		if worker, exists := workers[projectDir]; exists {
			if os.SameFile(worker.directory, info) {
				seen[projectDir] = true
				continue
			}
			worker.stop()
			delete(workers, projectDir)
		}
		request, err := os.Lstat(filepath.Join(shared.Host, queue.Requests))
		if err != nil || !request.Mode().IsRegular() {
			continue
		}
		s, err := newServer(ctx, cfg, projectDir, shared)
		if err != nil {
			log.Printf("open project %s: %v", entry.Name(), err)
			continue
		}
		workerCtx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer s.commands.Close()
			s.serve(workerCtx, time.Duration(cfg.Queue.PollInterval))
		}()
		workers[projectDir] = projectWorker{directory: info, cancel: cancel, done: done}
		seen[projectDir] = true
	}
	for projectDir, worker := range workers {
		if !seen[projectDir] {
			worker.stop()
			delete(workers, projectDir)
		}
	}
	return nil
}
