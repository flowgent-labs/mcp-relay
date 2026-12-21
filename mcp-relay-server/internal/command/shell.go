package command

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

var (
	cmdletName     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*-[A-Za-z][A-Za-z0-9]*$`)
	executableName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)
)

func validShell(shell string) bool {
	return shell == "bash" || shell == "powershell" || shell == "cmd"
}

func normalizeShell(shell string) string {
	switch shell {
	case "windos", "windows":
		return "cmd"
	default:
		return shell
	}
}

func cmdBuiltin(target string) bool {
	switch strings.ToLower(target) {
	case "dir", "echo", "ver":
		return true
	default:
		return false
	}
}

func validExecutable(target string) bool {
	return filepath.IsAbs(target) && (runtime.GOOS != "windows" || strings.EqualFold(filepath.Ext(target), ".exe"))
}

func commandTargets(cfg Config) (map[string]map[string]string, error) {
	allowed := make(map[string]map[string]string, len(cfg.Allowlist))
	for shell, commands := range cfg.Allowlist {
		shell = normalizeShell(shell)
		if !validShell(shell) {
			return nil, fmt.Errorf("unknown shell in server.command.allowlist: %q", shell)
		}
		if _, exists := allowed[shell]; exists {
			return nil, fmt.Errorf("duplicate shell in server.command.allowlist: %q", shell)
		}
		targets := make(map[string]string, len(commands))
		for _, target := range commands {
			if !validExecutable(target) && !executableName.MatchString(target) {
				return nil, fmt.Errorf("invalid allowlist entry %q for shell %q", target, shell)
			}
			name := commandName(target)
			if shellExecutable(name) {
				return nil, fmt.Errorf("shell interpreter %q is not a command target", name)
			}
			if _, exists := targets[name]; exists {
				return nil, fmt.Errorf("duplicate allowlist entry %q for shell %q", name, shell)
			}
			targets[name] = shellTarget(shell, target)
		}
		allowed[shell] = targets
	}
	return allowed, nil
}

func commandName(target string) string {
	name := filepath.Base(target)
	if runtime.GOOS == "windows" && strings.EqualFold(filepath.Ext(name), ".exe") {
		return name[:len(name)-4]
	}
	return name
}

func shellExecutable(target string) bool {
	name := strings.TrimSuffix(strings.ToLower(filepath.Base(strings.ReplaceAll(target, `\`, "/"))), ".exe")
	switch name {
	case "sh", "bash", "dash", "ash", "zsh", "ksh", "fish", "csh", "tcsh", "cmd", "powershell", "pwsh":
		return true
	}
	return false
}

func shellTarget(shell, target string) string {
	switch shell {
	case "powershell":
		switch target {
		case "echo":
			return "Write-Output"
		case "ls":
			return "Get-ChildItem"
		case "cat":
			return "Get-Content"
		case "grep":
			return "Select-String"
		}
	case "cmd":
		switch target {
		case "ls":
			return "dir"
		case "version":
			return "ver"
		}
	}
	return target
}

func newCommand(p params, target string, allowGCloudLoggingRead bool) (*exec.Cmd, error) {
	if err := checkReadOnlyArgs(strings.ToLower(commandName(target)), p.Args, allowGCloudLoggingRead); err != nil {
		return nil, err
	}
	switch {
	case p.Shell == "cmd" && runtime.GOOS != "windows":
		return nil, errors.New("cmd requires a Windows host")
	case p.Shell == "powershell" && cmdletName.MatchString(target):
		return powerShell(target, p.Args)
	case p.Shell == "cmd" && cmdBuiltin(target):
		return nil, fmt.Errorf("cmd built-ins require shell evaluation and are not supported: %w", os.ErrPermission)
	}
	if !filepath.IsAbs(target) {
		binary, err := exec.LookPath(target)
		if err != nil {
			return nil, err
		}
		if !validExecutable(binary) {
			return nil, fmt.Errorf("PATH entry for %q must resolve to an absolute executable: %w", target, os.ErrPermission)
		}
		target = binary
	}
	cmd := exec.Command(target, p.Args...)
	cmd.Env = commandEnvironment()
	if strings.EqualFold(commandName(target), "kubectl") {
		if value, ok := os.LookupEnv("KUBECONFIG"); ok {
			cmd.Env = append(cmd.Env, "KUBECONFIG="+value)
		}
	}
	return cmd, nil
}

func checkReadOnlyArgs(command string, args []string, allowGCloudLoggingRead bool) error {
	switch command {
	case "find":
		for _, arg := range args {
			switch arg {
			case "-delete", "-exec", "-execdir", "-ok", "-okdir", "-fls", "-fprint", "-fprint0", "-fprintf":
				return fmt.Errorf("find action is outside the read-only allowlist: %w", os.ErrPermission)
			}
		}
	case "kubectl":
		if boundary := slices.Index(args, "--"); boundary >= 0 && boundary+1 < len(args) && shellExecutable(args[boundary+1]) {
			return fmt.Errorf("args[%d]: remote shell executables are not supported: %w", boundary+1, os.ErrPermission)
		}
	case "gcloud":
		if allowGCloudLoggingRead && len(args) >= 2 && args[0] == "logging" && args[1] == "read" {
			return nil
		}
		for _, prefix := range []string{
			"version", "info", "projects list", "projects describe",
			"compute instances list", "compute instances describe",
			"container clusters list", "container clusters describe",
		} {
			words := strings.Split(prefix, " ")
			if len(args) >= len(words) && slices.Equal(args[:len(words)], words) {
				return nil
			}
		}
		return fmt.Errorf("gcloud operation is outside the read-only allowlist: %w", os.ErrPermission)
	}
	return nil
}

// PowerShell reads the command name and argument array as JSON data. The
// -Command source is fixed, so argument text never enters its parser.
const powerShellScript = `
$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)
$request = ConvertFrom-Json $env:MCP_RELAY_COMMAND
Remove-Item Env:MCP_RELAY_COMMAND
$command = Get-Command -Name $request.command -CommandType Cmdlet
$arguments = @()
if ($null -ne $request.args) { $arguments = @($request.args) }
& $command @arguments
`

func powerShell(target string, args []string) (*exec.Cmd, error) {
	binary, err := powerShellPath()
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(struct {
		Command string   `json:"command"`
		Args    []string `json:"args"`
	}{target, args})
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(binary, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", powerShellScript)
	cmd.Env = append(commandEnvironment(), "MCP_RELAY_COMMAND="+string(payload))
	return cmd, nil
}

func powerShellPath() (string, error) {
	if runtime.GOOS == "windows" {
		system := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
		if validExecutable(system) {
			if info, err := os.Stat(system); err == nil && info.Mode().IsRegular() {
				return system, nil
			}
		}
	}
	binary, err := exec.LookPath("pwsh")
	if err != nil {
		return "", err
	}
	if !validExecutable(binary) {
		return "", fmt.Errorf("pwsh must resolve to an absolute executable: %w", os.ErrPermission)
	}
	return binary, nil
}

func commandEnvironment() []string {
	// A non-nil empty environment also keeps secrets out of child processes.
	env := []string{}
	for _, key := range []string{
		"PATH", "HOME", "LANG", "LC_ALL", "TMPDIR", "TEMP", "TMP",
		"SystemRoot", "SystemDrive", "WINDIR", "USERPROFILE", "PATHEXT", "LOCALAPPDATA",
	} {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	return env
}
