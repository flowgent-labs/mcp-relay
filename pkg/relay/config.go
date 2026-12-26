// Package relay contains the configuration and JSON-RPC types used by both processes.
package relay

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"mcp-relay/pkg/permission"
)

const (
	DefaultArtifacts    = "artifacts"
	DefaultConfigPath   = "relay.yaml"
	defaultMboxVMPath   = VMProjectRoot + "/.cache"
	defaultMboxHostPath = `C:\workspace\my-projects\.cache`
	defaultPollInterval = Duration(500 * time.Millisecond)
	defaultHTTPTimeout  = Duration(60 * time.Second)
)

type Config struct {
	Queue   QueueConfig    `json:"queue"`
	Proxy   ProxyConfig    `json:"proxy"`
	Server  ServerConfig   `json:"server"`
	Logging LoggingConfig  `json:"logging"`
	Relayer *RelayerConfig `json:"relayer,omitempty"`
	Bridge  *ProxyConfig   `json:"bridge,omitempty"`
}

type RelayerConfig struct {
	NamespaceSeparator string                   `json:"namespace_separator"`
	Transport          RelayTransportConfig     `json:"transport"`
	Backends           map[string]BackendConfig `json:"backends"`
	Proxy              *ProxyConfig             `json:"proxy"`  // Legacy configuration.
	Server             *ServerConfig            `json:"server"` // Legacy configuration.
}

type RelayTransportConfig struct {
	Type    string             `json:"type"`
	File    *QueueConfig       `json:"file"`
	Connect RelayConnectConfig `json:"connect"`
	Direct  RelayDirectConfig  `json:"direct"` // Legacy configuration.
}

type RelayConnectConfig struct {
	Listen  string   `json:"listen"`
	Timeout Duration `json:"timeout"`
}

type RelayDirectConfig struct {
	Timeout      Duration `json:"timeout"`
	PollInterval Duration `json:"poll_interval"` // Accepted in legacy YAML.
}

type LoggingConfig struct {
	// The zero value of slog.Level is INFO.
	Level slog.Level `json:"level"`
}

type QueueConfig struct {
	EncryptKey   string   `json:"encrypt_key"`
	PollInterval Duration `json:"poll_interval"`
	MboxVMPath   string   `json:"mbox_vm_path"`
	MboxHostPath string   `json:"mbox_host_path"`
}

type ProxyConfig struct {
	Listen       string   `json:"listen"`
	Timeout      Duration `json:"timeout"`
	PollInterval Duration `json:"poll_interval"`
}

type ServerConfig struct {
	NamespaceSeparator string                   `json:"namespace_separator"`
	Listen             string                   `json:"listen"`
	Upstream           UpstreamConfig           `json:"upstream"`
	Command            CommandConfig            `json:"command"`
	Backends           map[string]BackendConfig `json:"backends"`
	HTTPTimeout        Duration                 `json:"-"`
	effectiveBackends  map[string]BackendConfig
}

type UpstreamConfig struct {
	Timeout   Duration
	StripMeta *bool
	Endpoints map[string]UpstreamEndpoint
}

type UpstreamEndpoint struct {
	URL        string `json:"url"`
	Endpoint   string `json:"endpoint"`
	AuthHeader string `json:"auth_header"`
	AuthEnv    string `json:"auth_env"`
	AuthValue  string `json:"auth_value"`
	StripMeta  *bool  `json:"strip_meta"`
	Auth       struct {
		Header string `json:"header"`
		Env    string `json:"env"`
		Value  string `json:"value"`
	} `json:"auth"`
}

type CommandConfig struct {
	AllowExecutables []string            `json:"allow_executables"`
	Permissions      permission.Config   `json:"permissions"`
	AllowedFlags     map[string][]string `json:"allowed_flags"`
	Timeout          Duration            `json:"timeout"`
	FileMaxBytes     int64               `json:"file_max_bytes"`
}

// CommandPolicy holds the defensive defaults for an executable.
type CommandPolicy struct {
	Flags                   []string
	FlagValues              map[string]string
	DeniedArgs              []string
	DenyShellAfterDelimiter bool
	HostEnv                 []string
}

