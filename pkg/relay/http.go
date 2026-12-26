package relay

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"
)

// RelayTransport exposes a request/response ingress. The file adapter queues
// the RPC bytes while direct transport sends them over the network.
type RelayTransport interface {
	ServeHTTP(http.ResponseWriter, *http.Request)
}

func ServeHTTP(ctx context.Context, address string, handler RelayTransport) error {
	server := &http.Server{Addr: address, Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	stopped := make(chan error, 1)
	go func() { stopped <- server.Serve(listener) }()
	select {
	case err := <-stopped:
		return err
	case <-ctx.Done():
		return server.Close()
	}
}

// BridgeCONNECT upgrades an HTTP/1.1 CONNECT request to a bidirectional stream.
func BridgeCONNECT(w http.ResponseWriter, r *http.Request, dial func(context.Context, string) (net.Conn, error)) {
	if _, _, err := net.SplitHostPort(r.Host); err != nil {
		http.Error(w, "CONNECT requires host:port", http.StatusBadRequest)
		return
	}
	upstream, err := dial(r.Context(), r.Host)
	if err != nil {
		http.Error(w, "CONNECT upstream unavailable", http.StatusBadGateway)
		return
	}
	defer upstream.Close()
	downstream, wire, err := http.NewResponseController(w).Hijack()
	if err != nil {
		http.Error(w, "CONNECT requires HTTP/1.1", http.StatusHTTPVersionNotSupported)
		return
	}
	defer downstream.Close()
	downstream.SetDeadline(time.Time{})
	if _, err := wire.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	if err := wire.Flush(); err != nil {
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		copyHalf(upstream, wire.Reader)
	}()
	copyHalf(downstream, upstream)
	<-done
}

func copyHalf(dst net.Conn, src io.Reader) {
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		return
	}
	if conn, ok := dst.(interface{ CloseWrite() error }); ok {
		conn.CloseWrite()
	} else {
		dst.Close()
	}
}

// DialCONNECT performs a standard CONNECT handshake with the next HTTP proxy.
func DialCONNECT(ctx context.Context, proxy *url.URL, target string) (net.Conn, error) {
	address := proxy.Host
	if proxy.Port() == "" {
		port := "80"
		if proxy.Scheme == "https" {
			port = "443"
		}
		address = net.JoinHostPort(proxy.Hostname(), port)
	}
	dialer := net.Dialer{Timeout: 10 * time.Second}
	var conn net.Conn
	var err error
	if proxy.Scheme == "https" {
		tlsDialer := tls.Dialer{NetDialer: &dialer, Config: &tls.Config{ServerName: proxy.Hostname(), MinVersion: tls.VersionTLS12}}
		conn, err = tlsDialer.DialContext(ctx, "tcp", address)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", address)
	}
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	req := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: target}, Host: target}
	if err := req.Write(conn); err != nil {
		conn.Close()
		return nil, err
	}
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, req)
	if err != nil {
		conn.Close()
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		conn.Close()
		return nil, fmt.Errorf("CONNECT returned HTTP %d", resp.StatusCode)
	}
	conn.SetDeadline(time.Time{})
	return &bufferedConn{Conn: conn, reader: reader}, nil
}

type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

func (c *bufferedConn) CloseWrite() error {
	if conn, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return conn.CloseWrite()
	}
	return c.Close()
}
