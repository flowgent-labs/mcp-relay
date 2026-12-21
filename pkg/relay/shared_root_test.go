package relay

import (
	"path/filepath"
	"testing"
)

func TestProjectQueuePaths(t *testing.T) {
	parent := t.TempDir()
	for _, name := range []string{"alpha", "beta"} {
		project := filepath.Join(parent, name)
		shared, err := (QueueConfig{OutboxDirOnVM: ".cache/"}).ProjectQueue(project)
		if err != nil || shared.Host != filepath.Join(project, ".cache") ||
			shared.VM != "/workspace/.cache" {
			t.Fatalf("project paths = %+v, %v", shared, err)
		}
	}
}

func TestProjectQueueRejectsNonlocalPaths(t *testing.T) {
	for _, dir := range []string{".", "../queue", "/workspace/.cache", `C:\cache`} {
		if _, err := (QueueConfig{OutboxDirOnVM: dir}).ProjectQueue(t.TempDir()); err == nil {
			t.Errorf("accepted outbox path %q", dir)
		}
	}
}
