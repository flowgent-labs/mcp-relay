package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"mcp-relay-server/internal/command"
	"mcp-relay/pkg/queue"
	"mcp-relay/pkg/relay"
)

type server struct {
	requests     *queue.Tailer
	responses    queue.Log
	commands     *command.Runner
	upstreams    map[string]upstreamRoute
	logger       *slog.Logger
	pendingReply []byte
}

func newServer(ctx context.Context, cfg relay.Config, projectDir string, shared relay.SharedRoot) (*server, error) {
	logs, err := queue.OpenProject(ctx, projectDir, shared.Host, cfg.Queue.EncryptKey)
	if err != nil {
		return nil, err
	}
	requests, err := logs.Requests.NewTailer()
	if err != nil {
		return nil, err
	}
	upstreams, err := newUpstreams(cfg.Server.Upstream)
	if err != nil {
		return nil, err
	}
	logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: cfg.Logging.Level})).
		With("project", filepath.Base(projectDir))
	commands, err := command.NewRunner(shared, cfg.Queue.MboxHostPath, projectDir, cfg.Server.Command, logger)
	if err != nil {
		return nil, err
	}
	logger.Info("project queue opened", "shared_dir", shared.Host, "encrypted", logs.Encrypted())
	return &server{
		requests:  requests,
		responses: logs.Responses,
		commands:  commands,
		upstreams: upstreams,
		logger:    logger,
	}, nil
}

func (s *server) serve(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := s.consume(ctx); err != nil && !errors.Is(err, context.Canceled) {
			s.logger.Error("process request queue", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *server) consume(ctx context.Context) error {
	return s.requests.Consume(func(line []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if s.pendingReply == nil {
			response := s.handle(ctx, line)
			if response == nil {
				return nil
			}
			reply, err := json.Marshal(response)
			if err != nil {
				return err
			}
			s.pendingReply = reply
		}
		if err := s.responses.AppendLine(s.pendingReply); err != nil {
			return err
		}
		s.pendingReply = nil
		return nil
	})
}

func (s *server) handle(ctx context.Context, line []byte) *relay.Response {
	request, rpcErr := relay.ParseRequest(line)
	if rpcErr != nil {
		response := relay.Failure(nil, rpcErr.Code, rpcErr.Message, nil)
		return &response
	}

	response := relay.Response{JSONRPC: "2.0", ID: request.ID}
	switch request.Method {
	case "tools/call":
		response = s.callTool(ctx, request, line)
	case "vtools/cmd/exec":
		result, rpcErr := s.commands.Execute(ctx, request)
		response.Error = rpcErr
		if rpcErr == nil {
			var err error
			response.Result, err = json.Marshal(result)
			if err != nil {
				response.Error = &relay.RPCError{Code: -32603, Message: "internal error"}
			}
		}
	default:
		response.Error = &relay.RPCError{Code: -32601, Message: "method not found"}
	}
	if request.ID == nil {
		return nil
	}
	return &response
}
