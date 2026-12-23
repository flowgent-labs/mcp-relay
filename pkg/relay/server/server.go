package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"mcp-relay-server/internal/command"
	"mcp-relay/pkg/relay"
	"mcp-relay/pkg/transport"
)

type server struct {
	namespaceSeparator relay.NamespaceSeparator
	httpTimeout        time.Duration
	requests           *transport.Tailer
	responses          transport.Log
	backends           map[string]backendRoute
	connectOrigins     map[string]bool
	logger             *slog.Logger
	pendingReply       []byte
}

func newServer(cfg relay.Config, projectDir string, shared relay.SharedRoot) (*server, error) {
	logs, err := transport.OpenProject(shared.Host, cfg.Queue.EncryptKey)
	if err != nil {
		return nil, err
	}
	requests, err := logs.Requests.NewTailer()
	if err != nil {
		return nil, err
	}
	s, err := newRouter(cfg, projectDir, shared)
	if err != nil {
		return nil, err
	}
	s.requests, s.responses = requests, logs.Responses
	s.logger.Info("project queue opened", "shared_dir", shared.Host, "encrypted", logs.Encrypted())
	return s, nil
}

func newRouter(cfg relay.Config, projectDir string, shared relay.SharedRoot) (*server, error) {
	separator, err := relay.ParseNamespaceSeparator(cfg.Server.NamespaceSeparator)
	if err != nil {
		return nil, err
	}
	backends, err := cfg.Server.EffectiveBackends()
	if err != nil {
		return nil, err
	}
	routes, err := newUpstreams(backends)
	if err != nil {
		return nil, err
	}
	logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: cfg.Logging.Level})).
		With("project", filepath.Base(projectDir))
	s := &server{
		namespaceSeparator: separator,
		httpTimeout:        time.Duration(cfg.Server.HTTPTimeout),
		backends:           routes,
		connectOrigins:     make(map[string]bool), logger: logger,
	}
	for name, backend := range backends {
		if backend.URL == "" {
			runner, err := command.NewRunner(shared, projectDir, backend.CommandConfig, logger.With("backend", name))
			if err != nil {
				s.close()
				return nil, err
			}
			s.backends[name] = backendRoute{command: runner}
			continue
		}
		u, _ := url.Parse(backend.URL)
		if u.Scheme == "https" {
			port := u.Port()
			if port == "" {
				port = "443"
			}
			s.connectOrigins[net.JoinHostPort(strings.ToLower(u.Hostname()), port)] = true
		}
	}
	return s, nil
}

func (s *server) close() {
	for _, backend := range s.backends {
		if backend.command != nil {
			backend.command.Close()
		}
	}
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
	case "tools/list":
		response = s.listTools(ctx, request)
	case "initialize":
		version := "2025-11-25"
		var params struct{ ProtocolVersion string }
		if json.Unmarshal(request.Params, &params) == nil {
			switch params.ProtocolVersion {
			case "2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25":
				version = params.ProtocolVersion
			}
		}
		response = resultResponse(request.ID, map[string]any{
			"protocolVersion": version, "serverInfo": map[string]string{"name": "mcp-relay", "version": "1.0.0"},
			"capabilities": map[string]any{"tools": map[string]any{}},
		})
	case "ping":
		response = resultResponse(request.ID, map[string]any{})
	case "notifications/initialized":
		return nil
	default:
		response.Error = &relay.RPCError{Code: -32601, Message: "method not found"}
	}
	if request.ID == nil {
		return nil
	}
	return &response
}
