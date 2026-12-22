package relay

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const VMProjectRoot = "/workspace"

// ProjectQueue maps the configured VM mailbox to its directory in a project.
func (q QueueConfig) ProjectQueue(projectDir string) (SharedRoot, error) {
	if !filepath.IsAbs(projectDir) {
		return SharedRoot{}, errors.New("the mapped project directory must be absolute")
	}
	local, vmPath, err := q.vmMailbox()
	if err != nil {
		return SharedRoot{}, err
	}
	return SharedRoot{
		Host:      filepath.Join(projectDir, local),
		VM:        vmPath,
		Artifacts: DefaultArtifacts,
	}, nil
}

func (q QueueConfig) vmMailbox() (local, vmPath string, err error) {
	vmPath = strings.TrimRight(q.MboxVMPath, "/")
	relative, mapped := strings.CutPrefix(vmPath, VMProjectRoot+"/")
	if !mapped || relative == "." || !fs.ValidPath(relative) || strings.ContainsAny(relative, "\\:") {
		return "", "", errors.New("queue.mbox_vm_path must be an absolute path below " + VMProjectRoot)
	}
	local, err = filepath.Localize(relative)
	if err != nil {
		return "", "", fmt.Errorf("queue.mbox_vm_path: %w", err)
	}
	return local, vmPath, nil
}

// HostWorkspace finds the host directory mounted as /workspace.
func (q QueueConfig) HostWorkspace() (string, error) {
	if !filepath.IsAbs(q.MboxHostPath) {
		return "", errors.New("queue.mbox_host_path must be absolute")
	}
	local, _, err := q.vmMailbox()
	if err != nil {
		return "", err
	}
	mailbox := filepath.Clean(q.MboxHostPath)
	workspace := mailbox
	for range strings.Count(local, string(filepath.Separator)) + 1 {
		workspace = filepath.Dir(workspace)
	}
	if relative, err := filepath.Rel(mailbox, filepath.Join(workspace, local)); err != nil || relative != "." {
		return "", fmt.Errorf("queue.mbox_host_path must end in %q to match queue.mbox_vm_path", local)
	}
	return workspace, nil
}

// PrepareProjectQueue creates the mailbox inside an existing workspace.
func (q QueueConfig) PrepareProjectQueue(projectDir string) (SharedRoot, error) {
	shared, err := q.ProjectQueue(projectDir)
	if err != nil {
		return SharedRoot{}, err
	}
	root, err := os.OpenRoot(projectDir)
	if err != nil {
		return SharedRoot{}, err
	}
	defer root.Close()
	local, err := filepath.Rel(projectDir, shared.Host)
	if err != nil {
		return SharedRoot{}, err
	}
	var directory string
	for _, component := range strings.Split(local, string(filepath.Separator)) {
		directory = filepath.Join(directory, component)
		if err := root.Mkdir(directory, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
			return SharedRoot{}, err
		}
		info, err := root.Lstat(directory)
		if err != nil {
			return SharedRoot{}, err
		}
		if !info.IsDir() {
			return SharedRoot{}, fmt.Errorf("mailbox path %s must be a real directory", filepath.Join(projectDir, directory))
		}
	}
	return shared, nil
}