func DefaultCommandPolicy(name string) CommandPolicy {
	const label = `^([a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?)?$`
	switch name {
	case "egctl":
		return CommandPolicy{
			Flags:      []string{"--namespace", "-n"},
			FlagValues: map[string]string{"--namespace": label, "-n": label},
		}
	case "find":
		return CommandPolicy{
			Flags:      []string{"-name", "-iname", "-path", "-type", "-maxdepth", "-mindepth", "-print", "-print0"},
			DeniedArgs: []string{"-delete", "-exec", "-execdir", "-ok", "-okdir", "-fls", "-fprint", "-fprint0", "-fprintf"},
		}
	case "gcloud":
		return CommandPolicy{
			Flags: []string{"--project", "--format", "--limit", "--quiet", "--freshness", "--order", "--range", "--verbosity", "--location", "--no-use-legacy-sql"},
			FlagValues: map[string]string{
				"--project": `^(?:[A-Za-z0-9][A-Za-z0-9.-]*:)?(?:[a-z][-a-z0-9]{4,28}[a-z0-9]|[0-9]+)$`,
			},
		}
	case "grep":
		return CommandPolicy{Flags: []string{"-e", "-F", "-E", "-i", "-n", "-v", "-w", "-c", "-m"}}
	case "kubectl":
		return CommandPolicy{
			Flags: []string{
				"--namespace", "-n", "--request-timeout", "-o", "--output", "--field-selector",
				"-l", "--selector", "--filename", "-f", "--dry-run", "--ignore-not-found", "--wait",
				"--sort-by", "--since", "--since-time", "--tail", "--limit-bytes", "--timestamps",
				"--previous", "-p", "--container", "-c", "--pod-running-timeout", "--image",
				"--attach", "--profile", "--quiet",
			},
			FlagValues:              map[string]string{"--namespace": label, "-n": label, "--container": label, "-c": label},
			DenyShellAfterDelimiter: true,
			HostEnv:                 []string{"KUBECONFIG"},
		}
	case "ls":
		return CommandPolicy{Flags: []string{"-a", "-l", "-la", "-al", "-h", "-lh"}}
	}
	return CommandPolicy{}
}

type SharedRoot struct {
	Host      string
	VM        string
	Artifacts string
}

type Duration time.Duration

func applyConfigDefault(cfg any) {
	switch c := cfg.(type) {
	case *Config:
		if c.Queue.PollInterval == 0 {
			c.Queue.PollInterval = defaultPollInterval
		}
		if c.Queue.MboxVMPath == "" {
			c.Queue.MboxVMPath = defaultMboxVMPath
		}
		if c.Queue.MboxHostPath == "" {
			c.Queue.MboxHostPath = defaultMboxHostPath
		}
		if c.Proxy.Listen == "" {
			c.Proxy.Listen = "127.0.0.1:8080"
		}
		if c.Proxy.Timeout == 0 {
			c.Proxy.Timeout = defaultHTTPTimeout
		}
		if c.Proxy.PollInterval == 0 {
			c.Proxy.PollInterval = c.Queue.PollInterval
		}
		if c.Server.HTTPTimeout == 0 {
			c.Server.HTTPTimeout = defaultHTTPTimeout
		}
		applyConfigDefault(&c.Server.Upstream)
		applyConfigDefault(&c.Server.Command)
	case *UpstreamConfig:
		if c.Timeout == 0 {
			c.Timeout = Duration(30 * time.Second)
		}
		if c.StripMeta == nil {
			strip := true
			c.StripMeta = &strip
		}
	case *UpstreamEndpoint:
		if c.URL == "" {
			c.URL = c.Endpoint
		}
		if c.AuthHeader == "" {
			c.AuthHeader = c.Auth.Header
		}
		if c.AuthEnv == "" {
			c.AuthEnv = c.Auth.Env
		}
		if c.AuthValue == "" {
			c.AuthValue = c.Auth.Value
		}
		if c.AuthHeader == "" {
			c.AuthHeader = "Authorization"
		}
	case *CommandConfig:
		if c.Timeout == 0 {
			c.Timeout = Duration(30 * time.Second)
		}
		if c.FileMaxBytes == 0 {
			c.FileMaxBytes = 128 << 20
		}
		if c.Permissions.PrefixEnvs == nil {
			c.Permissions.PrefixEnvs = []string{"KUBE_", "KUBECONFIG"}
		}
		if c.Permissions.Allow == nil && c.AllowExecutables != nil {
			c.Permissions.Allow = make([]string, 0, len(c.AllowExecutables)*3)
			for _, executable := range c.AllowExecutables {
				for _, shell := range []string{"Bash", "PowerShell", "WinDOS"} {
					c.Permissions.Allow = append(c.Permissions.Allow, shell+"("+executable+" *)")
				}
			}
		}
		if c.Permissions.Allow == nil {
			c.Permissions.Allow = []string{
				"Bash(kubectl *)",
				"Bash(gcloud *)",
				"Bash(make *)",
				"Bash(cargo build *)",
				"Bash(cargo check *)",
				"Bash(cargo test *)",
				"Bash(go *)",
				"Bash(java *)",
				"Bash(mvn *)",
				"Bash(mvnw *)",
				"Bash(gradle *)",
				"Bash(gradlew *)",
				"WebFetch(domain:github.com)",
			}
		}
		if c.Permissions.Deny == nil {
			c.Permissions.Deny = []string{
				"Read(.credentials)",
				"Read(./.env)",
				"Read(./.env.*)",
				"Read(./secrets/**)",
				"Read(.claude/settings.json)",
			}
		}
	}
}

