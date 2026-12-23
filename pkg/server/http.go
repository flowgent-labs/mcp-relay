package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"

	"mcp-relay/pkg/relay"
)

func (s *server) httpHandler() http.Handler {
	var rpcMu sync.Mutex
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != "" {
			http.Error(w, "browser origin forbidden", http.StatusForbidden)
			return
		}
		if s.httpTimeout > 0 {
			ctx, cancel := context.WithTimeout(r.Context(), s.httpTimeout)
			defer cancel()
			r = r.WithContext(ctx)
		}
		if r.Method == http.MethodConnect {
			host, port, err := net.SplitHostPort(r.Host)
			authority := net.JoinHostPort(strings.ToLower(host), port)
			if err != nil || !s.connectOrigins[authority] {
				http.Error(w, "CONNECT destination is not allowed", http.StatusForbidden)
				return
			}
			dialer := net.Dialer{}
			relay.BridgeCONNECT(w, r, func(ctx context.Context, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, "tcp", authority)
			})
			return
		}
		if r.URL.IsAbs() {
			http.Error(w, "upstream requests require CONNECT", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "POST required", http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
		if err != nil {
			http.Error(w, "unreadable request body", http.StatusBadRequest)
			return
		}
		// The existing named MCP clients and command runner belong to one workspace.
		rpcMu.Lock()
		response := s.handle(r.Context(), body)
		rpcMu.Unlock()
		if response == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		accept := r.Header.Get("Accept")
		if strings.Contains(accept, "text/event-stream") && !strings.Contains(accept, "application/json") {
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: ")
			json.NewEncoder(w).Encode(response)
			io.WriteString(w, "\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(response)
	})
}
