package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"mcp-relay/pkg/relay"
	"mcp-relay/pkg/transport"
)

func TestServerUnknownMethodAndOffsetRecovery(t *testing.T) {
	t.Setenv(transport.KeyEnv, "")
	root := t.TempDir()
	cfg := relay.Config{Queue: relay.QueueConfig{MboxHostPath: root}}
	shared := relay.SharedRoot{Host: root, VM: "/workspace/.cache"}
	path := filepath.Join(root, transport.Requests)
	request := []byte(`{"jsonrpc":"2.0","id":"test","method":"unknown"}`)
	if err := transport.AppendLine(path, request); err != nil {
		t.Fatal(err)
	}
	s, err := newServer(cfg, root, shared)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()

	// Force an append failure and verify that the request remains uncommitted.
	responsePath := filepath.Join(root, transport.Responses)
	if err := os.Mkdir(responsePath, 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.consume(context.Background()); err == nil {
		t.Fatal("expected response append error")
	}
	if _, err := os.Stat(filepath.Join(root, transport.ReqOffset)); !os.IsNotExist(err) {
		t.Fatalf("unexpected request offset: %v", err)
	}
	if err := os.Remove(responsePath); err != nil {
		t.Fatal(err)
	}
	if err := s.consume(context.Background()); err != nil {
		t.Fatal(err)
	}

	restarted, err := newServer(cfg, root, shared)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.close()
	if err := restarted.consume(context.Background()); err != nil {
		t.Fatal(err)
	}
	reader, err := transport.NewTailer(responsePath, filepath.Join(root, transport.RespOffset))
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
