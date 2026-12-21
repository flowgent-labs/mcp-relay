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
		return nil, errors.New("Git Bash bash.exe was not found in the server's PATH")
	}
	// Pass a script filename and argv to Bash without a command string.
	return exec.Command(bash, append([]string{"--noprofile", "--norc", "--", filepath.ToSlash(script)}, args...)...), nil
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