func (c UpstreamConfig) WithDefaults() UpstreamConfig {
	applyConfigDefault(&c)
	return c
}

func (c UpstreamEndpoint) WithDefaults() UpstreamEndpoint {
	applyConfigDefault(&c)
	return c
}

func (c *UpstreamConfig) UnmarshalJSON(data []byte) error {
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(data, &entries); err != nil {
		return err
	}
	for name, raw := range entries {
		switch name {
		case "timeout":
			if err := json.Unmarshal(raw, &c.Timeout); err != nil {
				return fmt.Errorf("upstream timeout: %w", err)
			}
		case "strip_meta":
			if err := json.Unmarshal(raw, &c.StripMeta); err != nil {
				return fmt.Errorf("upstream strip_meta: %w", err)
			}
		default:
			if strings.TrimSpace(name) == "" {
				return errors.New("upstream name must be nonempty")
			}
			var endpoint UpstreamEndpoint
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&endpoint); err != nil {
				return fmt.Errorf("upstream %q: %w", name, err)
			}
			if c.Endpoints == nil {
				c.Endpoints = make(map[string]UpstreamEndpoint)
			}
			c.Endpoints[name] = endpoint
		}
	}
	return nil
}

func (c CommandConfig) WithDefaults() CommandConfig {
	applyConfigDefault(&c)
	return c
}

func (d *Duration) UnmarshalJSON(data []byte) error {
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	duration, err := time.ParseDuration(value)
	if err != nil {
		return err
	}
	if duration <= 0 {
		return errors.New("duration must be positive")
	}
	*d = Duration(duration)
	return nil
}

// LoadConfig overlays a YAML mapping on the built-in defaults. Only the
// implicit default path may be absent.
func LoadConfig(path, defaultPath string, cfg any) error {
	implicit := path == ""
	if implicit {
		path = defaultPath
	}
	data, err := os.ReadFile(path)
	if implicit && errors.Is(err, os.ErrNotExist) {
		return finalizeConfig(cfg)
	}
	if err != nil {
		return err
	}
	if err := decodeConfig(data, cfg); err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if err := finalizeConfig(cfg); err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	return nil
}

func finalizeConfig(cfg any) error {
	if c, ok := cfg.(*Config); ok {
		if err := c.applyRelayer(); err != nil {
			return err
		}
		if c.Bridge != nil {
			c.Proxy = *c.Bridge
		}
		backends, err := c.Server.EffectiveBackends()
		if err != nil {
			return err
		}
		c.Server.effectiveBackends = backends
	}
	applyConfigDefault(cfg)
	switch c := cfg.(type) {
	case *CommandConfig:
		return validateCommandPermissions(*c)
	default:
		return nil
	}
}

