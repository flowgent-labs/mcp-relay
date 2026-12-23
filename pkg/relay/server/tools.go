package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"mcp-relay-server/internal/command"
	"mcp-relay-server/internal/mcp"
	"mcp-relay/pkg/relay"
)

type backendRoute struct {
	client           *mcp.Client
	command          *command.Runner
	stripMeta        bool
	delegatedCommand bool
}

func newUpstreams(backends map[string]relay.BackendConfig) (map[string]backendRoute, error) {
	routes := make(map[string]backendRoute, len(backends))
	for name, backend := range backends {
		if backend.URL == "" {
			continue
		}
		client, err := mcp.NewClient(backend.UpstreamEndpoint, backend.Timeout)
		if err != nil {
			return nil, fmt.Errorf("backend %q: %w", name, err)
		}
		routes[name] = backendRoute{client: client, stripMeta: *backend.StripMeta, delegatedCommand: backend.Kind == "command"}
	}
	return routes, nil
}

func (s *server) callTool(ctx context.Context, request relay.Request, body []byte) relay.Response {
	var params map[string]json.RawMessage
	var name string
	if json.Unmarshal(request.Params, &params) != nil || json.Unmarshal(params["name"], &name) != nil {
		return relay.Failure(request.ID, -32602, "tools/call requires params.name", nil)
	}
	namespace, tool, ok := s.namespaceSeparator.SplitToolName(name)
	if !ok {
		return relay.Failure(request.ID, -32602, "expected a namespaced tool name", nil)
	}
	route, found := s.backends[namespace]
	if !found {
		switch namespace {
		case relay.LegacyCommandBackend:
			route = s.backends[relay.DefaultCommandBackend]
		case relay.DefaultCommandBackend:
			route = s.backends[relay.LegacyCommandBackend]
		}
		found = route.command != nil
	}
	if !found {
		return relay.Failure(request.ID, -32602, "unknown backend namespace", nil)
	}
	if route.command != nil {
		// A notification cannot start a host process without a matching response.
		if request.ID == nil {
			return relay.Failure(nil, -32600, "command calls require a request ID", nil)
		}
		request.Params = params["arguments"]
		result, rpcErr := route.command.Execute(ctx, request)
		if rpcErr != nil {
			return relay.Response{JSONRPC: "2.0", ID: request.ID, Error: rpcErr}
		}
		return resultResponse(request.ID, map[string]any{"content": []any{}, "structuredContent": result})
	}
	if route.delegatedCommand {
		tool = name
	}

	params["name"], _ = json.Marshal(tool)
	if route.stripMeta && len(params["_meta"]) != 0 {
		var meta map[string]json.RawMessage
		if json.Unmarshal(params["_meta"], &meta) != nil {
			return relay.Failure(request.ID, -32602, "params._meta must be an object", nil)
		}
		for _, key := range []string{"upstream", "endpoint", "via", "method", "verify", "auth", "authorization"} {
			delete(meta, key)
		}
		if meta != nil {
			params["_meta"], _ = json.Marshal(meta)
		}
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil {
		return relay.Failure(request.ID, -32600, "invalid tools/call message", nil)
	}
	envelope["params"], _ = json.Marshal(params)
	outbound, _ := json.Marshal(envelope)
	response, err := route.client.Call(ctx, request, outbound)
	if err != nil {
		s.logger.ErrorContext(ctx, "tools/call failed", "backend", namespace, "error", err)
		return relay.Failure(request.ID, -32000, "backend MCP call failed", nil)
	}
	return response
}

func resultResponse(id json.RawMessage, result any) relay.Response {
	raw, err := json.Marshal(result)
	if err != nil {
		return relay.Failure(id, -32603, "could not encode result", nil)
	}
	return relay.Response{JSONRPC: "2.0", ID: id, Result: raw}
}

func (s *server) listTools(ctx context.Context, request relay.Request) relay.Response {
	tools := make([]map[string]json.RawMessage, 0)
	names := make([]string, 0, len(s.backends))
	for name, route := range s.backends {
		if route.client != nil {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	for _, name := range names {
		list, err := listBackendTools(ctx, s.backends[name].client, name+string(s.namespaceSeparator))
		if err != nil {
			s.logger.ErrorContext(ctx, "tools/list failed", "backend", name, "error", err)
			return relay.Failure(request.ID, -32000, "backend MCP tool discovery failed", nil)
		}
		tools = append(tools, list...)
	}
	return resultResponse(request.ID, map[string]any{"tools": tools})
}

func listBackendTools(ctx context.Context, client *mcp.Client, prefix string) ([]map[string]json.RawMessage, error) {
	var tools []map[string]json.RawMessage
	seen := make(map[string]bool)
	cursor := ""
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		id, _ := json.Marshal(rand.Text())
		req := relay.Request{JSONRPC: "2.0", ID: id, Method: "tools/list"}
		if cursor != "" {
			req.Params, _ = json.Marshal(map[string]string{"cursor": cursor})
		}
		wire, _ := json.Marshal(req)
		response, err := client.Call(ctx, req, wire)
		if err != nil {
			return nil, err
		}
		var page struct {
			Tools      []map[string]json.RawMessage
			NextCursor string
		}
		if response.Error != nil || json.Unmarshal(response.Result, &page) != nil {
			return nil, fmt.Errorf("invalid tools/list response")
		}
		for _, tool := range page.Tools {
			var name string
			if json.Unmarshal(tool["name"], &name) != nil || strings.TrimSpace(name) == "" {
				return nil, fmt.Errorf("invalid upstream tool name")
			}
			tool["name"], _ = json.Marshal(prefix + name)
			tools = append(tools, tool)
		}
		cursor = page.NextCursor
		if cursor == "" {
			return tools, nil
		}
		if seen[cursor] {
			return nil, fmt.Errorf("repeated upstream tools/list cursor")
		}
		seen[cursor] = true
	}
}
