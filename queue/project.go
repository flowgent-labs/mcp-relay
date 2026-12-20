package queue

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// OpenProject falls back to the mounted repository's origin when no key is set.
func OpenProject(ctx context.Context, projectDir, queueDir, configuredKey string) (Logs, error) {
	for _, name := range []string{Requests, Responses, ReqOffset, RespOffset} {
		info, err := os.Lstat(filepath.Join(queueDir, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return Logs{}, err
		}
		if !info.Mode().IsRegular() {
			return Logs{}, fmt.Errorf("project queue entry %s must be a regular file", name)
		}
	}
	key := keyOverride(configuredKey)
	if key == "" {
		origin, err := projectOrigin(ctx, projectDir)
		if err != nil {
			return Logs{}, err
		}
		key = origin
	}
	return open(queueDir, key)
}

func projectOrigin(ctx context.Context, projectDir string) (string, error) {
	if _, err := os.Stat(filepath.Join(projectDir, ".git")); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "config", "--local", "--get", "remote.origin.url")
	cmd.Dir = projectDir
	cmd.Env = []string{}
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(entry), "GIT_") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	out, err := cmd.Output()
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return "", ctx.Err()
	case errors.As(err, &exit) && exit.ExitCode() == 1 && len(exit.Stderr) == 0:
		return "", nil
	case err != nil:
		return "", fmt.Errorf("read project Git origin: %w", err)
	default:
		return strings.TrimRight(string(out), "\r\n"), nil
	}
}
