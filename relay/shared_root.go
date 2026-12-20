package relay

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const VMProjectRoot = "/workspace"

// ProjectDirectoryOnVM also permits starting from a local project checkout
// when the VM mount is absent.
func ProjectDirectoryOnVM() (string, error) {
	err := CheckDirectory(VMProjectRoot)
	if errors.Is(err, os.ErrNotExist) {
		return os.Getwd()
	}
	return VMProjectRoot, err
}

// ProjectQueue maps a host project or VM checkout to its own shared directory.
func (q QueueConfig) ProjectQueue(projectDir string) (SharedRoot, error) {
	relative := strings.TrimRight(q.OutboxDirOnVM, "/")
	if relative == "." || !fs.ValidPath(relative) || strings.ContainsAny(relative, "\\:") {
		return SharedRoot{}, errors.New("queue.outbox_dir_on_vm must be relative to the project root")
	}
	local, err := filepath.Localize(relative)
	if err != nil {
		return SharedRoot{}, err
	}
	return SharedRoot{
		Host:      filepath.Join(projectDir, local),
		VM:        path.Join(VMProjectRoot, relative),
		Artifacts: DefaultArtifacts,
	}, nil
}
