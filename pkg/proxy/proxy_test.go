package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"mcp-relay/pkg/queue"
	"mcp-relay/pkg/relay"
)

func TestProxyReadsResponsesWhileRequestsRemainInFlight(t *testing.T) {
	t.Setenv(queue.KeyEnv, "")
	t.Run("plaintext", func(t *testing.T) {
		testProxyDuplex(t, "")
	})
	t.Run("encrypted", func(t *testing.T) {
		testProxyDuplex(t, "proxy-test-key")
	})
}

func TestHTTPRelayRejectsAbsoluteFormAndForwardsRPC(t *testing.T) {
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/" {
			t.Error("unexpected request reached the host Relay")
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer host.Close()
	proxy, err := newHTTPProxy(host.URL)
	if err != nil {
		t.Fatal(err)
	}
	for _, scheme := range []string{"http", "https"} {
		rec := httptest.NewRecorder()
		proxy.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, scheme+"://upstream.example/mcp", nil))
		if rec.Code != http.StatusForbidden {
			t.Errorf("absolute-form %s request returned %d", scheme, rec.Code)
		}
	}
	if rec := post(proxy, `{"jsonrpc":"2.0","id":"request","method":"tools/call","params":{"name":"command-exec__probe","arguments":{}}}`); rec.Code != http.StatusAccepted {
		t.Fatalf("relative JSON-RPC request returned %d", rec.Code)
	}
}

func testProxyDuplex(t *testing.T, queueKey string) {
	t.Helper()
	dir := t.TempDir()
	logs, err := queue.Open(dir, queueKey)
	if err != nil {
		t.Fatal(err)
	}
	p, err := newProxy(logs, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.readResponses(ctx, time.Millisecond)
	}()
	defer func() { stop(); <-done }()

	requests := []string{
		`{ "jsonrpc":"2.0", "id":12, "method":"tools/call", "params":{"name":"probe","_meta":{"upstream":"sonarqube","trace":9007199254740993}} }`,
		`{ "jsonrpc":"2.0", "id":"12", "method":"two" }`,
		`{ "jsonrpc":"2.0", "id":"next", "method":"three" }`,
	}
	responses := []string{
		`{ "jsonrpc":"2.0", "id":12.0, "result":"first" }`,
		`{ "jsonrpc":"2.0", "id":"\u00312", "result":"second" }`,
		`{ "jsonrpc":"2.0", "id":"next", "result":"third" }`,
	}
	results := make([]chan *httptest.ResponseRecorder, len(requests))
	startRequest := func(i int) {
		results[i] = make(chan *httptest.ResponseRecorder, 1)
		go func() { results[i] <- post(p, requests[i]) }()
	}
	peer, err := queue.Open(dir, queueKey)
	if err != nil {
		t.Fatal(err)
	}
	tailer, err := peer.Requests.NewTailer()
	if err != nil {
		t.Fatal(err)
	}
	seen := make(map[string]bool)
	awaitRequests := func(count int) {
		t.Helper()
		for deadline := time.Now().Add(2 * time.Second); len(seen) < count && time.Now().Before(deadline); {
			lines, err := tailer.Poll()
			if err != nil {
				t.Fatal(err)
			}
			for _, line := range lines {
				seen[string(line)] = true
			}
			if len(seen) < count {
				time.Sleep(time.Millisecond)
			}
		}
		for _, request := range requests[:count] {
			if !seen[request] {
				t.Fatalf("missing request line %s in %v", request, seen)
			}
		}
	}
	reply := func(i int) {
		t.Helper()
		if err := peer.Responses.AppendLine([]byte(responses[i])); err != nil {
			t.Fatal(err)
		}
		response := <-results[i]
		if response.Code != http.StatusOK || response.Body.String() != responses[i] {
			t.Fatalf("response %d = %d %s", i, response.Code, response.Body.String())
		}
	}

	startRequest(0)
	startRequest(1)
	awaitRequests(2)
	reply(1)

	// While the first request still waits, append a new request and deliver its reply.
	startRequest(2)
	awaitRequests(3)
	reply(2)
	reply(0)
}

func TestProxyTimeoutAndLateReply(t *testing.T) {
	t.Setenv(queue.KeyEnv, "")
	logs, err := queue.Open(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	p, err := newProxy(logs, 20*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"jsonrpc":"2.0","id":7,"method":"tools/call"}`
	got := post(p, body)
	var reply relay.Response
	if err := json.Unmarshal(got.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if got.Code != http.StatusGatewayTimeout || string(reply.ID) != "7" ||
		reply.Error == nil || reply.Error.Code != -32000 || reply.Error.Message != "relay timeout" {
		t.Fatalf("timeout response: %d %s", got.Code, got.Body.String())
	}
	if got := post(p, body); got.Code != http.StatusConflict {
		t.Fatalf("pending late reply allowed ID reuse: %d", got.Code)
	}
	p.dispatch([]byte(`{"jsonrpc":"2.0","id":7,"result":null}`))
	if got := post(p, body); got.Code != http.StatusGatewayTimeout {
		t.Fatalf("late response was not discarded: %d", got.Code)
	}
}

func post(handler http.Handler, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))
	return w
}
