package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"sync"
	"time"

	"mcp-relay/pkg/relay"
	"mcp-relay/pkg/transport"
)

const maxRequestBytes = 4 << 20

type bridge struct {
	requests  transport.Log
	responses *transport.Tailer
	timeout   time.Duration

	appendMu sync.Mutex
	mu       sync.Mutex
	waiters  map[string]chan []byte
}

func newBridge(logs transport.Logs, timeout time.Duration) (*bridge, error) {
	tailer, err := logs.Responses.NewTailer()
	if err != nil {
		return nil, err
	}
	return &bridge{
		requests:  logs.Requests,
		responses: tailer,
		timeout:   timeout,
		waiters:   make(map[string]chan []byte),
	}, nil
}

func (p *bridge) readResponses(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := p.responses.Consume(func(line []byte) error {
			p.dispatch(line)
			return nil
		}); err != nil {
			log.Printf("read responses: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (p *bridge) dispatch(line []byte) {
	var response struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
	}
	if json.Unmarshal(line, &response) != nil || response.JSONRPC != "2.0" {
		return
	}
	key, err := relay.IDKey(response.ID)
	if err != nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if waiter := p.waiters[key]; waiter != nil {
		waiter <- line
	}
	delete(p.waiters, key)
}

func (p *bridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.IsAbs() {
		http.Error(w, "bridge requires a local JSON-RPC request", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	if r.Header.Get("Origin") != "" {
		http.Error(w, "browser origin forbidden", http.StatusForbidden)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBytes))
	if err != nil {
		status := http.StatusBadRequest
		if _, tooLarge := err.(*http.MaxBytesError); tooLarge {
			status = http.StatusRequestEntityTooLarge
		}
		writeFailure(w, status, nil, -32700, "unreadable request body")
		return
	}
	req, rpcErr := relay.ParseRequest(body)
	if rpcErr != nil {
		writeFailure(w, http.StatusBadRequest, nil, rpcErr.Code, rpcErr.Message)
		return
	}
	// Enqueue the original body so params and its _meta fields reach the server.
	if req.ID == nil {
		if err := p.append(body); err != nil {
			writeFailure(w, http.StatusServiceUnavailable, nil, -32000, "relay queue unavailable")
			return
		}
		w.WriteHeader(http.StatusAccepted)
		return
	}

	key, _ := relay.IDKey(req.ID)
	waiter := make(chan []byte, 1)
	p.mu.Lock()
	_, exists := p.waiters[key]
	if !exists {
		p.waiters[key] = waiter
	}
	p.mu.Unlock()
	if exists {
		writeFailure(w, http.StatusConflict, req.ID, -32000, "request id already in use")
		return
	}
	if err := p.append(body); err != nil {
		// The append may have reached the file before the I/O error.
		p.abandon(key, waiter)
		writeFailure(w, http.StatusServiceUnavailable, req.ID, -32000, "relay queue unavailable")
		return
	}

	timer := time.NewTimer(p.timeout)
	defer timer.Stop()
	select {
	case line := <-waiter:
		writeResponse(w, line)
	case <-r.Context().Done():
		p.abandon(key, waiter)
	case <-timer.C:
		p.abandon(key, waiter)
		select {
		case line := <-waiter:
			writeResponse(w, line)
		default:
			writeFailure(w, http.StatusGatewayTimeout, req.ID, -32000, "relay timeout")
		}
	}
}

func (p *bridge) append(body []byte) error {
	p.appendMu.Lock()
	defer p.appendMu.Unlock()
	return p.requests.AppendLine(body)
}

func (p *bridge) abandon(key string, waiter chan []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.waiters[key] == waiter {
		// Keep the ID reserved until its late response has been discarded.
		p.waiters[key] = nil
	}
}

func writeResponse(w http.ResponseWriter, line []byte) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(line)
}

func writeFailure(w http.ResponseWriter, status int, id json.RawMessage, code int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(relay.Failure(id, code, message, nil))
}
