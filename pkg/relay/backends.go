package relay

import (
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"strings"
)

const DefaultCommandBackend = "command-exec"

var backendName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
var executableName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)

type BackendConfig struct {
	Kind string `json:"kind"`
	UpstreamEndpoint
	CommandConfig
	PrefixEnvs []string `json:"prefix_envs"`
}

type NamespaceSeparator string

const DefaultNamespaceSeparator NamespaceSeparator = "__"

func ParseNamespaceSeparator(value string) (NamespaceSeparator, error) {
	switch value {
	case "", string(DefaultNamespaceSeparator):
		return DefaultNamespaceSeparator, nil
	case "_":
		return "_", nil
	default:
		return "", fmt.Errorf("namespace_separator must be %q or %q", DefaultNamespaceSeparator, "_")
	}
}

func (s NamespaceSeparator) validNamespace(name string) bool {
	return backendName.MatchString(name) && !strings.Contains(name, string(s)) && !strings.HasSuffix(name, "_")
}

func (s NamespaceSeparator) SplitToolName(name string) (namespace, tool string, ok bool) {
	namespace, tool, found := strings.Cut(name, string(s))
	return namespace, tool, found && s.validNamespace(namespace) && tool != ""
}

func SplitToolName(name string) (namespace, tool string, ok bool) {
	return DefaultNamespaceSeparator.SplitToolName(name)
}

func (c ServerConfig) EffectiveBackends() (map[string]BackendConfig, error) {
	separator, err := ParseNamespaceSeparator(c.NamespaceSeparator)
	if err != nil {
		return nil, err
	}
	if c.effectiveBackends != nil {
		return c.effectiveBackends, nil
	}
	legacy := c.Upstream.WithDefaults()
	backends := make(map[string]BackendConfig, len(legacy.Endpoints)+len(c.Backends)+1)
	for name, endpoint := range legacy.Endpoints {
		backends[name] = BackendConfig{Kind: "upstream", UpstreamEndpoint: endpoint}
	}
	if len(c.Backends) == 0 || c.Command.hasBoundary() || c.Command.Timeout != 0 {
		backends[DefaultCommandBackend] = BackendConfig{Kind: "command", CommandConfig: c.Command}
	}
	maps.Copy(backends, c.Backends)
	for name, backend := range backends {
		if !separator.validNamespace(name) {
			return nil, fmt.Errorf("invalid backend namespace %q for separator %q", name, separator)
		}
		if backend.Kind == "" {
			backend.Kind = "upstream"
		}
		if backend.URL != "" && backend.Endpoint != "" && backend.URL != backend.Endpoint {
			return nil, fmt.Errorf("backend %q has conflicting url and endpoint", name)
		}
		backend.UpstreamEndpoint = backend.UpstreamEndpoint.WithDefaults()
		hasBoundary := backend.CommandConfig.hasBoundary() || backend.PrefixEnvs != nil
		switch backend.Kind {
		case "upstream", "relay":
			if hasBoundary {
				return nil, fmt.Errorf("backend %q: execution boundaries require kind command", name)
			}
			if backend.Kind == "relay" && backend.Endpoint == "" {
				return nil, fmt.Errorf("backend %q: relay requires endpoint", name)
			}
		case "command":
			if backend.URL == "" {
				if _, configured := c.Backends[name]; !hasBoundary && configured {
					return nil, fmt.Errorf("backend %q: command requires an execution boundary or endpoint", name)
				}
				if backend.FileMaxBytes < 0 {
					return nil, fmt.Errorf("backend %q: file_max_bytes must be positive", name)
				}
				for _, executable := range backend.AllowExecutables {
					if !executableName.MatchString(executable) {
						return nil, fmt.Errorf("backend %q: invalid executable name %q", name, executable)
					}
				}
				if backend.PrefixEnvs != nil {
					backend.Permissions.PrefixEnvs = backend.PrefixEnvs
				}
				backend.CommandConfig = backend.CommandConfig.WithDefaults()
				if err := validateCommandPermissions(backend.CommandConfig); err != nil {
					return nil, fmt.Errorf("backend %q: %w", name, err)
				}
				backends[name] = backend
				continue
			}
			if hasBoundary {
				return nil, fmt.Errorf("backend %q: delegated commands cannot define an execution boundary", name)
			}
			if named, ok := backends[backend.Endpoint]; ok && named.Kind == "relay" {
				delegate := named.UpstreamEndpoint.WithDefaults()
				if backend.AuthEnv != "" || backend.AuthValue != "" {
					delegate.AuthEnv, delegate.AuthValue, delegate.AuthHeader = backend.AuthEnv, backend.AuthValue, backend.AuthHeader
				}
				if backend.StripMeta != nil {
					delegate.StripMeta = backend.StripMeta
				}
				backend.UpstreamEndpoint = delegate
				if backend.Timeout == 0 {
					backend.Timeout = named.Timeout
				}
			}
		default:
			return nil, fmt.Errorf("backend %q: unsupported kind %q", name, backend.Kind)
		}
		uri, err := url.Parse(backend.URL)
		if err != nil || (uri.Scheme != "http" && uri.Scheme != "https") || uri.Hostname() == "" || uri.User != nil || uri.Fragment != "" {
			return nil, fmt.Errorf("backend %q: expected an absolute HTTP(S) endpoint", name)
		}
		if backend.Timeout == 0 {
			backend.Timeout = legacy.Timeout
		}
		if backend.StripMeta == nil {
			backend.StripMeta = legacy.StripMeta
		}
		backends[name] = backend
	}
	return backends, nil
}

func (c CommandConfig) hasBoundary() bool {
	return c.AllowExecutables != nil || c.Permissions.Allow != nil || c.Permissions.Deny != nil ||
		c.Permissions.Ask != nil || c.Permissions.PrefixEnvs != nil || c.AllowedFlags != nil || c.FileMaxBytes != 0
}

func (c *Config) applyRelayer() error {
	if c.Relayer == nil {
		return nil
	}
	r := c.Relayer
	if r.Transport.File != nil {
		c.Queue = *r.Transport.File
	}
	c.Proxy = r.Proxy
	legacy := c.Server
	c.Server = r.Server
	if len(legacy.Upstream.Endpoints) != 0 && len(c.Server.Upstream.Endpoints) == 0 {
		c.Server.Upstream = legacy.Upstream
	}
	if !c.Server.Command.hasBoundary() && c.Server.Command.Timeout == 0 {
		c.Server.Command = legacy.Command
	}
	switch r.Transport.Type {
	case "", "file":
		if c.Proxy.ServerEndpoint != "" || c.Server.Listen != "" || r.Transport.Direct.ServerEndpoint != "" {
			return fmt.Errorf("file relay transport does not accept direct endpoints")
		}
	case "direct":
		c.Proxy.ServerEndpoint = r.Transport.Direct.ServerEndpoint
		if r.Transport.Direct.Timeout != 0 {
			c.Proxy.Timeout = r.Transport.Direct.Timeout
		}
		if r.Transport.Direct.PollInterval != 0 {
			c.Proxy.PollInterval = r.Transport.Direct.PollInterval
		}
		if c.Server.Listen == "" && c.Proxy.ServerEndpoint == "" {
			return fmt.Errorf("direct relay transport requires server.listen or transport.direct.server_endpoint")
		}
	default:
		return fmt.Errorf("unsupported relayer.transport.type %q", r.Transport.Type)
	}
	return nil
}
