package command

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// windowsCloudSDKCommand uses the same Python entry point as the SDK's batch
// launcher, with a fixed script path and literal arguments.
func windowsCloudSDKCommand(launcher string, args []string) (*exec.Cmd, error) {
	if !filepath.IsAbs(launcher) || !strings.EqualFold(filepath.Base(launcher), "gcloud.cmd") {
		return nil, fmt.Errorf("gcloud resolved to unsupported launcher %q: %w", launcher, os.ErrPermission)
	}
	resolved, err := filepath.EvalSymlinks(launcher)
	if err != nil {
		return nil, fmt.Errorf("resolve gcloud launcher: %w", err)
	}
	bin := filepath.Dir(resolved)
	if !strings.EqualFold(filepath.Base(resolved), "gcloud.cmd") || !strings.EqualFold(filepath.Base(bin), "bin") {
		return nil, fmt.Errorf("gcloud launcher %q must be in the Cloud SDK bin directory: %w", resolved, os.ErrPermission)
	}
	root := filepath.Dir(bin)
	script := filepath.Join(root, "lib", "gcloud.py")
	python := os.Getenv("CLOUDSDK_PYTHON")
	if python == "" {
		python = filepath.Join(root, "platform", "bundledpython", "python.exe")
	}
	if !filepath.IsAbs(python) || !strings.EqualFold(filepath.Ext(python), ".exe") {
		return nil, fmt.Errorf("CLOUDSDK_PYTHON must be an absolute path to python.exe: %w", os.ErrPermission)
	}
	for _, file := range []string{script, python} {
		info, err := os.Stat(file)
		if err != nil {
			return nil, fmt.Errorf("Cloud SDK file %q: %w", file, err)
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("Cloud SDK file %q must be a regular file: %w", file, os.ErrPermission)
		}
	}

	cmd := exec.Command(python, append([]string{"-S", script}, args...)...)
	cmd.Env = append(commandEnvironment(),
		"PATH="+filepath.Join(bin, "sdk")+string(os.PathListSeparator)+os.Getenv("PATH"),
		"CLOUDSDK_ROOT_DIR="+root,
	)
	for _, name := range []string{"APPDATA", "CLOUDSDK_CONFIG", "CLOUDSDK_ACTIVE_CONFIG_NAME"} {
		if value, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+value)
		}
	}
	return cmd, nil
}