func validateCommandPermissions(cfg CommandConfig) error {
	if _, err := permission.Compile(cfg.Permissions); err != nil {
		return fmt.Errorf("server.command.permissions: %w", err)
	}
	return nil
}

func decodeConfig(data []byte, cfg any) error {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if !json.Valid(data) || bytes.TrimSpace(data)[0] != '{' {
		var err error
		data, err = configYAMLToJSON(data)
		if err != nil {
			return err
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return decoder.Decode(cfg)
}

func CheckDirectory(path string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("shared directory must be an absolute path: %q", path)
	}
	stat, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !stat.IsDir() {
		return fmt.Errorf("shared path is not a directory: %q", path)
	}
	return nil
}

type yamlMapping struct {
	indent  int
	fields  map[string]any
	pending string
	listKey string
}

// configYAMLToJSON handles the YAML block mappings, string lists, and scalars
// used by configuration. The common JSON decoder then applies struct types.
func configYAMLToJSON(data []byte) ([]byte, error) {
	root := make(map[string]any)
	stack := []yamlMapping{{fields: root}}
	atStart, ended := true, false
	for i, raw := range strings.Split(string(data), "\n") {
		raw = strings.TrimRight(raw, "\r")
		line := strings.TrimLeft(raw, " ")
		indent := len(raw) - len(line)
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if ended {
			return nil, fmt.Errorf("line %d: expected a single YAML document", i+1)
		}
		if indent == 0 && (strings.HasPrefix(line, "---") || strings.HasPrefix(line, "...")) {
			switch yamlPlainValue(line) {
			case "---":
				if !atStart {
					return nil, fmt.Errorf("line %d: expected a single YAML document", i+1)
				}
				atStart = false
				continue
			case "...":
				ended = true
				continue
			}
		}
		atStart = false
		if line[0] == '\t' {
			return nil, fmt.Errorf("line %d: use spaces for YAML indentation", i+1)
		}
		parent := &stack[len(stack)-1]
		if indent > parent.indent {
			if parent.pending == "" {
				return nil, fmt.Errorf("line %d: unexpected YAML indentation", i+1)
			}
			key := parent.pending
			parent.pending = ""
			if strings.HasPrefix(line, "- ") {
				parent.fields[key] = []string{}
				stack = append(stack, yamlMapping{indent: indent, fields: parent.fields, listKey: key})
			} else {
				child := make(map[string]any)
				parent.fields[key] = child
				stack = append(stack, yamlMapping{indent: indent, fields: child})
			}
		} else if indent < parent.indent {
			for stack[len(stack)-1].indent > indent {
				stack = stack[:len(stack)-1]
			}
			if stack[len(stack)-1].indent != indent {
				return nil, fmt.Errorf("line %d: inconsistent YAML indentation", i+1)
			}
		}
		parent = &stack[len(stack)-1]
		if parent.listKey != "" {
			rawItem, ok := strings.CutPrefix(line, "- ")
			if !ok {
				return nil, fmt.Errorf("line %d: expected a YAML list item", i+1)
			}
			value, _, err := yamlValue(strings.TrimSpace(rawItem))
			item, isString := value.(string)
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", i+1, err)
			}
			if !isString {
				return nil, fmt.Errorf("line %d: expected a YAML string list item", i+1)
			}
			parent.fields[parent.listKey] = append(parent.fields[parent.listKey].([]string), item)
			continue
		}
		key, rawValue, err := yamlEntry(line)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		if _, exists := parent.fields[key]; exists {
			return nil, fmt.Errorf("line %d: duplicate YAML field %q", i+1, key)
		}
		value, nested, err := yamlValue(rawValue)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		parent.fields[key] = value
		parent.pending = ""
		if nested {
			parent.pending = key
		}
	}
	return json.Marshal(root)
}

