package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"mcp-relay-server/internal/mcp"
	"mcp-relay/pkg/relay"
)

type upstreamRoute struct {
	client    *mcp.Client
	stripMeta bool
}

func newUpstreams(cfg relay.UpstreamConfig) (map[string]upstreamRoute, error) {
	cfg = cfg.WithDefaults()
	routes := make(map[string]upstreamRoute, len(cfg.Endpoints))
	for name, endpoint := range cfg.Endpoints {
		client, err := mcp.NewClient(endpoint, cfg.Timeout)
		if err != nil {
			return nil, fmt.Errorf("upstream %q: %w", name, err)
		}
		stripMeta := *cfg.StripMeta
		if endpoint.StripMeta != nil {
			stripMeta = *endpoint.StripMeta
		}
		routes[name] = upstreamRoute{client: client, stripMeta: stripMeta}
	}
	return routes, nil
}

func (s *server) callTool(ctx context.Context, request relay.Request, body []byte) relay.Response {
	var params, meta map[string]json.RawMessage
	var name string
	if json.Unmarshal(request.Params, &params) != nil ||
		json.Unmarshal(params["_meta"], &meta) != nil ||
		json.Unmarshal(meta["upstream"], &name) != nil || strings.TrimSpace(name) == "" {
		failure := relay.Failure(request.ID, -32602, "missing params._meta.upstream", nil)
		s.logger.WarnContext(ctx, "tools/call rejected",
			"request_id", request.ID, "rpc_code", failure.Error.Code, "reason", failure.Error.Message)
		return failure
	}
	route, found := s.upstreams[name]
	if !found {
		return relay.Failure(request.ID, -32602, "unknown upstream", nil)
	}
	if route.stripMeta {
		var err error
		body, err = stripUpstream(body, params, meta)
		if err != nil {
			return relay.Failure(request.ID, -32603, "could not remove upstream routing metadata", nil)
		}
	}
	response, err := route.client.Call(ctx, request, body)
	if err != nil {
		s.logger.Error("tools/call", "upstream", name, "error", err)
		return relay.Failure(request.ID, -32000, "upstream MCP call failed", nil)
	}
	return response
}

func stripUpstream(body []byte, params, meta map[string]json.RawMessage) ([]byte, error) {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, err
	}
	delete(meta, "upstream")
	value, err := json.Marshal(meta)
	if err != nil {
		return nil, err
	}
	params["_meta"] = value
	value, err = json.Marshal(params)
	if err != nil {
		return nil, err
	}
	envelope["params"] = value
	return json.Marshal(envelope)
}
