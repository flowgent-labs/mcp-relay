package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"mcp-relay/pkg/relay"
	"mcp-relay/pkg/transport"
)

func TestScanProjectsServesEncryptedWorkspaceRootQueue(t *testing.T) {
	t.Setenv(transport.KeyEnv, "")
	root := t.TempDir()
	cfg := relay.Config{Queue: relay.QueueConfig{
		MboxHostPath: filepath.Join(root, ".cache"), MboxVMPath: "/workspace/.cache",
		PollInterval: relay.Duration(10 * time.Millisecond),
	}}
	shared, err := cfg.Queue.PrepareProjectQueue(root)
	if err != nil {
		t.Fatal(err)
	}
	key, err := transport.EnsureMailboxKey(shared.Host, root, "")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Queue.EncryptKey = key
	clientKey, err := transport.WaitForMailboxKey(t.Context(), shared.Host, "", 10*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	logs, err := transport.OpenProject(shared.Host, clientKey)
	if err != nil {
		t.Fatal(err)
	}
	if !logs.Encrypted() {
		t.Fatal("workspace queue must use the generated key without a Git repository")
	}
	if err := logs.Requests.AppendLine([]byte(`{"jsonrpc":"2.0","id":"workspace","method":"unknown"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := transport.Open(shared.Host, ""); err == nil {
		t.Fatal("expected the workspace request to require its key")
	}

	workers := make(map[string]projectWorker)
	t.Cleanup(func() {
		for _, worker := range workers {
			worker.stop()
		}
	})
	if err := scanProjects(t.Context(), cfg, workers); err != nil {
		t.Fatal(err)
	}
	if len(workers) != 1 || workers[root].done == nil {
		t.Fatalf("expected a worker for the inbox root, got %v", workers)
	}
	reader, err := logs.Responses.NewTailer()
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		messages, err := reader.Poll()
		if err != nil {
			t.Fatal(err)
		}
		if len(messages) == 0 {
			continue
		}
		var response relay.Response
		if err := json.Unmarshal(messages[0], &response); err != nil {
			t.Fatal(err)
		}
		if len(messages) != 1 || string(response.ID) != `"workspace"` ||
			response.Error == nil || response.Error.Code != -32601 {
			t.Fatalf("unexpected response from the root queue: %s", messages[0])
		}
		return
	}
	t.Fatal("server did not write app.out in the workspace root queue")
}

func TestScanProjectsDiscoversDirectChildren(t *testing.T) {
	t.Setenv(transport.KeyEnv, "")
	root := t.TempDir()
	cfg := relay.Config{Queue: relay.QueueConfig{
		MboxHostPath: filepath.Join(root, ".cache"), MboxVMPath: "/workspace/.cache", PollInterval: relay.Duration(10 * time.Millisecond),
	}}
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
		if err := transport.AppendLine(filepath.Join(inbox, transport.Requests), []byte(`{"jsonrpc":"2.0","id":1,"method":"unknown"}`)); err != nil {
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
