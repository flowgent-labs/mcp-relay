package relay

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestExampleMatchesBuiltInDefaults(t *testing.T) {
	var example, defaults Config
	if err := LoadConfig(filepath.Join("..", "..", "config", "relay.yaml"), "", &example); err != nil {
		t.Fatal(err)
	}
	if err := LoadConfig("", filepath.Join(t.TempDir(), DefaultConfigPath), &defaults); err != nil {
		t.Fatal(err)
	}
	got, err := example.Server.EffectiveBackends()
	if err != nil {
		t.Fatal(err)
	}
	want, err := defaults.Server.EffectiveBackends()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) || example.Queue != defaults.Queue || example.Proxy != defaults.Proxy || example.Logging != defaults.Logging {
		t.Fatalf("YAML example does not preserve built-in routes or transport defaults")
	}
}

func TestCanonicalBackendsWinOverLegacyEntries(t *testing.T) {
	const config = `
server:
  upstream:
    sonar:
      url: https://old.example/mcp
relayer:
  transport:
    type: direct
  server:
    listen: "127.0.0.1:8081"
    backends:
      sonar:
        endpoint: https://new.example/mcp
        auth:
          header: X-Test
          env: TEST_RELAY_TOKEN
      west:
        kind: relay
        endpoint: https://relay.example/mcp
      exec:
        kind: command
        allow_executables: [make]
        prefix_envs: [KUBE_]
`
	var cfg Config
	if err := decodeConfig([]byte(config), &cfg); err != nil {
		t.Fatal(err)
	}
	if err := finalizeConfig(&cfg); err != nil {
		t.Fatal(err)
	}
	routes, err := cfg.Server.EffectiveBackends()
	if err != nil || routes["sonar"].URL != "https://new.example/mcp" || routes["sonar"].AuthHeader != "X-Test" ||
		routes["west"].Kind != "relay" || !reflect.DeepEqual(routes["exec"].Permissions.PrefixEnvs, []string{"KUBE_"}) ||
		cfg.Server.Listen != "127.0.0.1:8081" {
		t.Fatalf("unexpected effective backends: %+v (%v)", routes, err)
	}
}

func TestNamespaceSeparatorValidation(t *testing.T) {
	for _, tt := range []struct {
		separator, backend string
		valid              bool
	}{
		{"", "team_west", true},
		{"_", "team-west", true},
		{"_", "team_west", false},
		{"__", "team__west", false},
		{"/", "team-west", false},
	} {
		config := ServerConfig{NamespaceSeparator: tt.separator, Backends: map[string]BackendConfig{
			tt.backend: {UpstreamEndpoint: UpstreamEndpoint{URL: "https://example.com/mcp"}},
		}}
		if _, err := config.EffectiveBackends(); (err == nil) != tt.valid {
			t.Errorf("separator %q with backend %q: %v", tt.separator, tt.backend, err)
		}
	}
}

func TestLoadConfigOverlaysYAML(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.yaml")
	data := `# Config overrides
--- # Start of the settings
queue:
  mbox_host_path: 'C:\workspace\proj\.relay\mailbox' # Windows paths use single quotes
  mbox_vm_path: "/workspace/.relay/mailbox"
  encrypt_key: 'it''s # literal'
  poll_interval: 100ms
proxy:
  timeout: 2s
server:
  upstream:
    timeout: 4s
    strip_meta: false
    sonarqube:
      url: https://sonarqube.example.com/mcp
      auth_env: SONAR_TOKEN
    default:
      url: https://mcp.example.com/mcp
      auth_header: X-API-Key
      strip_meta: false
  command:
    permissions:
      allow:
        - Bash(echo *)
        - "Bash(cat *)" # Quoted and plain entries are supported.
logging:
  level: DEBUG
...
`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	var cfg Config
	if err := LoadConfig("", path, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Queue.MboxHostPath != `C:\workspace\proj\.relay\mailbox` || cfg.Queue.MboxVMPath != "/workspace/.relay/mailbox" ||
		cfg.Queue.EncryptKey != "it's # literal" || cfg.Proxy.Timeout != Duration(2*time.Second) ||
		cfg.Proxy.PollInterval != Duration(100*time.Millisecond) ||
		cfg.Logging.Level != slog.LevelDebug ||
		!reflect.DeepEqual(cfg.Server.Command.Permissions.Allow, []string{"Bash(echo *)", "Bash(cat *)"}) {
		t.Fatal("YAML overrides did not produce the expected configuration")
	}
	upstream := cfg.Server.Upstream
	sonar, fallback := upstream.Endpoints["sonarqube"], upstream.Endpoints["default"]
	if upstream.Timeout != Duration(4*time.Second) || upstream.StripMeta == nil || *upstream.StripMeta ||
		sonar.URL != "https://sonarqube.example.com/mcp" || sonar.AuthEnv != "SONAR_TOKEN" ||
		sonar.StripMeta != nil || fallback.AuthHeader != "X-API-Key" ||
		fallback.StripMeta == nil || *fallback.StripMeta {
		t.Fatal("YAML upstream names or options did not load correctly")
	}
}

func TestLoadConfigMissingFile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.yaml")
	cfg := struct{}{}
	if err := LoadConfig("", missing, &cfg); err != nil {
		t.Fatalf("implicit config file: %v", err)
	}
	if err := LoadConfig(missing, missing, &cfg); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("explicit config file: %v", err)
	}
}

func TestLoadConfigRejectsInvalidYAML(t *testing.T) {
	for _, data := range []string{
		"unknown: true\n",
		"port: 8080\nport: 9090\n",
		"port: 8080\n  port: 9090\n",
		"port: [8080]\n",
	} {
		path := filepath.Join(t.TempDir(), "invalid.yaml")
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		var cfg struct {
			Port int `json:"port"`
		}
		if err := LoadConfig(path, "", &cfg); err == nil {
			t.Errorf("accepted invalid configuration %q", data)
		}
	}
}

func TestInvalidPermissionConfiguration(t *testing.T) {
	for _, body := range []string{
		"server:\n  command:\n    permissions:\n      allow:\n        - \"Bash(\"\n",
		"server:\n  command:\n    permissions:\n      allow:\n        - false\n",
		"server:\n  command:\n    permissions:\n      allow:\n        - Bash(go *)\n        extra: []\n",
		"server:\n  command:\n    permissions:\n      deny: ['Read(../outside)']\n",
		"logging:\n  level: invalid\n",
	} {
		filename := filepath.Join(t.TempDir(), "relay.yaml")
		if err := os.WriteFile(filename, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		var cfg Config
		if err := LoadConfig(filename, "", &cfg); err == nil {
			t.Errorf("accepted invalid configuration %q", body)
		}
	}
}
