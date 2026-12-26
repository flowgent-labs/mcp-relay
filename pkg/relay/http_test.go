package relay

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestCONNECTAcrossRelayPair(t *testing.T) {
	resource := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer resource-fixture" || r.TLS == nil {
			t.Error("resource did not receive end-to-end TLS and the caller credential")
		}
		fmt.Fprint(w, "connected")
	}))
	defer resource.Close()
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Header.Get("Authorization") != "" {
			t.Error("host relay did not receive a plain CONNECT handshake")
		}
		BridgeCONNECT(w, r, func(ctx context.Context, target string) (net.Conn, error) {
			if target != resource.Listener.Addr().String() {
				return nil, fmt.Errorf("unexpected test destination")
			}
			return (&net.Dialer{}).DialContext(ctx, "tcp", target)
		})
	}))
	defer host.Close()
	hostURL, err := url.Parse(host.URL)
	if err != nil {
		t.Fatal(err)
	}
	entry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		BridgeCONNECT(w, r, func(ctx context.Context, target string) (net.Conn, error) {
			return DialCONNECT(ctx, hostURL, target)
		})
	}))
	defer entry.Close()
	entryURL, err := url.Parse(entry.URL)
	if err != nil {
		t.Fatal(err)
	}

	transport := resource.Client().Transport.(*http.Transport).Clone()
	defer transport.CloseIdleConnections()
	transport.Proxy = http.ProxyURL(entryURL)
	client := &http.Client{Transport: transport}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, resource.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer resource-fixture")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil || string(data) != "connected" {
		t.Fatalf("unexpected tunneled response: %q (%v)", data, err)
	}
}
