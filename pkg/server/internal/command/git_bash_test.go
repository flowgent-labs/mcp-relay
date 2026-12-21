package command

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeLauncherFixture(t *testing.T, filename, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filename), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsBashFindsShellLaunchers(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "Tool bin")
	other := t.TempDir()
	for name, contents := range map[string]string{
		"paired-tool":       "#!/bin/sh\nprintf '%s\\n' \"$@\"\n",
		"paired-tool.cmd":   "@exit /b 40\r\n",
		"shell-tool.sh":     "#!/usr/bin/env -S bash -e\n",
		"plain.sh":          "printf 'plain script\\n'\n",
		"batch-only.bat":    "@exit /b 40\r\n",
		"other-language":    "#!/usr/bin/env python3\n",
		"other-language.sh": "#!/bin/python\n",
		"extensionless":     "ordinary data\n",
	} {
		writeLauncherFixture(t, filepath.Join(bin, name), contents)
	}
	for _, test := range []struct {
		target, resolved, want string
	}{
		{"paired-tool", filepath.Join(bin, "paired-tool.cmd"), filepath.Join(bin, "paired-tool")},
		{"shell-tool", "", filepath.Join(bin, "shell-tool.sh")},
		{"plain.sh", "", filepath.Join(bin, "plain.sh")},
		{"paired-tool.cmd", filepath.Join(bin, "paired-tool.cmd"), ""},
		{"batch-only", filepath.Join(bin, "batch-only.bat"), ""},
		{"other-language", "", ""},
		{"extensionless", "", ""},
		{"paired-tool", filepath.Join(other, "paired-tool.cmd"), ""},
		{filepath.Join(bin, "shell-tool.sh"), "", filepath.Join(bin, "shell-tool.sh")},
	} {
		got := findBashLauncher(test.target, test.resolved, []string{".", bin})
		if got != test.want {
			t.Errorf("findBashLauncher(%q, %q) = %q, want %q", test.target, test.resolved, got, test.want)
		}
	}
}

func TestWindowsBashFindsMSYSBinary(t *testing.T) {
	host := t.TempDir()
	system := filepath.Join(host, "System32")
	git := filepath.Join(host, "Custom Git installation")
	bash := filepath.Join(git, "usr", "bin", "bash.exe")
	writeLauncherFixture(t, filepath.Join(system, "bash.exe"), "")
	writeLauncherFixture(t, filepath.Join(git, "bin", "bash.exe"), "")
	writeLauncherFixture(t, bash, "")
	writeLauncherFixture(t, filepath.Join(filepath.Dir(bash), "msys-2.0.dll"), "")
	writeLauncherFixture(t, filepath.Join(filepath.Dir(bash), "cygpath.exe"), "")
	if got := findGitBash([]string{".", system, filepath.Join(git, "cmd")}); got != bash {
		t.Errorf("found Bash %q, want %q", got, bash)
	}
	if got := findGitBash([]string{system, filepath.Join(git, "bin")}); got != bash {
		t.Errorf("discovery via the Git Bash wrapper found %q, want %q", got, bash)
	}
}

func TestWindowsBashLaunchesScriptsWithLiteralArguments(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("requires native Windows PATH lookup and Git Bash")
	}
	bash := findGitBash(filepath.SplitList(os.Getenv("PATH")))
	if bash == "" {
		bash = findGitBash(registeredGitBashDirectories())
	}
	if bash == "" {
		t.Fatal("Git for Windows must be installed for this integration test")
	}
	bin := filepath.Join(t.TempDir(), "Tool bin")
	nativeSource := filepath.Join(t.TempDir(), "native.go")
	writeLauncherFixture(t, nativeSource, `package main
import ("fmt"; "os")
func main() {
    content, err := os.ReadFile(os.Args[1])
    if err != nil { fmt.Fprintln(os.Stderr, err); os.Exit(2) }
    fmt.Print(string(content))
    for _, arg := range os.Args[2:] { fmt.Println(arg) }
}
`)
	nativeFixture := filepath.Join(bin, "native-fixture.exe")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("go", "build", "-o", nativeFixture, nativeSource).CombinedOutput(); err != nil {
		t.Fatalf("build native fixture: %v\n%s", err, output)
	}
	gitCmd := filepath.Join(filepath.Dir(filepath.Dir(filepath.Dir(bash))), "cmd")
	t.Setenv("PATH", strings.Join([]string{bin, gitCmd}, string(os.PathListSeparator)))
	t.Setenv("MSYS2_ARG_CONV_EXCL", "")
	// A native Windows terminal may only put Git's cmd directory on PATH.
	writeLauncherFixture(t, filepath.Join(bin, "launcher data.txt"), "loaded file\n")
	writeLauncherFixture(t, filepath.Join(bin, "paired-tool"), `#!/bin/sh
case "$0" in
    /*) launcher="$0" ;;
    *) launcher="$PWD/$0" ;;
esac
dir=$(dirname -- "$launcher") || exit 41
exec native-fixture.exe "$dir/launcher data.txt" "$@"
`)
	writeLauncherFixture(t, filepath.Join(bin, "paired-tool.cmd"), "@exit /b 40\r\n")
	writeLauncherFixture(t, filepath.Join(bin, "shell-tool.sh"), "#!/usr/bin/env bash\nprintf '%s\\n' \"$@\"\n")
	writeLauncherFixture(t, filepath.Join(bin, "batch-only.cmd"), "@exit /b 40\r\n")
	args := []string{"read", "--limit=12", `severity>=ERROR AND textPayload="100% & ready"`, "a b", ""}
	for _, name := range []string{"paired-tool", "shell-tool"} {
		cmd, err := newCommand(params{Shell: "bash", Command: name, Args: args}, name, nil)
		if err != nil {
			t.Fatal(err)
		}
		output, err := cmd.CombinedOutput()
		want := strings.Join(args, "\n") + "\n"
		if name == "paired-tool" {
			want = "loaded file\n" + want
		}
		if err != nil || string(output) != want {
			t.Errorf("%s output = %q, error = %v, want %q", name, output, err, want)
		}
	}
	if _, err := newCommand(params{Shell: "bash", Command: "batch-only"}, "batch-only", nil); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("batch-only launcher was not rejected: %v", err)
	}
	t.Run("registered Git without Git on PATH", func(t *testing.T) {
		if findGitBash(registeredGitBashDirectories()) == "" {
			t.Skip("Git for Windows is a portable installation")
		}
		t.Setenv("PATH", bin)
		cmd, err := newCommand(params{Shell: "bash", Command: "shell-tool", Args: args}, "shell-tool", nil)
		if err != nil {
			t.Fatal(err)
		}
		if output, err := cmd.CombinedOutput(); err != nil || string(output) != strings.Join(args, "\n")+"\n" {
			t.Fatalf("registered Git launcher returned %q, error %v", output, err)
		}
	})
}
