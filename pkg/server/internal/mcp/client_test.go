package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"mcp-relay/pkg/relay"
)

func TestMCPForwardingLifecycleAndSessionExpiry(t *testing.T) {
	var initCalls, toolCalls, closeCalls atomic.Int32
	t.Setenv("MCP_TEST_AUTH", "Bearer test-value")
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			if r.Header.Get("MCP-Session-Id") != fmt.Sprintf("session-%d", initCalls.Load()) {
				t.Error("session close did not use the active session")
			}
			closeCalls.Add(1)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		var request relay.Request
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("bad MCP request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.Method != http.MethodPost || r.Header.Get("Accept") != "application/json, text/event-stream" ||
			r.Header.Get("Authorization") != "Bearer test-value" {
			t.Error("missing HTTP transport or auth headers")
		}
		switch request.Method {
		case "initialize":
			if r.Header.Get("MCP-Session-Id") != "" || request.ID == nil {
				t.Error("initialization incorrectly reused the old session")
			}
			w.Header().Set("MCP-Session-Id", fmt.Sprintf("session-%d", initCalls.Add(1)))
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18","capabilities":{"tools":{}},"serverInfo":{"name":"test","version":"1"}}}`, request.ID)
		case "notifications/initialized":
			if request.ID != nil || r.Header.Get("MCP-Protocol-Version") != "2025-06-18" ||
				r.Header.Get("MCP-Session-Id") != fmt.Sprintf("session-%d", initCalls.Load()) {
				t.Error("notification did not use the negotiated session and version")
			}
			w.WriteHeader(http.StatusAccepted)
		case "tools/call":
			if r.Header.Get("MCP-Session-Id") != fmt.Sprintf("session-%d", initCalls.Load()) ||
				r.Header.Get("MCP-Protocol-Version") != "2025-06-18" ||
				string(request.Params) != `{"name":"demo","arguments":{"n":1}}` {
				t.Errorf("tool request: %+v %+v", r.Header, request)
			}
			switch toolCalls.Add(1) {
			case 1:
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, ": keepalive\r\n\r\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/message\"}\r\n\r\n")
				fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\r\ndata: \"id\":%s,\"result\":{\"content\":[]}}\r\n\r\n", request.ID)
			case 2:
				w.WriteHeader(http.StatusNotFound)
			case 3:
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"bad tool","data":{"n":9007199254740993}}}`, request.ID)
			case 4:
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"content":[]}}`, request.ID)
			}
		default:
			t.Errorf("unexpected MCP method %q", request.Method)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer upstream.Close()

	client, err := NewClient(Config{URL: upstream.URL, AuthEnv: "MCP_TEST_AUTH"}, (relay.UpstreamConfig{}).WithDefaults().Timeout)
	if err != nil {
		t.Fatal(err)
	}
	call := func(id json.RawMessage) (relay.Response, error) {
		request := relay.Request{
			JSONRPC: "2.0", ID: id, Method: "tools/call",
			Params: json.RawMessage(`{"name":"demo","arguments":{"n":1}}`),
		}
		body, err := json.Marshal(request)
		if err != nil {
			t.Fatal(err)
		}
		return client.Call(context.Background(), request, body)
	}
	reply, err := call(json.RawMessage(`"local-id"`))
	if err != nil || reply.Error != nil || string(reply.ID) != `"local-id"` || string(reply.Result) != `{"content":[]}` {
		t.Fatalf("unexpected SSE response: %+v, %v", reply, err)
	}
	reply, err = call(json.RawMessage(`"next-id"`))
	if err != nil || reply.Error == nil || string(reply.ID) != `"next-id"` ||
		reply.Error.Code != -32602 {
		t.Fatalf("unexpected reinitialized response: %+v, %v", reply, err)
	}
	data, err := json.Marshal(reply.Error.Data)
	if err != nil || string(data) != `{"n":9007199254740993}` || initCalls.Load() != 2 || toolCalls.Load() != 3 {
		t.Fatalf("error data or session count: data=%s init=%d tool=%d err=%v", data, initCalls.Load(), toolCalls.Load(), err)
	}
	reply, err = call(json.RawMessage(`"next-id"`))
	if err != nil || reply.Error != nil || string(reply.ID) != `"next-id"` ||
		initCalls.Load() != 3 || closeCalls.Load() != 1 {
		t.Fatalf("reused ID did not start a fresh session: %+v, %v", reply, err)
	}
}
