package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"mcp-relay/relay"
)

func TestExplicitAllowedCommandsReplaceDefaults(t *testing.T) {
	for _, test := range []struct {
		name string
		yaml string
		want map[string][]string
	}{
		{"empty", "server:\n  command:\n    allow_commands: {}\n", map[string][]string{}},
		{"custom", "server:\n  command:\n    allow_commands:\n      bash: [cat]\n", map[string][]string{"bash": {"cat"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "relay.yaml")
			if err := os.WriteFile(path, []byte(test.yaml), 0600); err != nil {
				t.Fatal(err)
			}
			var cfg relay.Config
			if err := relay.LoadConfig(path, relay.DefaultConfigPath, &cfg); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(cfg.Server.Command.AllowCommands, test.want) {
				t.Fatalf("allow_commands = %v, want %v", cfg.Server.Command.AllowCommands, test.want)
			}
			if cfg.Server.Command.Timeout != (relay.CommandConfig{}).WithDefaults().Timeout {
				t.Fatalf("allowlist override also changed the timeout: %v", cfg.Server.Command.Timeout)
			}
		})
	}
}
