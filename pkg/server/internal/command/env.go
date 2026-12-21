package command

import (
	"fmt"
	"os"
	"runtime"
	"strings"

	"mcp-relay/pkg/permission"
)

const commandEnvPrefix = "MCP_RELAY_COMMAND_ENV_"

func exportedCommandValue(name string) (string, bool) {
	if !commandVariableName.MatchString(name) || strings.HasPrefix(strings.ToUpper(name), "MCP_RELAY_") {
		return "", false
	}
	return os.LookupEnv(commandEnvPrefix + commandEnvKey(name))
}

func commandEnvKey(name string) string {
	if runtime.GOOS == "windows" {
		return strings.ToUpper(name)
	}
	return name
}

func requestEnvironment(env map[string]string, policy *permission.Policy) (map[string]string, error) {
	if len(env) == 0 {
		return nil, nil
	}
	approved := make(map[string]string, len(env))
	for name, value := range env {
		key := commandEnvKey(name)
		if !policy.AllowsEnv(key) {
			return nil, fmt.Errorf("environment variable is not allowed for commands: %w", os.ErrPermission)
		}
		if _, exists := approved[key]; exists {
			return nil, fmt.Errorf("duplicate command environment variable: %w", os.ErrPermission)
		}
		expanded, err := expandCommandValue(value)
		if err != nil {
			return nil, fmt.Errorf("%s: %v: %w", key, err, os.ErrPermission)
		}
		if strings.ContainsRune(expanded, 0) {
			return nil, fmt.Errorf("invalid value for %s: %w", key, os.ErrPermission)
		}
		exported, pinned := exportedCommandValue(key)
		if commandEnvKey("KUBECONFIG") == key && !pinned {
			exported, pinned = os.LookupEnv("KUBECONFIG")
			if !pinned || exported == "" {
				return nil, fmt.Errorf("KUBECONFIG requires a host-configured value: %w", os.ErrPermission)
			}
		}
		if pinned && expanded != exported {
			return nil, fmt.Errorf("value for %s differs from the exported value: %w", key, os.ErrPermission)
		}
		approved[key] = expanded
	}
	return approved, nil
}
