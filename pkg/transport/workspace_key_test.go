package transport

import (
	"context"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWorkspaceKeyOverrideSkipsFile(t *testing.T) {
	for _, test := range []struct {
		name, config, env, want string
	}{
		{"config", "configured", "", "configured"},
		{"environment", "", "environment", "environment"},
		{"config takes precedence", "configured", "environment", "configured"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv(KeyEnv, test.env)
			root := t.TempDir()
			host, err := EnsureMailboxKey(root, "", test.config)
			if err != nil || host != test.want {
				t.Fatalf("host did not use the override: %v", err)
			}
			proxy, err := WaitForMailboxKey(t.Context(), root, test.config, time.Millisecond)
			if err != nil || proxy != host {
				t.Fatalf("proxy did not use the same override: %v", err)
			}
			if _, err := os.Lstat(filepath.Join(root, ".git")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("override accessed the default key directory: %v", err)
			}
		})
	}
}

func TestWorkspaceKeyConcurrentCreationAndReuse(t *testing.T) {
	t.Setenv(KeyEnv, "")
	root := t.TempDir()
	type outcome struct {
		key string
		err error
	}
	const hostCount = 4
	results := make(chan outcome, hostCount)
	for range hostCount {
		go func() {
			key, err := EnsureMailboxKey(root, "", "")
			results <- outcome{key, err}
		}()
	}
	var first string
	for range hostCount {
		result := <-results
		if result.err != nil {
			t.Fatal(result.err)
		}
		if first == "" {
			first = result.key
		}
		if result.key != first {
			t.Fatal("host processes selected different keys")
		}
	}
	if decoded, err := hex.DecodeString(first); err != nil || len(decoded) != 32 {
		t.Fatal("expected a 32-byte generated key")
	}
	data, err := os.ReadFile(filepath.Join(root, workspaceKeyDir, workspaceKeyName))
	if err != nil || string(data) != first+"\n" {
		t.Fatalf("expected the generated key file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".git", "HEAD")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("key generation changed the directory into a Git repository: %v", err)
	}
	if key, err := EnsureMailboxKey(root, "", ""); err != nil || key != first {
		t.Fatalf("host restart did not reuse the stored key: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if key, err := WaitForMailboxKey(ctx, root, "", time.Millisecond); err != nil || key != first {
		t.Fatalf("proxy did not load the host key: %v", err)
	}
}

func TestWorkspaceKeyProxyWaitsForHost(t *testing.T) {
	t.Setenv(KeyEnv, "")
	root := t.TempDir()
	missing, cancel := context.WithTimeout(t.Context(), 15*time.Millisecond)
	defer cancel()
	if _, err := WaitForMailboxKey(missing, root, "", time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected a missing key to time out: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".git")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("proxy created a key directory: %v", err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	server := make(chan error, 1)
	go func() {
		time.Sleep(25 * time.Millisecond)
		_, err := EnsureMailboxKey(root, "", "")
		server <- err
	}()
	key, err := WaitForMailboxKey(ctx, root, "", 5*time.Millisecond)
	if serverErr := <-server; serverErr != nil {
		t.Fatal(serverErr)
	}
	if err != nil || key == "" {
		t.Fatalf("proxy did not continue after host key publication: %v", err)
	}
}

func TestWorkspaceKeyRejectsInvalidExistingFile(t *testing.T) {
	t.Setenv(KeyEnv, "")
	root := t.TempDir()
	dir := filepath.Join(root, workspaceKeyDir)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	filename := filepath.Join(dir, workspaceKeyName)
	for _, data := range []string{"", "two\nlines\n"} {
		if err := os.WriteFile(filename, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := EnsureMailboxKey(root, "", ""); err == nil {
			t.Fatal("host accepted an invalid key file")
		}
		if _, err := WaitForMailboxKey(t.Context(), root, "", time.Millisecond); err == nil {
			t.Fatal("proxy accepted an invalid key file")
		}
		if read, err := os.ReadFile(filename); err != nil || string(read) != data {
			t.Fatalf("host replaced the invalid key file: %v", err)
		}
	}
}

func TestWorkspaceKeyMovesIntoMailboxWithoutChangingValue(t *testing.T) {
	t.Setenv(KeyEnv, "")
	workspace := t.TempDir()
	previous, err := EnsureMailboxKey(workspace, "", "")
	if err != nil {
		t.Fatal(err)
	}
	mailbox := filepath.Join(workspace, ".cache")
	if err := os.Mkdir(mailbox, 0700); err != nil {
		t.Fatal(err)
	}
	key, err := EnsureMailboxKey(mailbox, workspace, "")
	if err != nil || key != previous {
		t.Fatalf("host did not reuse the previous workspace key: %v", err)
	}
	key, err = WaitForMailboxKey(t.Context(), mailbox, "", time.Millisecond)
	if err != nil || key != previous {
		t.Fatalf("proxy did not read the mailbox copy of the key: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(workspace, workspaceKeyDir, workspaceKeyName)); err != nil || string(data) != previous+"\n" {
		t.Fatalf("previous workspace key changed: %v", err)
	}
}
