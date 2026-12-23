package transport

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	workspaceKeyDir  = ".git/objects/k"
	workspaceKeyName = "relay.queue-key"
	maxKeyFileBytes  = 4096
)

func configuredWorkspaceKey(configured string) string {
	if configured != "" {
		return configured
	}
	return os.Getenv(KeyEnv)
}

// EnsureMailboxKey resolves the host key, generating it only on first use.
// An existing workspace key is copied into the mailbox during an upgrade.
func EnsureMailboxKey(mailbox, previousWorkspace, configured string) (string, error) {
	if key := configuredWorkspaceKey(configured); key != "" {
		return key, nil
	}
	dir, err := openWorkspaceKeyDir(mailbox, true)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	key, err := readWorkspaceKey(dir)
	if !errors.Is(err, os.ErrNotExist) {
		return key, err
	}
	key, err = readPreviousKey(previousWorkspace)
	if err != nil {
		return "", err
	}
	if key == "" {
		data := make([]byte, 32)
		rand.Read(data)
		key = hex.EncodeToString(data)
	}

	// Publish a complete key without replacing one created by another host process.
	temp := ".relay.queue-key." + rand.Text()
	file, err := dir.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	defer dir.Remove(temp)
	if _, err = file.WriteString(key + "\n"); err == nil {
		err = file.Sync()
	}
	if err := errors.Join(err, file.Close()); err != nil {
		return "", err
	}
	if err := dir.Link(temp, workspaceKeyName); err != nil {
		if errors.Is(err, os.ErrExist) {
			return readWorkspaceKey(dir)
		}
		return "", fmt.Errorf("publish workspace queue key: %w", err)
	}
	return key, nil
}

// WaitForMailboxKey reads the host-created key from the mounted mailbox.
func WaitForMailboxKey(ctx context.Context, mailbox, configured string, interval time.Duration) (string, error) {
	if key := configuredWorkspaceKey(configured); key != "" {
		return key, nil
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		dir, err := openWorkspaceKeyDir(mailbox, false)
		if err == nil {
			key, readErr := readWorkspaceKey(dir)
			dir.Close()
			if readErr == nil {
				return key, nil
			}
			err = readErr
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("waiting for the host to create %s: %w",
				filepath.Join(mailbox, workspaceKeyDir, workspaceKeyName), ctx.Err())
		case <-ticker.C:
		}
	}
}

func readPreviousKey(workspace string) (string, error) {
	if workspace == "" {
		return "", nil
	}
	// A Git worktree may use a .git pointer file, which held no old Relay key.
	info, err := os.Lstat(filepath.Join(workspace, ".git"))
	if errors.Is(err, os.ErrNotExist) || err == nil && !info.IsDir() {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	dir, err := openWorkspaceKeyDir(workspace, false)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer dir.Close()
	key, err := readWorkspaceKey(dir)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return key, err
}

func openWorkspaceKeyDir(workspace string, create bool) (*os.Root, error) {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	for _, name := range []string{".git", ".git/objects", workspaceKeyDir} {
		if create {
			if err := root.Mkdir(name, 0700); err != nil && !errors.Is(err, os.ErrExist) {
				return nil, err
			}
		}
		info, err := root.Lstat(name)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("workspace queue key directory %s must be a real directory", filepath.Join(workspace, name))
		}
	}
	return root.OpenRoot(workspaceKeyDir)
}

func readWorkspaceKey(dir *os.Root) (string, error) {
	info, err := dir.Lstat(workspaceKeyName)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("relay.queue-key must be a regular file")
	}
	file, err := dir.Open(workspaceKeyName)
	if err != nil {
		return "", err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxKeyFileBytes+1))
	if err != nil {
		return "", err
	}
	key := strings.TrimRight(string(data), "\r\n")
	if len(data) > maxKeyFileBytes || key == "" || strings.ContainsAny(key, "\r\n\x00") {
		return "", errors.New("relay.queue-key must contain one non-empty key line")
	}
	return key, nil
}
