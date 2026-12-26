package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"mcp-relay/pkg/relay"
	"mcp-relay/pkg/transport"
)

func TestNamespaceRoutesOverFileAndDirect(t *testing.T) {
	for _, separator := range []string{"__", "_"} {
		t.Run(separator, func(t *testing.T) { testNamespaceRoutesOverFileAndDirect(t, separator) })
	}
}

func testNamespaceRoutesOverFileAndDirect(t *testing.T, separator string) {
	t.Setenv(transport.KeyEnv, "")
	t.Setenv("TEST_SONAR_TOKEN", "Bearer sonar-test-token")
	endpoint, calls, _ := testMCPEndpoint(t, "sonarqube", "Authorization", "Bearer sonar-test-token")
	next, _ := newRouteFixture(t, relay.ServerConfig{NamespaceSeparator: separator, Upstream: relay.UpstreamConfig{
		Endpoints: map[string]relay.UpstreamEndpoint{"sonar": {URL: endpoint, AuthEnv: "TEST_SONAR_TOKEN"}},
	}})
	nextHTTP := httptest.NewServer(next.httpHandler())
	defer nextHTTP.Close()
	s, mailbox := newRouteFixture(t, relay.ServerConfig{NamespaceSeparator: separator, Backends: map[string]relay.BackendConfig{
		"west":  {Kind: "relay", UpstreamEndpoint: relay.UpstreamEndpoint{Endpoint: nextHTTP.URL}},
		"sonar": {UpstreamEndpoint: relay.UpstreamEndpoint{URL: endpoint, AuthEnv: "TEST_SONAR_TOKEN"}},
		"exec":  {Kind: "command", CommandConfig: relay.CommandConfig{AllowExecutables: []string{"make"}}},
	}})
	httpServer := httptest.NewServer(s.httpHandler())
	defer httpServer.Close()

	names := []string{"sonar" + separator + "demo__detail", strings.Join([]string{"west", "sonar", "demo__detail"}, separator)}
	const meta = `"_meta":{"progressToken":"p","traceparent":"trace","upstream":"spoofed","auth":"secret"}`
	for _, via := range []string{"file", "direct"} {
		t.Run(via, func(t *testing.T) {
			for _, name := range names {
				body := fmt.Sprintf(`{"jsonrpc":"2.0","id":"call","method":"tools/call","params":{"name":%q,"arguments":{"n":9007199254740993},%s}}`, name, meta)
				response := routeFixtureCall(t, s, mailbox, httpServer.URL, via, body)
				if response.Error != nil || string(response.Result) != `{"target":"sonarqube"}` {
					t.Fatalf("route %q returned %+v", name, response)
				}
				got := receiveToolBody(t, calls)
				const want = `{"jsonrpc":"2.0","id":"call","method":"tools/call","params":{"name":"demo__detail","arguments":{"n":9007199254740993},"_meta":{"progressToken":"p","traceparent":"trace"}}}`
				if !reflect.DeepEqual(decodeToolBody(t, got), decodeToolBody(t, want)) {
					t.Fatalf("unexpected upstream message %s", got)
				}
			}
			if _, err := exec.LookPath("make"); err != nil {
				t.Skip("make is needed for the command fixture")
			}
			body := fmt.Sprintf(`{"jsonrpc":"2.0","id":"cmd","method":"tools/call","params":{"name":%q,"arguments":{"shell":"bash","command":"make","args":["help"]}}}`, "exec"+separator+"smoke")
			response := routeFixtureCall(t, s, mailbox, httpServer.URL, via, body)
			if response.Error != nil || !strings.Contains(string(response.Result), "ran-on-host") {
				t.Fatalf("command failed: %+v %s", response.Error, response.Result)
			}
		})
	}
	listed := routeFixtureCall(t, s, mailbox, httpServer.URL, "direct", `{"jsonrpc":"2.0","id":4,"method":"tools/list"}`)
	for _, name := range names {
		if listed.Error != nil || !strings.Contains(string(listed.Result), name) {
			t.Fatalf("missing federated tool %q: %s (%+v)", name, listed.Result, listed.Error)
		}
	}

	for _, body := range []string{
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"demo","_meta":{"upstream":"sonar"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"missing__demo"}}`,
		fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":%q,"arguments":{"shell":"bash","command":"env","args":[]}}}`, "exec"+separator+"demo"),
		`{"jsonrpc":"2.0","id":3,"method":"vtools/cmd/exec","params":{"command":"make"}}`,
	} {
		if response := s.handle(t.Context(), []byte(body)); response == nil || response.Error == nil {
			t.Fatalf("request was not rejected: %s", body)
		}
	}
}

func newRouteFixture(t *testing.T, config relay.ServerConfig) (*server, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Makefile"), []byte("help:\n\t@echo ran-on-host\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := newServer(relay.Config{Server: config}, dir, relay.SharedRoot{Host: dir, VM: dir})
	if err != nil {
		t.Fatal(err)
	}
	s.logger = slog.New(slog.DiscardHandler)
	t.Cleanup(s.close)
	return s, dir
}

func routeFixtureCall(t *testing.T, s *server, mailbox, endpoint, via, body string) relay.Response {
	t.Helper()
	var response relay.Response
	if via == "direct" {
		res, err := http.Post(endpoint, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if err := json.NewDecoder(res.Body).Decode(&response); err != nil {
			t.Fatal(err)
		}
		return response
	}
	if err := transport.AppendLine(filepath.Join(mailbox, transport.Requests), []byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := s.consume(t.Context()); err != nil {
		t.Fatal(err)
	}
	reader, err := transport.NewTailer(filepath.Join(mailbox, transport.Responses), filepath.Join(mailbox, "test-response.idx"))
	if err != nil {
		t.Fatal(err)
	}
	if err := reader.Consume(func(raw []byte) error { return json.Unmarshal(raw, &response) }); err != nil {
		t.Fatal(err)
	}
	return response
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
		case "tools/list":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"demo__detail","inputSchema":{"type":"object"}}]}}`, request.ID)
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
