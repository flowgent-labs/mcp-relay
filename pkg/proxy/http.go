package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"

	"mcp-relay/pkg/relay"
)

func newHTTPProxy(endpoint string) (http.Handler, error) {
	target, err := url.Parse(endpoint)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Hostname() == "" ||
		target.User != nil || target.Fragment != "" || target.RawQuery != "" {
		return nil, fmt.Errorf("proxy.server_endpoint must be an HTTP(S) URL")
	}
	rpc := httputil.NewSingleHostReverseProxy(target)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != "" {
			http.Error(w, "browser origin forbidden", http.StatusForbidden)
			return
		}
		switch {
		case r.Method == http.MethodConnect:
			relay.BridgeCONNECT(w, r, func(ctx context.Context, addr string) (net.Conn, error) {
				return relay.DialCONNECT(ctx, target, addr)
			})
		case r.URL.IsAbs():
			http.Error(w, "upstream requests require CONNECT", http.StatusForbidden)
		default:
			rpc.ServeHTTP(w, r)
		}
	}), nil
}
