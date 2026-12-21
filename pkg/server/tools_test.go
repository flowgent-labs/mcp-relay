package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"mcp-relay/pkg/relay"
)

func TestToolsCallRoutesByUpstreamName(t *testing.T) {
	t.Setenv("TEST_SONAR_TOKEN", "Bearer sonar-test-token")
	t.Setenv("TEST_DEFAULT_TOKEN", "default-test-token")
	sonarURL, sonarRequests, sonarPosts := testMCPEndpoint(t, "sonarqube", "Authorization", "Bearer sonar-test-token")
	defaultURL, defaultRequests, defaultPosts := testMCPEndpoint(t, "default", "X-API-Key", "default-test-token")
	keep := false
	s := testToolServer(t, relay.UpstreamConfig{StripMeta: &keep, Endpoints: map[string]relay.UpstreamEndpoint{
		"sonarqube": {URL: sonarURL, AuthEnv: "TEST_SONAR_TOKEN"},
		"default":   {URL: defaultURL, AuthHeader: "X-API-Key", AuthEnv: "TEST_DEFAULT_TOKEN"},
	}})

	for _, test := range []struct {
		name    string
		request <-chan string
	}{
		{"sonarqube", sonarRequests},
		{"default", defaultRequests},
	} {
		body := fmt.Sprintf(`{ "jsonrpc":"2.0", "id":"original-id", "method":"tools/call", "extension":"keep", "params":{ "_meta":{"upstream":%q,"trace":"keep"}, "name":"demo", "arguments":{"n":9007199254740993} } }`, test.name)
		response := s.handle(context.Background(), []byte(body))
		if response.Error != nil || string(response.Result) != fmt.Sprintf(`{"target":%q}`, test.name) ||
			string(response.ID) != `"original-id"` {
			t.Fatalf("route %q returned %+v", test.name, response)
		}
		if got := receiveToolBody(t, test.request); got != body {
			t.Fatalf("route %q changed body: %s", test.name, got)
		}
	}

	for _, test := range []struct{ params, message string }{
		{`{"name":"demo"}`, "missing params._meta.upstream"},
		{`{"name":"demo","_meta":{"trace":"missing"}}`, "missing params._meta.upstream"},
		{`{"name":"demo","_meta":{"upstream":""}}`, "missing params._meta.upstream"},
		{`{"name":"demo","_meta":{"upstream":" "}}`, "missing params._meta.upstream"},
		{`{"name":"demo","_meta":{"upstream":"unknown"}}`, "unknown upstream"},
		{`{"name":"demo","_meta":{"upstream":"Sonarqube"}}`, "unknown upstream"},
	} {
		body := fmt.Sprintf(`{"jsonrpc":"2.0","id":42,"method":"tools/call","params":%s}`, test.params)
		response := s.handle(context.Background(), []byte(body))
		if response.Error == nil || response.Error.Code != -32602 || response.Error.Message != test.message ||
			string(response.ID) != "42" {
			t.Errorf("params %s: %+v", test.params, response)
		}
	}
	if sonarPosts.Load() != 3 || defaultPosts.Load() != 3 {
		t.Fatal("an invalid route contacted an upstream")
	}
}

func TestToolsCallLogsMissingUpstream(t *testing.T) {
	var log strings.Builder
	s := &server{logger: slog.New(slog.NewJSONHandler(&log, nil)).With("project", "demo")}
	body := []byte(`{"jsonrpc":"2.0","id":"req-42","method":"tools/call","params":{"arguments":{"token":"private-argument"}}}`)
	response := s.handle(context.Background(), body)
	var entry map[string]any
	if err := json.Unmarshal([]byte(log.String()), &entry); err != nil {
		t.Fatal(err)
	}
	if response.Error == nil || response.Error.Code != -32602 ||
		entry["level"] != "WARN" || entry["project"] != "demo" || entry["request_id"] != "req-42" ||
		entry["rpc_code"] != float64(-32602) || entry["reason"] != response.Error.Message {
		t.Fatalf("unexpected response or log: %+v, %v", response, entry)
	}
	if strings.Contains(log.String(), "private-argument") {
		t.Fatal("log included request arguments")
	}
}

func TestToolsCallStripsOnlyUpstreamMetadata(t *testing.T) {
	strip, keep := true, false
	for _, test := range []struct {
		name     string
		shared   *bool
		override *bool
		strip    bool
	}{
		{"default", nil, nil, true},
		{"shared keeps metadata", &keep, nil, false},
		{"target strips metadata", &keep, &strip, true},
		{"target keeps metadata", nil, &keep, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			endpoint, calls, _ := testMCPEndpoint(t, "sonarqube", "", "")
			s := testToolServer(t, relay.UpstreamConfig{
				StripMeta: test.shared,
				Endpoints: map[string]relay.UpstreamEndpoint{
					"sonarqube": {URL: endpoint, StripMeta: test.override},
				},
			})
			const body = `{ "jsonrpc":"2.0", "id":42, "method":"tools/call", "extension":{"trace":2}, "params":{"name":"demo","arguments":{"big":9007199254740993},"_meta":{"upstream":"sonarqube","trace":"keep","custom":{"x":true}}} }`
			response := s.handle(context.Background(), []byte(body))
			if response.Error != nil || string(response.ID) != "42" {
				t.Fatalf("call returned %+v", response)
			}
			got := receiveToolBody(t, calls)
			if !test.strip {
				if got != body {
					t.Fatalf("unexpected body change: %s", got)
				}
				return
			}
			const want = `{"jsonrpc":"2.0","id":42,"method":"tools/call","extension":{"trace":2},"params":{"name":"demo","arguments":{"big":9007199254740993},"_meta":{"trace":"keep","custom":{"x":true}}}}`
			if !reflect.DeepEqual(decodeToolBody(t, got), decodeToolBody(t, want)) {
				t.Fatalf("strip_meta changed fields beyond the route: %s", got)
			}
		})
	}
}

func testToolServer(t *testing.T, cfg relay.UpstreamConfig) *server {
	t.Helper()
	routes, err := newUpstreams(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return &server{upstreams: routes, logger: slog.New(slog.DiscardHandler)}
}

func testMCPEndpoint(t *testing.T, name, authHeader, authValue string) (string, <-chan string, *atomic.Int32) {
	t.Helper()
	calls := make(chan string, 16)
	var posts atomic.Int32
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posts.Add(1)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read %s request: %v", name, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		request, rpcErr := relay.ParseRequest(body)
		if rpcErr != nil || r.URL.Path != "/"+name || (authHeader != "" && r.Header.Get(authHeader) != authValue) {
			t.Errorf("invalid request for %s at %s", name, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch request.Method {
		case "initialize":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-11-25","capabilities":{},"serverInfo":{"name":%q,"version":"1"}}}`, request.ID, name)
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/call":
			calls <- string(body)
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"target":%q}}`, request.ID, name)
		default:
			t.Errorf("unexpected method %q", request.Method)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(endpoint.Close)
	return endpoint.URL + "/" + name, calls, &posts
}

func receiveToolBody(t *testing.T, calls <-chan string) string {
	t.Helper()
	select {
	case body := <-calls:
		return body
	default:
		t.Fatal("upstream did not receive tools/call")
		return ""
	}
}

func decodeToolBody(t *testing.T, body string) any {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(body))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		t.Fatal(err)
	}
	return value
}
