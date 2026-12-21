package command

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func cloudSDKFixture(t *testing.T) (launcher, script, python string) {
	t.Helper()
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(parent, "Google Cloud SDK")
	launcher = filepath.Join(root, "bin", "gcloud.cmd")
	script = filepath.Join(root, "lib", "gcloud.py")
	python = filepath.Join(root, "platform", "bundledpython", "python.exe")
	for _, file := range []string{launcher, script, python} {
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return launcher, script, python
}

func TestWindowsCloudSDKBuildsLiteralCommand(t *testing.T) {
	launcher, script, python := cloudSDKFixture(t)
	t.Setenv("CLOUDSDK_PYTHON", "")
	t.Setenv("CLOUDSDK_CONFIG", filepath.Join(t.TempDir(), "custom configuration"))
	args := []string{"logging", "read", `severity>=ERROR AND textPayload="ready"`}
	cmd, err := windowsCloudSDKCommand(launcher, args)
	if err != nil {
		t.Fatal(err)
	}
	if want := append([]string{python, "-S", script}, args...); !slices.Equal(cmd.Args, want) {
		t.Fatalf("argv = %q, want %q", cmd.Args, want)
	}
	if !slices.Contains(cmd.Environ(), "CLOUDSDK_CONFIG="+os.Getenv("CLOUDSDK_CONFIG")) {
		t.Fatal("host Cloud SDK config was not forwarded")
	}
	t.Setenv("CLOUDSDK_PYTHON", "relative-python.exe")
	if _, err := windowsCloudSDKCommand(launcher, args); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("relative Python: %v", err)
	}
	override := filepath.Join(t.TempDir(), "external", "python.exe")
	if err := os.Mkdir(filepath.Dir(override), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(override, nil, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLOUDSDK_PYTHON", override)
	cmd, err = windowsCloudSDKCommand(launcher, args)
	if err != nil || cmd.Path != override {
		t.Fatalf("absolute Python override was not selected: %v, %v", cmd, err)
	}
	if _, err := windowsCloudSDKCommand("gcloud.cmd", args); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("relative launcher: %v", err)
	}
	if err := os.Remove(script); err != nil {
		t.Fatal(err)
	}
	if _, err := windowsCloudSDKCommand(launcher, args); !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "gcloud.py") {
		t.Fatalf("missing SDK entry point: %v", err)
	}
}

func TestWindowsCloudSDKLaunchFromPATH(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("requires native Windows PATH lookup and process launch")
	}
	launcher, script, python := cloudSDKFixture(t)
	fixture := filepath.Join(t.TempDir(), "argv.go")
	if err := os.WriteFile(fixture, []byte(`package main
import ("encoding/json"; "os")
func main() { _ = json.NewEncoder(os.Stdout).Encode(os.Args[1:]) }
`), 0600); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("go", "build", "-o", python, fixture).CombinedOutput(); err != nil {
		t.Fatalf("build argv fixture: %v\n%s", err, output)
	}
	t.Setenv("PATH", filepath.Dir(launcher)+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CLOUDSDK_PYTHON", "")
	args := []string{"logging", "read", "--limit=12", `severity>=ERROR AND textPayload="100% & ready"`}
	cmd, err := newCommand(params{Shell: "bash", Command: "gcloud", Args: args}, "gcloud", nil)
	if err != nil {
		t.Fatal(err)
	}
	output, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	if err := json.Unmarshal(output, &got); err != nil {
		t.Fatal(err)
	}
	if want := append([]string{"-S", script}, args...); !slices.Equal(got, want) {
		t.Fatalf("child argv = %q, want %q", got, want)
	}
}
