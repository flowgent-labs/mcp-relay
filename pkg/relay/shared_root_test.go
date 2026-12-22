package relay

import (
	"path/filepath"
	"testing"
)

func TestProjectQueuePaths(t *testing.T) {
	parent := t.TempDir()
	for _, test := range []struct {
		project, vm, wantHost, wantVM string
	}{
		{parent, "/workspace/.cache", filepath.Join(parent, ".cache"), "/workspace/.cache"},
		{filepath.Join(parent, "alpha"), "/workspace/.cache/", filepath.Join(parent, "alpha", ".cache"), "/workspace/.cache"},
		{filepath.Join(parent, "beta"), "/workspace/.relay/queue", filepath.Join(parent, "beta", ".relay", "queue"), "/workspace/.relay/queue"},
	} {
		shared, err := (QueueConfig{MboxVMPath: test.vm}).ProjectQueue(test.project)
		if err != nil || shared.Host != test.wantHost || shared.VM != test.wantVM {
			t.Fatalf("project paths = %+v, %v", shared, err)
		}
	}
}

func TestProjectQueueRejectsUnmappedPaths(t *testing.T) {
	for _, dir := range []string{".cache", "../queue", "/tmp/.cache", "/workspace", "/workspace-other/.cache", "/workspace/../queue", `C:\cache`} {
		if _, err := (QueueConfig{MboxVMPath: dir}).ProjectQueue(t.TempDir()); err == nil {
			t.Errorf("accepted VM mailbox path %q", dir)
		}
	}
	if _, err := (QueueConfig{MboxVMPath: "/workspace/.cache"}).ProjectQueue("relative-project"); err == nil {
		t.Error("accepted a relative project directory")
	}
}
