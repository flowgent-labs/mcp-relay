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
script=$(/usr/bin/cygpath -au -- "$1") || exit
shift
exec /usr/bin/bash --noprofile --norc -- "$script" "$@"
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
	bash := findGitBash(gitBashDirectories())
	if bash == "" {
		return nil, errors.New("Git Bash bash.exe was not found in PATH or the standard Git for Windows install locations")
	}
	// Only the fixed launcher is parsed as shell source.
	cmd := exec.Command(bash, append([]string{"--noprofile", "--norc", "-c", gitBashLauncher, "mcp-relay", script}, args...)...)
	cmd.Env = append(commandEnvironment(), "PATH="+filepath.Dir(bash)+string(os.PathListSeparator)+os.Getenv("PATH"))
	if os.Getenv("HOME") == "" {
		if home, err := os.UserHomeDir(); err == nil {
			cmd.Env = append(cmd.Env, "HOME="+home)
		}
	}
	return cmd, nil
}

func gitBashDirectories() []string {
	dirs := filepath.SplitList(os.Getenv("PATH"))
	for _, name := range []string{"ProgramW6432", "ProgramFiles", "ProgramFiles(x86)"} {
		if root := os.Getenv(name); filepath.IsAbs(root) {
			dirs = append(dirs, filepath.Join(root, "Git", "usr", "bin"))
		}
	}
	if root := os.Getenv("LOCALAPPDATA"); filepath.IsAbs(root) {
		dirs = append(dirs, filepath.Join(root, "Programs", "Git", "usr", "bin"))
	}
	return dirs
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
			if regularFile(bash) && regularFile(filepath.Join(bin, "msys-2.0.dll")) {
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
