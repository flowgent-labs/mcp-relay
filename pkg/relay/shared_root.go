package relay

import (
	"errors"
	"io/fs"
	"os"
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

// ProjectQueue maps the configured VM mailbox to the corresponding directory
// in a host project or the checkout used when the VM mount is absent.
func (q QueueConfig) ProjectQueue(projectDir string) (SharedRoot, error) {
	if !filepath.IsAbs(projectDir) {
		return SharedRoot{}, errors.New("the mapped project directory must be absolute")
	}
	vmPath := strings.TrimRight(q.MboxVMPath, "/")
	relative, mapped := strings.CutPrefix(vmPath, VMProjectRoot+"/")
	if !mapped || relative == "." || !fs.ValidPath(relative) || strings.ContainsAny(relative, "\\:") {
		return SharedRoot{}, errors.New("queue.mbox_vm_path must be an absolute path below " + VMProjectRoot)
	}
	local, err := filepath.Localize(relative)
	if err != nil {
		return SharedRoot{}, err
	}
	return SharedRoot{
		Host:      filepath.Join(projectDir, local),
		VM:        vmPath,
		Artifacts: DefaultArtifacts,
	}, nil
}
