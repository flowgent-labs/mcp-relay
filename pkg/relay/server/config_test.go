package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"mcp-relay/pkg/relay"
)

func TestExplicitPermissionsReplaceDefaults(t *testing.T) {
	for _, test := range []struct {
		name string
		yaml string
		want []string
	}{
		{"empty", "server:\n  command:\n    permissions:\n      allow: []\n", []string{}},
		{"custom", "server:\n  command:\n    permissions:\n      allow: ['Bash(cat *)']\n", []string{"Bash(cat *)"}},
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
			if !reflect.DeepEqual(cfg.Server.Command.Permissions.Allow, test.want) {
				t.Fatalf("permissions.allow = %v, want %v", cfg.Server.Command.Permissions.Allow, test.want)
			}
			if cfg.Server.Command.Timeout != (relay.CommandConfig{}).WithDefaults().Timeout {
				t.Fatalf("allowlist override also changed the timeout: %v", cfg.Server.Command.Timeout)
			}
		})
	}
}
