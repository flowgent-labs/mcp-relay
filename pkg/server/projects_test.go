package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"mcp-relay/pkg/queue"
	"mcp-relay/pkg/relay"
)

func TestScanProjectsDiscoversDirectChildren(t *testing.T) {
	t.Setenv(queue.KeyEnv, "")
	cfg := relay.Config{Queue: relay.QueueConfig{
		InboxRootOnHost: t.TempDir(), OutboxDirOnVM: ".cache/", PollInterval: relay.Duration(10 * time.Millisecond),
	}}
	root := cfg.Queue.InboxRootOnHost
	workers := make(map[string]projectWorker)
	ctx, cancel := context.WithCancel(context.Background())
	defer func() {
		cancel()
		for _, worker := range workers {
			worker.stop()
		}
	}()
	enqueue := func(project string) string {
		t.Helper()
		dir := filepath.Join(root, project)
		inbox := filepath.Join(dir, ".cache")
		if err := os.MkdirAll(inbox, 0700); err != nil {
			t.Fatal(err)
		}
		if err := queue.AppendLine(filepath.Join(inbox, queue.Requests), []byte(`{"jsonrpc":"2.0","id":1,"method":"unknown"}`)); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	first := enqueue("alpha")
	enqueue(filepath.Join("unrelated", "nested"))
	if err := scanProjects(ctx, cfg, workers); err != nil {
		t.Fatal(err)
	}
	if len(workers) != 1 || workers[first].done == nil {
		t.Fatalf("expected only the direct child: %v", workers)
	}
	previous := workers[first].done
	second := enqueue("beta")
	if err := scanProjects(ctx, cfg, workers); err != nil {
		t.Fatal(err)
	}
	if len(workers) != 2 || workers[first].done != previous || workers[second].done == nil {
		t.Fatalf("expected a second worker with the first preserved: %v", workers)
	}
}
