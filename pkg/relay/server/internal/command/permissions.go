package command

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"mcp-relay/pkg/permission"
)

var permissionTools = map[string]string{"bash": "Bash", "powershell": "PowerShell", "cmd": "WinDOS"}

func (r *Runner) authorizeCommand(p params) (string, error) {
	absoluteBashScript := runtime.GOOS == "windows" && p.Shell == "bash" && filepath.IsAbs(p.Command) &&
		bashScriptExtension(p.Command)
	if !executableName.MatchString(p.Command) && !validExecutable(p.Command) && !absoluteBashScript ||
		shellExecutable(p.Command) {
		return "", fmt.Errorf("command is not an approved executable: %w", os.ErrPermission)
	}
	target := shellTarget(p.Shell, p.Command)
	input := permission.Input{Tool: permissionTools[p.Shell], Argv: append([]string{p.Command}, p.Args...)}
	decision := r.permissions.Check(input)
	if target != p.Command {
		input.Argv[0] = target
		decision = max(decision, r.permissions.Check(input))
	}
	if filepath.IsAbs(target) {
		input.Argv[0] = commandName(target)
		if refusal := r.permissions.Check(input); refusal >= permission.Ask {
			decision = refusal
		}
	}
	switch decision {
	case permission.Deny:
		return "", fmt.Errorf("command denied by permissions: %w", os.ErrPermission)
	case permission.Ask:
		return "", fmt.Errorf("command requires approval: %w", os.ErrPermission)
	case permission.Unmatched:
		return "", fmt.Errorf("command is not allowlisted: %w", os.ErrPermission)
	}
	if err := r.checkReadOperands(target, p.Args); err != nil {
		return "", err
	}
	return target, nil
}

// File rules cover direct operands of recognized readers and listers.
func (r *Runner) checkReadOperands(target string, args []string) error {
	switch strings.ToLower(commandName(target)) {
	case "cat", "head", "tail", "ls", "get-content", "get-childitem":
	default:
		return nil
	}
	home, _ := os.UserHomeDir()
	input := permission.Input{Tool: "Read", Directory: r.projectDir, Home: home}
	options := true
	for _, arg := range args {
		if options && arg == "--" {
			options = false
			continue
		}
		if arg == "-" || options && strings.HasPrefix(arg, "-") {
			continue
		}
		input.Path = arg
		if r.permissions.Check(input) >= permission.Ask {
			return fmt.Errorf("file operand refused by permissions: %w", os.ErrPermission)
		}
	}
	return nil
}
