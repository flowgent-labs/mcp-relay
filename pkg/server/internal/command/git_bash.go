package command

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Use the selected MSYS installation to normalize the launcher's filename
// before setting its $0. A drive-letter path can be parsed as a path list
// when the launcher passes a sibling file to a native Windows program.
const gitBashLauncher = `
script=$("$1" -au -- "$2") || exit
shift 2
exec "$BASH" --noprofile --norc -- "$script" "$@"
`

func windowsBashCommand(target, resolved string, args []string) (*exec.Cmd, error) {
	path := filepath.SplitList(os.Getenv("PATH"))
	script := findBashLauncher(target, resolved, path)
	if script == "" {
		if resolved == "" {
			return nil, exec.ErrNotFound
		}
		return nil, fmt.Errorf("command %q has no Bash launcher for %q: %w", target, resolved, os.ErrPermission)
	}
	bash := findGitBash(path)
	if bash == "" {
		bash = findGitBash(registeredGitBashDirectories())
	}
	if bash == "" {
		return nil, errors.New("Git Bash and cygpath were not found in PATH or in a registered Git for Windows installation")
	}
	bin := filepath.Dir(bash)
	cygpath := filepath.ToSlash(filepath.Join(bin, "cygpath.exe"))
	// Only the fixed launcher is parsed as shell source.
	cmd := exec.Command(bash, append([]string{"--noprofile", "--norc", "-c", gitBashLauncher, "mcp-relay", cygpath, script}, args...)...)
	cmd.Env = append(commandEnvironment(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if os.Getenv("HOME") == "" {
		if home, err := os.UserHomeDir(); err == nil {
			cmd.Env = append(cmd.Env, "HOME="+home)
		}
	}
	return cmd, nil
}

func findBashLauncher(target, resolved string, path []string) string {
	if !bashScriptExtension(target) {
		return ""
	}
	if filepath.IsAbs(target) {
		if isBashLauncher(target) {
			return target
		}
		return ""
	}
	if filepath.IsAbs(resolved) {
		// Resolve the shell alternative in the selected installation.
		path = []string{filepath.Dir(resolved)}
	}
	for _, dir := range path {
		if !filepath.IsAbs(dir) {
			continue
		}
		candidate := filepath.Join(dir, target)
		if isBashLauncher(candidate) {
			return candidate
		}
		if filepath.Ext(candidate) == "" && isBashLauncher(candidate+".sh") {
			return candidate + ".sh"
		}
	}
	return ""
}

func bashScriptExtension(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case "", ".sh", ".bash":
		return true
	default:
		return false
	}
}

func isBashLauncher(path string) bool {
	if !regularFile(path) {
		return false
	}
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	line, err := bufio.NewReaderSize(file, 512).ReadSlice('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false
	}
	shebang, hasShebang := strings.CutPrefix(string(line), "#!")
	if !hasShebang {
		// Extensionless files must identify their interpreter.
		return filepath.Ext(path) != "" && bashScriptExtension(path)
	}
	words := strings.Fields(shebang)
	if len(words) == 0 {
		return false
	}
	interpreter := filepath.Base(words[0])
	if interpreter == "env" {
		words = words[1:]
		if len(words) > 0 && words[0] == "-S" {
			words = words[1:]
		}
		if len(words) == 0 {
			return false
		}
		interpreter = filepath.Base(words[0])
	}
	return interpreter == "sh" || interpreter == "bash"
}

func findGitBash(path []string) string {
	for _, dir := range path {
		if !filepath.IsAbs(dir) {
			continue
		}
		for _, bin := range []string{dir, filepath.Join(filepath.Dir(dir), "usr", "bin")} {
			bash := filepath.Join(bin, "bash.exe")
			// Distinguish the MSYS Bash binary from the Windows WSL launcher.
			if regularFile(bash) && regularFile(filepath.Join(bin, "msys-2.0.dll")) &&
				regularFile(filepath.Join(bin, "cygpath.exe")) {
				return bash
			}
		}
	}
	return ""
}

func regularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
