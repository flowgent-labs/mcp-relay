// Package mcp forwards tools/call over the MCP Streamable HTTP transport.
package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"mcp-relay/pkg/relay"
)

const (
	latestVersion = "2025-11-25"
	maxSessionIDs = 4096
)

var errSessionExpired = errors.New("upstream MCP session expired")

type Config = relay.UpstreamEndpoint

// Client is used serially by the request worker and owns one upstream session.
type Client struct {
	cfg       Config
	timeout   time.Duration
	http      *http.Client
	version   string
	sessionID string
	usedIDs   map[[sha256.Size]byte]struct{}
}

func NewClient(cfg Config, timeout relay.Duration) (*Client, error) {
	cfg = cfg.WithDefaults()
	endpoint, err := url.Parse(cfg.URL)
	if err != nil || endpoint.Host == "" || endpoint.User != nil ||
		(endpoint.Scheme != "http" && endpoint.Scheme != "https") ||
		endpoint.Fragment != "" {
		return nil, errors.New("upstream.url must be an HTTP(S) endpoint without userinfo or fragment")
	}
	if cfg.AuthEnv != "" {
		if cfg.AuthValue != "" {
			return nil, errors.New("set only one of upstream.auth_env and upstream.auth_value")
		}
		if cfg.AuthValue = os.Getenv(cfg.AuthEnv); cfg.AuthValue == "" {
			return nil, errors.New("upstream authentication environment variable is empty")
		}
	}
	switch strings.ToLower(cfg.AuthHeader) {
	case "host", "content-type", "accept", "mcp-session-id", "mcp-protocol-version":
		return nil, errors.New("upstream.auth_header conflicts with the MCP transport")
	}
	return &Client{
		cfg:     cfg,
		timeout: time.Duration(timeout),
		http: &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// Call sends the original JSON-RPC request body. A fresh MCP session is used
// when an incoming ID has already been sent in the current session.
func (c *Client) Call(ctx context.Context, request relay.Request, body []byte) (relay.Response, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	var key string
	if request.ID != nil {
		var err error
		key, err = relay.IDKey(request.ID)
		if err != nil {
			return relay.Response{}, err
		}
		if _, reused := c.usedIDs[sessionIDKey(key)]; reused || len(c.usedIDs) >= maxSessionIDs {
			c.closeSession(ctx)
		}
	}
	response, err := c.call(ctx, request, body, key)
	if errors.Is(err, errSessionExpired) {
		c.resetSession()
		response, err = c.call(ctx, request, body, key)
		if errors.Is(err, errSessionExpired) {
			c.resetSession()
		}
	}
	response.ID = request.ID
	return response, err
}

func (c *Client) call(ctx context.Context, request relay.Request, body []byte, key string) (relay.Response, error) {
	if err := c.ensureSession(ctx, key); err != nil {
		return relay.Response{}, err
	}
	if request.ID != nil {
		c.usedIDs[sessionIDKey(key)] = struct{}{}
	}
	response, _, err := c.exchange(ctx, request.Method, body, request.ID)
	return response, err
}

func (c *Client) ensureSession(ctx context.Context, nextID string) error {
	if c.version != "" {
		return nil
	}
	params := json.RawMessage(`{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"mcp-relay-server","version":"1.0.0"}}`)
	id := json.RawMessage(`"mcp-relay:initialize"`)
	key, _ := relay.IDKey(id)
	if key == nextID {
		id = json.RawMessage(`"mcp-relay:initialize:1"`)
		key, _ = relay.IDKey(id)
	}
	body, err := json.Marshal(relay.Request{JSONRPC: "2.0", ID: id, Method: "initialize", Params: params})
	if err != nil {
		return err
	}
	response, sessionID, err := c.exchange(ctx, "initialize", body, id)
	if err != nil {
		return err
	}
	var result struct {
		Version string `json:"protocolVersion"`
	}
	if response.Error != nil || json.Unmarshal(response.Result, &result) != nil {
		return errors.New("upstream MCP initialization failed")
	}
	switch result.Version {
	case latestVersion, "2025-06-18", "2025-03-26":
	default:
		return errors.New("unsupported upstream MCP protocol version")
	}
	c.version, c.sessionID = result.Version, sessionID
	initialized := []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if _, _, err := c.exchange(ctx, "notifications/initialized", initialized, nil); err != nil {
		c.resetSession()
		return err
	}
	c.usedIDs = map[[sha256.Size]byte]struct{}{sessionIDKey(key): {}}
	return nil
}

func sessionIDKey(key string) [sha256.Size]byte {
	return sha256.Sum256([]byte(key))
}

func (c *Client) resetSession() {
	c.version, c.sessionID, c.usedIDs = "", "", nil
}

func (c *Client) closeSession(ctx context.Context) {
	defer c.resetSession()
	if c.sessionID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	req, err := c.request(ctx, http.MethodDelete, nil)
	if err == nil {
		if res, err := c.http.Do(req); err == nil {
			res.Body.Close()
		}
	}
}

func (c *Client) request(ctx context.Context, method string, data []byte) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.cfg.URL, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json, text/event-stream")
	if c.cfg.AuthValue != "" {
		req.Header.Set(c.cfg.AuthHeader, c.cfg.AuthValue)
	}
	if c.version != "" {
		req.Header.Set("MCP-Protocol-Version", c.version)
	}
	if c.sessionID != "" {
		req.Header.Set("MCP-Session-Id", c.sessionID)
	}
	return req, nil
}

func (c *Client) exchange(ctx context.Context, method string, data []byte, id json.RawMessage) (relay.Response, string, error) {
	req, err := c.request(ctx, http.MethodPost, data)
	if err != nil {
		return relay.Response{}, "", err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return relay.Response{}, "", fmt.Errorf("upstream MCP %s: %w", method, err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound && c.sessionID != "" {
		return relay.Response{}, "", errSessionExpired
	}
	if id == nil && res.StatusCode == http.StatusAccepted {
		return relay.Response{}, "", nil
	}
	if id == nil || res.StatusCode < 200 || res.StatusCode >= 300 {
		return relay.Response{}, "", fmt.Errorf("upstream MCP %s: HTTP %d", method, res.StatusCode)
	}
	reply, err := readReply(res, id)
	return reply, res.Header.Get("MCP-Session-Id"), err
}
