package relay

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHostMailboxIsUsedAsConfigured(t *testing.T) {
	workspace := t.TempDir()
	mailbox := filepath.Join(workspace, ".relay", "queue")
	cfg := QueueConfig{MboxVMPath: "/workspace/.relay/queue", MboxHostPath: mailbox}
	root, err := cfg.HostWorkspace()
	if err != nil || root != workspace {
		t.Fatalf("workspace = %q, %v", root, err)
	}
	shared, err := cfg.PrepareProjectQueue(root)
	if err != nil || shared.Host != mailbox || shared.VM != cfg.MboxVMPath {
		t.Fatalf("mailbox = %+v, %v", shared, err)
	}
	if info, err := os.Stat(mailbox); err != nil || !info.IsDir() {
		t.Fatalf("expected mailbox to be created: %v", err)
	}

	for _, unexpected := range []string{".relay/queue", workspace} {
		cfg.MboxHostPath = unexpected
		if _, err := cfg.HostWorkspace(); err == nil {
			t.Errorf("accepted an invalid host mailbox %q", unexpected)
		}
	}
}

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
