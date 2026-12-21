package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"mcp-relay/pkg/queue"
	"mcp-relay/pkg/relay"
)

func TestServerUnknownMethodAndOffsetRecovery(t *testing.T) {
	t.Setenv(queue.KeyEnv, "")
	root := t.TempDir()
	cfg := relay.Config{Queue: relay.QueueConfig{InboxRootOnHost: root}}
	shared := relay.SharedRoot{Host: root, VM: "/workspace/.cache"}
	path := filepath.Join(root, queue.Requests)
	request := []byte(`{"jsonrpc":"2.0","id":"test","method":"unknown"}`)
	if err := queue.AppendLine(path, request); err != nil {
		t.Fatal(err)
	}
	s, err := newServer(context.Background(), cfg, root, shared)
	if err != nil {
		t.Fatal(err)
	}
	defer s.commands.Close()

	// Force an append failure and verify that the request remains uncommitted.
	responsePath := filepath.Join(root, queue.Responses)
	if err := os.Mkdir(responsePath, 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.consume(context.Background()); err == nil {
		t.Fatal("expected response append error")
	}
	if _, err := os.Stat(filepath.Join(root, queue.ReqOffset)); !os.IsNotExist(err) {
		t.Fatalf("unexpected request offset: %v", err)
	}
	if err := os.Remove(responsePath); err != nil {
		t.Fatal(err)
	}
	if err := s.consume(context.Background()); err != nil {
		t.Fatal(err)
	}

	restarted, err := newServer(context.Background(), cfg, root, shared)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.commands.Close()
	if err := restarted.consume(context.Background()); err != nil {
		t.Fatal(err)
	}
	reader, err := queue.NewTailer(responsePath, filepath.Join(root, queue.RespOffset))
	if err != nil {
		t.Fatal(err)
	}
	responses, err := reader.Poll()
	if err != nil || len(responses) != 1 {
		t.Fatalf("responses = %q, %v", responses, err)
	}
	var response relay.Response
	if err := json.Unmarshal(responses[0], &response); err != nil {
		t.Fatal(err)
	}
	if string(response.ID) != `"test"` || response.JSONRPC != "2.0" || response.Error == nil ||
		response.Error.Code != -32601 || response.Error.Message != "method not found" {
		t.Fatalf("invalid method response: %s", responses[0])
	}
}