func yamlEntry(line string) (key, value string, err error) {
	if isQuote(line[0]) {
		key, value, err = yamlQuoted(line)
		if err != nil {
			return "", "", err
		}
		value = strings.TrimLeft(value, " \t")
	} else {
		i := strings.IndexByte(line, ':')
		if i < 0 {
			return "", "", errors.New("expected a YAML field and value")
		}
		key, value = strings.TrimSpace(line[:i]), line[i:]
		if strings.ContainsAny(key, " \t#{}[],&*!|>%@`'\"") {
			return "", "", errors.New("quote YAML keys with special characters")
		}
	}
	if key == "" || value == "" || value[0] != ':' ||
		(len(value) > 1 && value[1] != ' ' && value[1] != '\t') {
		return "", "", errors.New("expected a YAML field followed by a colon and space")
	}
	return key, strings.TrimLeft(value[1:], " \t"), nil
}

func yamlValue(raw string) (value any, nested bool, err error) {
	if strings.HasPrefix(raw, "[") {
		list, err := yamlList(raw)
		return list, false, err
	}
	if raw != "" && isQuote(raw[0]) {
		value, rest, err := yamlQuoted(raw)
		if err != nil {
			return nil, false, err
		}
		tail := strings.TrimLeft(rest, " \t")
		if rest != "" && (tail == rest || (tail != "" && !strings.HasPrefix(tail, "#"))) {
			return nil, false, errors.New("unexpected text after quoted YAML value")
		}
		return value, false, nil
	}
	raw = yamlPlainValue(raw)
	switch strings.ToLower(raw) {
	case "":
		return nil, true, nil
	case "null", "~":
		return nil, false, nil
	case "true":
		return true, false, nil
	case "false":
		return false, false, nil
	case "{}":
		return map[string]any{}, false, nil
	}
	if strings.ContainsRune("{[&*!|>%@`", rune(raw[0])) ||
		raw == "-" || strings.HasPrefix(raw, "- ") || strings.Contains(raw, ": ") || strings.Contains(raw, ":\t") {
		return nil, false, errors.New("use a nested YAML mapping or a single-line scalar")
	}
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return n, false, nil
	}
	return raw, false, nil
}

func yamlList(raw string) ([]string, error) {
	items := []string{}
	rest := raw[1:]
	for {
		rest = strings.TrimLeft(rest, " \t")
		if strings.HasPrefix(rest, "]") {
			tail := strings.TrimSpace(rest[1:])
			if tail == "" || strings.HasPrefix(tail, "#") {
				return items, nil
			}
			return nil, errors.New("unexpected text after YAML list")
		}
		if rest == "" {
			return nil, errors.New("unterminated YAML list")
		}
		var item string
		if isQuote(rest[0]) {
			var err error
			item, rest, err = yamlQuoted(rest)
			if err != nil {
				return nil, err
			}
		} else {
			end := strings.IndexAny(rest, ",]")
			if end < 0 {
				return nil, errors.New("unterminated YAML list")
			}
			item, rest = strings.TrimSpace(rest[:end]), rest[end:]
		}
		items = append(items, item)
		rest = strings.TrimLeft(rest, " \t")
		if strings.HasPrefix(rest, ",") {
			rest = rest[1:]
		} else if !strings.HasPrefix(rest, "]") {
			return nil, errors.New("expected a comma or closing bracket in YAML list")
		}
	}
}

func yamlPlainValue(raw string) string {
	for i := range len(raw) {
		if raw[i] == '#' && (i == 0 || raw[i-1] == ' ' || raw[i-1] == '\t') {
			return strings.TrimSpace(raw[:i])
		}
	}
	return strings.TrimSpace(raw)
}

func isQuote(c byte) bool { return c == '\'' || c == '"' }

func yamlQuoted(raw string) (value, rest string, err error) {
	quote := raw[0]
	for i := 1; i < len(raw); i++ {
		switch {
		case quote == '"' && raw[i] == '\\':
			i++
		case raw[i] == quote:
			if quote == '\'' {
				if i+1 < len(raw) && raw[i+1] == quote {
					i++
					continue
				}
				return strings.ReplaceAll(raw[1:i], "''", "'"), raw[i+1:], nil
			}
			if err := json.Unmarshal([]byte(raw[:i+1]), &value); err != nil {
				return "", "", errors.New("invalid escape in double-quoted YAML string")
			}
			return value, raw[i+1:], nil
		}
	}
	return "", "", errors.New("unterminated quoted YAML string")
}
