package queue

import (
	"context"
	"os/exec"
	"testing"
)

func TestProjectQueueWithoutGitOrKeyUsesPlaintext(t *testing.T) {
	t.Setenv(KeyEnv, "")
	logs, err := OpenProject(t.Context(), t.TempDir(), t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	if logs.Encrypted() {
		t.Fatal("expected plaintext without a configured key or Git origin")
	}
}

func TestProjectQueueUsesGitOrigin(t *testing.T) {
	t.Setenv(KeyEnv, "")
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is unavailable")
	}
	repo, shared := t.TempDir(), t.TempDir()
	const origin = "https://example.invalid/team/project.git"
	for _, args := range [][]string{{"init", "-q"}, {"config", "--local", "remote.origin.url", origin}} {
		cmd := exec.Command(git, args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("prepare Git repository: %v (%s)", err, out)
		}
	}
	logs, err := OpenProject(context.Background(), repo, shared, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := logs.Requests.AppendLine([]byte("{}")); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(shared, origin); err != nil {
		t.Fatalf("project queue cannot be read with its origin: %v", err)
	}
	if _, err := Open(shared, "https://example.invalid/team/other.git"); err == nil {
		t.Fatal("another project's origin decrypted the queue")
	}
}
