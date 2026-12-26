package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mcp-relay/pkg/relay"
)

func TestCONNECTRequiresHTTPSOrigins(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || r.Header.Get("Authorization") != "Bearer test-resource" || r.URL.Path != "/mcp" {
			t.Error("original TLS request did not arrive at the upstream")
		}
		fmt.Fprint(w, "mcp response")
	}))
	defer upstream.Close()
	issuer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/token" || r.Method != http.MethodPost ||
			r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" ||
			r.FormValue("grant_type") != "client_credentials" {
			t.Error("CONNECT did not preserve the token exchange")
		}
		fmt.Fprint(w, "token response")
	}))
	defer issuer.Close()
	plaintext := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("plaintext request reached the target")
	}))
	defer plaintext.Close()
	const config = `relayer:
  transport:
    type: connect
    connect:
      listen: 127.0.0.1:8081
  backends:
    mcp:
      endpoint: %s
    identity:
      endpoint: %s
    plaintext:
      endpoint: %s
`
	path := filepath.Join(t.TempDir(), "relay.yaml")
	if err := os.WriteFile(path, fmt.Appendf(nil, config, upstream.URL, issuer.URL, plaintext.URL), 0600); err != nil {
		t.Fatal(err)
	}
	var cfg relay.Config
	if err := relay.LoadConfig(path, "", &cfg); err != nil {
		t.Fatal(err)
	}
	s, err := newRouter(cfg, "", relay.SharedRoot{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	host := httptest.NewServer(s.httpHandler())
	defer host.Close()

	hostURL, err := url.Parse(host.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := upstream.Client().Transport.(*http.Transport).Clone()
	transport.Proxy = http.ProxyURL(hostURL)
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport}
	for _, tt := range []struct{ method, endpoint, body, result string }{
		{http.MethodGet, upstream.URL + "/mcp", "", "mcp response"},
		{http.MethodPost, issuer.URL + "/token", "grant_type=client_credentials", "token response"},
	} {
		req, err := http.NewRequestWithContext(t.Context(), tt.method, tt.endpoint, strings.NewReader(tt.body))
		if err != nil {
			t.Fatal(err)
		}
		if tt.method == http.MethodGet {
			req.Header.Set("Authorization", "Bearer test-resource")
		} else {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		data, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil || resp.StatusCode != 200 || string(data) != tt.result {
			t.Fatalf("CONNECT response: %d %q %v", resp.StatusCode, data, readErr)
		}
	}
	resp, err := client.Get(plaintext.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("absolute-form HTTP request returned %d", resp.StatusCode)
	}
	if conn, err := relay.DialCONNECT(t.Context(), hostURL, plaintext.Listener.Addr().String()); err == nil {
		conn.Close()
		t.Fatal("CONNECT unexpectedly allowed an HTTP-only origin")
	}
	if resp, err := client.Get("https://127.0.0.1:1/mcp"); err == nil {
		resp.Body.Close()
		t.Fatal("CONNECT unexpectedly allowed an unconfigured origin")
	}
}
