package command

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"mcp-relay/pkg/permission"
	"mcp-relay/pkg/relay"
)

const artifactOutput = "{\"timestamp\":\"first\"}\n{\"ts\":2}\n"

var fixtureProject = flag.String("project", "", "project passed to the command fixture")

func TestInlineCommandResults(t *testing.T) {
	r, shared := testRunner(t, 0)
	for _, test := range []struct {
		mode string
		code int
		out  string
		err  string
	}{
		{"inline", 0, "text with 'quotes' and $variables", "warning"},
		{"exit", 7, "before exit", "failure"},
		{"large", 0, strings.Repeat("x", inlineLimit), ""},
	} {
		result, rpcErr := r.Execute(context.Background(), commandParams(t, "helper", test.mode, nil))
		got, ok := result.(inlineResult)
		if rpcErr != nil || !ok || got.ExitCode != test.code || got.Stdout != test.out || got.Stderr != test.err {
			t.Fatalf("%s: got type %T and error %v", test.mode, result, rpcErr)
		}
		body := readArtifact(t, r, shared, got.Artifact)
		if !strings.Contains(body, test.out) || !strings.Contains(body, test.err) {
			t.Fatalf("%s: artifact is missing command output", test.mode)
		}
	}
}

func TestCommandFailures(t *testing.T) {
	r, root := testRunner(t, 0)
	for _, test := range []struct {
		command, reason string
	}{
		{"unknown", "permission_denied"},
		{missingExecutable(root), "spawn_failed"},
	} {
		result, err := r.Execute(context.Background(), commandParams(t, test.command, "inline", nil))
		expectCommandError(t, result, err, test.reason)
	}
}

func TestCommandKubeconfigEnvironment(t *testing.T) {
	r, _ := testRunner(t, 0)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	kubectl := filepath.Join(dir, "kubectl")
	if runtime.GOOS == "windows" {
		kubectl += ".exe"
	}
	if err := os.Link(exe, kubectl); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	setTestPermissions(t, r, "Bash(kubectl *)")
	r.cfg.AllowedFlags["kubectl"] = []string{"-test.run"}
	fallback := filepath.Join(dir, "server.conf")
	approved := dir + "/.kube/config.gke.myproject_automation"
	const configured = "$HOME/.kube/config.gke.myproject_automation"
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("KUBECONFIG", fallback)
	t.Setenv(commandEnvPrefix+"KUBECONFIG", approved)
	previous, wasSet := os.LookupEnv(commandEnvPrefix + "KUBE_LOG_LEVEL")
	if err := os.Unsetenv(commandEnvPrefix + "KUBE_LOG_LEVEL"); err != nil {
		t.Fatal(err)
	}
	if wasSet {
		t.Cleanup(func() { _ = os.Setenv(commandEnvPrefix+"KUBE_LOG_LEVEL", previous) })
	}
	t.Setenv("UNSUPPORTED_ENV", "fixture")
	for _, test := range []struct {
		name, command, want string
		env                 map[string]string
	}{
		{name: "server environment", command: "kubectl", want: fallback},
		{name: "approved override", command: "kubectl", want: approved, env: map[string]string{"KUBECONFIG": approved}},
		{name: "host home and log level", command: "kubectl", want: approved, env: map[string]string{"KUBECONFIG": configured, "KUBE_LOG_LEVEL": "1"}},
		{name: "log level and server kubeconfig", command: "kubectl", want: fallback, env: map[string]string{"KUBE_LOG_LEVEL": "1"}},
		{name: "braced host home", command: "kubectl", want: approved, env: map[string]string{"KUBECONFIG": "${HOME}/.kube/config.gke.myproject_automation"}},
		{name: "unknown path variable", command: "kubectl", env: map[string]string{"KUBECONFIG": "$OTHER_DIR/.kube/config.gke.myproject_automation"}},
		{name: "unapproved path", command: "kubectl", env: map[string]string{"KUBECONFIG": filepath.Join(dir, "other.conf")}},
		{name: "unapproved variable", command: "kubectl", env: map[string]string{"KUBECONFIG": approved, "UNSUPPORTED_ENV": "fixture"}},
		{name: "invalid environment value", command: "kubectl", env: map[string]string{"KUBE_LOG_LEVEL": "1\x00"}},
		{name: "another executable", command: "helper", want: approved, env: map[string]string{"KUBECONFIG": approved}},
	} {
		t.Run(test.name, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "invoked")
			req := commandParams(t, test.command, "kubeconfig", nil, marker)
			req = withCommandTestEnv(t, req, test.env)
			var logs bytes.Buffer
			r.logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			result, rpcErr := r.Execute(t.Context(), req)
			lines := bytes.Split(bytes.TrimSpace(logs.Bytes()), []byte("\n"))
			var last struct {
				Env map[string]string `json:"env"`
			}
			line := lines[len(lines)-1]
			if test.want != "" {
				line = lines[len(lines)-2]
			}
			if err := json.Unmarshal(line, &last); err != nil {
				t.Fatalf("decode command log: %v", err)
			}
			if test.want == "" {
				expectCommandError(t, result, rpcErr, "permission_denied")
				if len(last.Env) != 0 {
					t.Fatalf("rejected environment appeared in command log: %v", last.Env)
				}
				if _, err := os.Stat(marker); !os.IsNotExist(err) {
					t.Fatalf("rejected request started a process, stat error %v", err)
				}
				return
			}
			got, ok := result.(inlineResult)
			wantOutput := test.want + "\n" + test.env["KUBE_LOG_LEVEL"]
			if !ok || rpcErr != nil || got.ExitCode != 0 || got.Stdout != wantOutput {
				t.Fatalf("child environment = %q, exit code %d, error %v, want %q", got.Stdout, got.ExitCode, rpcErr, wantOutput)
			}
			wantEnv := maps.Clone(test.env)
			if _, ok := wantEnv["KUBECONFIG"]; ok {
				wantEnv["KUBECONFIG"] = test.want
			}
			if !maps.Equal(last.Env, wantEnv) {
				t.Fatalf("logged environment = %v, want %v", last.Env, wantEnv)
			}
		})
	}
}

func withCommandTestEnv(t *testing.T, request relay.Request, env map[string]string) relay.Request {
	t.Helper()
	var p params
	if err := json.Unmarshal(request.Params, &p); err != nil {
		t.Fatal(err)
	}
	p.Env = env
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	request.Params = raw
	return request
}

func TestCommandEnvironmentVariables(t *testing.T) {
	r, _ := testRunner(t, 0)
	const name = "RELAY_FIXTURE_LABEL"
	r.cfg.Permissions.PrefixEnvs = append(r.cfg.Permissions.PrefixEnvs, name)
	setTestPermissions(t, r)
	req := commandParams(t, "helper", "getenv", nil, name)
	t.Setenv(commandEnvPrefix+"LABEL", "two words")
	t.Setenv(commandEnvPrefix+name, "prefix-two words/two words/$literal")
	req = withCommandTestEnv(t, req, map[string]string{name: "prefix-$LABEL/${LABEL}/$$literal"})
	result, rpcErr := r.Execute(t.Context(), req)
	got, ok := result.(inlineResult)
	if !ok || rpcErr != nil || got.ExitCode != 0 || got.Stdout != "prefix-two words/two words/$literal" {
		t.Fatalf("unexpected child environment: %+v, error: %v", result, rpcErr)
	}
}

func TestCommandArgsStayLiteral(t *testing.T) {
	r, _ := testRunner(t, 0)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv(commandEnvPrefix+"LABEL", "two words")
	t.Setenv(commandEnvPrefix+"LITERAL", "$LABEL")
	t.Setenv("UNCONFIGURED", "server-only")

	want := []string{"$LABEL", "prefix-${LABEL}", "$HOME/data", "$$LABEL", "$LITERAL", "$UNCONFIGURED"}
	req := commandParams(t, "helper", "args", nil, want...)
	result, rpcErr := r.Execute(t.Context(), req)
	got, ok := result.(inlineResult)
	if !ok || rpcErr != nil || got.ExitCode != 0 {
		t.Fatalf("unexpected command result: %+v, error: %v", result, rpcErr)
	}
	var args []string
	if err := json.Unmarshal([]byte(got.Stdout), &args); err != nil || !slices.Equal(args, want) {
		t.Fatalf("child args = %q, want %q, error: %v", args, want, err)
	}
}

func TestCommandRejectsInvalidArgvBeforeExecution(t *testing.T) {
	runner, _ := testRunner(t, 0)
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"-evil"}, "flag is not allowlisted"},
		{[]string{"--project=-evil"}, "flag value must not start"},
		{[]string{"first\nsecond"}, "control characters"},
		{[]string{"zero\x00byte"}, "control characters"},
		{[]string{"--", "-evil"}, "must not start with '-' after '--'"},
		{[]string{strings.Repeat("界", 1366)}, "exceeds 4096 bytes"},
		{slices.Repeat([]string{strings.Repeat("x", 4096)}, 5), "total argument length exceeds 16384 bytes"},
	} {
		request := commandParams(t, "helper", "args", nil)
		var payload params
		if err := json.Unmarshal(request.Params, &payload); err != nil {
			t.Fatal(err)
		}
		payload.Args = test.args
		request.Params, _ = json.Marshal(payload)
		result, rpcErr := runner.Execute(t.Context(), request)
		if result != nil || rpcErr == nil || rpcErr.Code != -32602 || !strings.Contains(fmt.Sprint(rpcErr.Data), test.want) {
			t.Errorf("expected %q, got result %v, error %+v", test.want, result, rpcErr)
		}
	}
}

func TestCommandAcceptsStaticFlagAndLiteralFilter(t *testing.T) {
	runner, _ := testRunner(t, 0)
	request := commandParams(t, "helper", "project", nil, "severity>=ERROR")
	var payload params
	if err := json.Unmarshal(request.Params, &payload); err != nil {
		t.Fatal(err)
	}
	payload.Args = append([]string{"--project=my-proj"}, payload.Args...)
	request.Params, _ = json.Marshal(payload)
	result, rpcErr := runner.Execute(t.Context(), request)
	if got, ok := result.(inlineResult); !ok || rpcErr != nil || got.ExitCode != 0 || got.Stdout != "my-proj severity>=ERROR\n" {
		t.Fatalf("unexpected command result: %+v, error: %v", result, rpcErr)
	}
}

func TestCloudLoggingReadUsesExecutableAllowlist(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture uses a POSIX script")
	}
	target := filepath.Join(t.TempDir(), "gcloud")
	if err := os.WriteFile(target, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	runner, _ := testRunner(t, 0)
	t.Setenv("PATH", filepath.Dir(target)+string(os.PathListSeparator)+os.Getenv("PATH"))
	setTestPermissions(t, runner, "Bash(gcloud *)")
	args := []string{"logging", "read", "--project=my-proj", "--format=json", "--", `timestamp >= "2026-12-20T00:00:00Z" AND severity>=WARNING`}
	wire, err := json.Marshal(params{Shell: "bash", Command: "gcloud", Args: args})
	if err != nil {
		t.Fatal(err)
	}
	result, rpcErr := runner.Execute(t.Context(), relay.Request{ID: json.RawMessage(`"logging-read"`), Method: "vtools/cmd/exec", Params: wire})
	if got, ok := result.(inlineResult); !ok || rpcErr != nil || got.ExitCode != 0 || got.Stdout != strings.Join(args, "\n")+"\n" {
		t.Fatalf("expected fixture to receive unchanged argv, got %+v, error %v", result, rpcErr)
	}
}

func TestCommandIdentifierFlags(t *testing.T) {
	for _, test := range []struct {
		command string
		args    []string
		valid   bool
	}{
		{"kubectl", []string{"--namespace=platdev", "logs", "pod/api", "--container="}, true},
		{"kubectl", []string{"-n", "plat-dev", "get", "pods"}, true},
		{"kubectl", []string{"--namespace=namespace/path", "get", "pods"}, false},
		{"kubectl", []string{"-n", "--container=api", "get", "pods"}, false},
		{"gcloud", []string{"logging", "read", "--project=my-proj", "--", "severity>=ERROR"}, true},
		{"gcloud", []string{"logging", "read", "--project", "123456789012", "--", "severity>=ERROR"}, true},
		{"gcloud", []string{"alpha", "bq", "query", "--project=my-proj", "--location=europe-west2", "--format=json", "--quiet", "--no-use-legacy-sql", "--", "SELECT 1"}, true},
		{"gcloud", []string{"storage", "cat", "--range=0-65536", "--", "gs://my-bucket/manifest.json"}, true},
		{"gcloud", []string{"storage", "cp", "--quiet", "--verbosity=error", "--", "gs://my-bucket/job.jar", "-"}, true},
		{"gcloud", []string{"storage", "cp", "--", "gs://my-bucket/job.jar", "-x"}, false},
		{"gcloud", []string{"logging", "read", "--project=some/project"}, false},
	} {
		if err := validateArgs(test.args, relay.DefaultCommandPolicy(test.command)); (err == nil) != test.valid {
			t.Errorf("unexpected validation for %s %q: %v", test.command, test.args, err)
		}
	}
}

func TestCommandLogs(t *testing.T) {
	r, _ := testRunner(t, 0)
	var logs bytes.Buffer
	r.logger = slog.New(slog.NewJSONHandler(&logs, nil))
	request := commandParams(t, "helper", "exit", nil, `severity>=ERROR AND textPayload="ready"`, "")
	request.ID = json.RawMessage(`"logged-id"`)
	if _, rpcErr := r.Execute(context.Background(), request); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	decoder := json.NewDecoder(bytes.NewReader(logs.Bytes()))
	var first, last map[string]any
	var invocation struct {
		loggedInvocation
		StagingPath string `json:"artifact_temp_path"`
	}
	if err := decoder.Decode(&first); err != nil {
		t.Fatal(err)
	}
	if err := decoder.Decode(&invocation); err != nil {
		t.Fatal(err)
	}
	checkLoggedInvocation(t, request, invocation.loggedInvocation)
	if err := decoder.Decode(&last); err != nil {
		t.Fatal(err)
	}
	if first["msg"] != "command received" || first["request_id"] != "logged-id" ||
		invocation.Message != "command executing" || invocation.Level != "INFO" || invocation.RequestID != "logged-id" ||
		last["request_id"] != "logged-id" || last["level"] != "WARN" || last["reason"] != "nonzero_exit" ||
		last["exit_code"] != float64(7) || last["stderr_bytes"] != float64(len("failure")) {
		t.Fatalf("unexpected command log: %s", logs.Bytes())
	}
	if bytes.Contains(logs.Bytes(), []byte(`"stderr":`)) || bytes.Contains(logs.Bytes(), []byte(`"stdout":`)) ||
		bytes.Contains(logs.Bytes(), []byte("before exit")) {
		t.Fatal("INFO logs included process output")
	}
	hostPath, _ := last["artifact_path"].(string)
	if filepath.Dir(invocation.StagingPath) != r.artifacts.hostDir ||
		!strings.HasPrefix(filepath.Base(invocation.StagingPath), ".relay-output-") ||
		filepath.Dir(hostPath) != r.artifacts.hostDir ||
		last["artifact_vm_path"] != r.artifacts.vmDir+"/"+filepath.Base(hostPath) {
		t.Fatalf("unexpected artifact paths in command logs: %s", logs.Bytes())
	}
}

func TestDebugCommandLogsContainCapturedOutput(t *testing.T) {
	runner, _ := testRunner(t, 0)
	var log bytes.Buffer
	runner.logger = slog.New(slog.NewJSONHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	request := commandParams(t, "helper", "empty-json", map[string]any{"mode": "file"}, "a b", "")
	result, rpcErr := runner.Execute(t.Context(), request)
	if got, ok := result.(fileResult); !ok || rpcErr != nil || got.ExitCode != 0 {
		t.Fatalf("expected successful file response, got %+v, %v", result, rpcErr)
	}
	decoder := json.NewDecoder(&log)
	var output struct {
		loggedInvocation
		Stdout string `json:"stdout"`
		Stderr string `json:"stderr"`
	}
	var received, finished map[string]any
	var executing loggedInvocation
	for _, entry := range []any{&received, &executing, &output, &finished} {
		if err := decoder.Decode(entry); err != nil {
			t.Fatal(err)
		}
	}
	checkLoggedInvocation(t, request, output.loggedInvocation)
	if output.Level != "DEBUG" || output.Message != "command output" ||
		output.Stdout != "[]\n" || output.Stderr != "warning" ||
		finished["level"] != "INFO" || finished["msg"] != "command finished" {
		t.Fatalf("unexpected output and summary: %+v, %+v", output, finished)
	}
}

type loggedInvocation struct {
	Level      string   `json:"level"`
	Message    string   `json:"msg"`
	RequestID  string   `json:"request_id"`
	Command    string   `json:"command"`
	Executable string   `json:"executable"`
	Args       []string `json:"args"`
	Argv       []string `json:"argv"`
}

func checkLoggedInvocation(t *testing.T, request relay.Request, got loggedInvocation) {
	t.Helper()
	var p params
	if err := json.Unmarshal(request.Params, &p); err != nil {
		t.Fatal(err)
	}
	if got.Command != p.Command || got.Executable != p.Command || !slices.Equal(got.Args, p.Args) ||
		!slices.Equal(got.Argv, append([]string{p.Command}, p.Args...)) {
		t.Fatalf("incomplete invocation %+v, want executable %q and args %q", got, p.Command, p.Args)
	}
}

func TestDefaultCommandPermissions(t *testing.T) {
	runner, _ := testRunner(t, 0)
	runner.cfg.Permissions = (Config{}).WithDefaults().Permissions
	setTestPermissions(t, runner)
	for _, test := range []struct {
		params params
		allow  bool
	}{
		{params{Shell: "bash", Command: "kubectl", Args: []string{"logs", "pod/test"}}, true},
		{params{Shell: "bash", Command: "go", Args: []string{"test", "-race", "./..."}}, true},
		{params{Shell: "bash", Command: "cargo", Args: []string{"build", "--release"}}, true},
		{params{Shell: "bash", Command: "cargo", Args: []string{"install", "demo"}}, false},
		{params{Shell: "bash", Command: "cargo", Args: []string{"build-extra"}}, false},
		{params{Shell: "bash", Command: "sh", Args: []string{"-c", "echo"}}, false},
		{params{Shell: "powershell", Command: "kubectl", Args: []string{"get", "pods"}}, false},
	} {
		if _, err := runner.authorizeCommand(test.params); (err == nil) != test.allow {
			t.Errorf("authorizeCommand(%+v): %v", test.params, err)
		}
	}
}

func TestCommandReadDenyAppliesToExplicitFiles(t *testing.T) {
	runner, _ := testRunner(t, 0)
	setTestPermissions(t, runner, "Bash(cat *)", "PowerShell(Get-Content *)")
	for _, shell := range []string{"bash", "powershell"} {
		for _, input := range []struct {
			path string
			deny bool
		}{{".env", true}, {"secrets/nested/key", true}, {"input.txt", false}} {
			if _, err := runner.authorizeCommand(params{Shell: shell, Command: "cat", Args: []string{input.path}}); (err != nil) != input.deny {
				t.Errorf("%s cat %s: %v", shell, input.path, err)
			}
		}
	}
}

func TestWinDOSPermissions(t *testing.T) {
	runner, _ := testRunner(t, 0)
	setTestPermissions(t, runner, "WinDOS(ls *)", "WinDOS(version *)")
	for _, shell := range []string{"windos", "cmd"} {
		for command, want := range map[string]string{"ls": "dir", "version": "ver"} {
			got, err := runner.authorizeCommand(params{Shell: normalizeShell(shell), Command: command})
			if err != nil || got != want {
				t.Errorf("%s %s: target %q, error %v", shell, command, got, err)
			}
		}
	}
}

func TestFileOutput(t *testing.T) {
	r, root := testRunner(t, 0)
	for _, test := range []struct {
		name      string
		mode      string
		max       int64
		data      string
		stderr    string
		lineCount int64
		code      int
	}{
		{"complete", "jsonl", 0, artifactOutput, "", 2, 0},
		{"partial", "jsonl", int64(len(artifactOutput) - 4), artifactOutput[:len(artifactOutput)-4], "", 1, 0},
		{"nonzero", "exit", 0, "before exit", "failure", 1, 7},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := "artifacts/nested/" + test.name + ".jsonl"
			output := map[string]any{"mode": "file", "path": path, "max_bytes": test.max}
			value, rpcErr := r.Execute(context.Background(), commandParams(t, "helper", test.mode, output))
			result, ok := value.(fileResult)
			if rpcErr != nil || !ok || result.ExitCode != test.code || result.Stderr != test.stderr {
				t.Fatalf("file result: %+v, %+v", value, rpcErr)
			}
			stats := result.Artifact
			if !strings.HasSuffix(stats.HostPath, ".jsonl") || stats.LineCount != test.lineCount ||
				stats.SizeBytes != int64(len(test.data)+len(test.stderr)) || stats.Truncated != (test.max != 0) {
				t.Fatalf("metadata: %+v", stats)
			}
			if stats.Truncated && (stats.NextCursor == nil || *stats.NextCursor != test.max) {
				t.Fatalf("unexpected cursor: %+v", stats)
			}
			if !stats.Truncated && stats.NextCursor != nil {
				t.Fatalf("unexpected cursor for complete file: %+v", stats)
			}
			if test.mode == "jsonl" {
				last := "2"
				if stats.Truncated {
					last = `"first"`
				}
				if string(stats.FirstTimestamp) != `"first"` || string(stats.LastTimestamp) != last {
					t.Fatalf("timestamps: first=%s last=%s", stats.FirstTimestamp, stats.LastTimestamp)
				}
			}
			body := readArtifact(t, r, root, &stats)
			if body != test.data+test.stderr && body != test.stderr+test.data {
				t.Fatalf("combined artifact = %q", body)
			}
		})
	}
}

func readArtifact(t *testing.T, r *Runner, shared string, stats *metadata) string {
	t.Helper()
	if stats == nil {
		t.Fatal("command did not return an artifact")
	}
	name := filepath.Base(stats.HostPath)
	if r.artifacts.hostDir != filepath.Join(shared, "artifacts") ||
		filepath.Dir(stats.HostPath) != r.artifacts.hostDir || !strings.HasPrefix(name, "cmd-test_") ||
		stats.VMPath != "/vm/shared/artifacts/"+name {
		t.Fatalf("incorrect artifact paths: %+v", stats)
	}
	host, err := os.ReadFile(stats.HostPath)
	if err != nil {
		t.Fatal(err)
	}
	return string(host)
}

func TestFileOutputFailures(t *testing.T) {
	r, root := testRunner(t, 0)
	output := map[string]any{"mode": "file", "path": "failed.jsonl"}
	result, rpcErr := r.Execute(context.Background(), commandParams(t, missingExecutable(root), "jsonl", output))
	expectCommandError(t, result, rpcErr, "spawn_failed")
	entries, err := os.ReadDir(filepath.Join(root, "artifacts"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("artifacts left by failed command: %v, %v", entries, err)
	}
	output["path"] = "artifacts/../app.out"
	result, rpcErr = r.Execute(context.Background(), commandParams(t, "helper", "jsonl", output))
	if result != nil || rpcErr == nil || rpcErr.Code != -32602 {
		t.Fatalf("accepted path traversal: %+v, %+v", result, rpcErr)
	}
	output["path"] = "target.bad!"
	result, rpcErr = r.Execute(context.Background(), commandParams(t, "helper", "jsonl", output))
	if result != nil || rpcErr == nil || rpcErr.Code != -32602 {
		t.Fatalf("accepted invalid extension: %+v, %+v", result, rpcErr)
	}
}

func TestCommandStdinBase64(t *testing.T) {
	const stdin = "kind: FlinkDeployment\nmetadata:\n  name: job\n"
	runner, _ := testRunner(t, 0)
	request := commandParams(t, "helper", "stdin", nil)
	var payload params
	if err := json.Unmarshal(request.Params, &payload); err != nil {
		t.Fatal(err)
	}
	for _, encoded := range []string{
		base64.StdEncoding.EncodeToString([]byte(stdin)),
		"ZA==\n",
		"A===",
		base64.StdEncoding.EncodeToString(make([]byte, (64<<10)+1)),
	} {
		payload.StdinBase64 = encoded
		request.Params, _ = json.Marshal(payload)
		result, rpcErr := runner.Execute(t.Context(), request)
		if encoded == base64.StdEncoding.EncodeToString([]byte(stdin)) {
			if got, ok := result.(inlineResult); !ok || rpcErr != nil || got.Stdout != stdin {
				t.Fatalf("stdin result: %+v, %v", result, rpcErr)
			}
		} else if result != nil || rpcErr == nil || rpcErr.Code != -32602 {
			t.Fatalf("invalid stdin reached execution: %+v, %v", result, rpcErr)
		}
	}
}

func TestStdoutOnlyFileOutput(t *testing.T) {
	for _, test := range []struct {
		name, mode, reason string
		limit              int64
	}{
		{name: "byte exact", mode: "binary"},
		{name: "too large", mode: "binary", limit: 2, reason: "artifact_too_large"},
		{name: "failed", mode: "exit", reason: "execution_failed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			runner, root := testRunner(t, 0)
			request := commandParams(t, "helper", test.mode, map[string]any{
				"mode": "file", "stream": "stdout", "max_bytes": test.limit,
			})
			result, rpcErr := runner.Execute(t.Context(), request)
			if test.reason != "" {
				expectCommandError(t, result, rpcErr, test.reason)
				entries, err := os.ReadDir(filepath.Join(root, "artifacts"))
				if err != nil || len(entries) != 0 {
					t.Fatalf("failed command published an artifact: %v, %v", entries, err)
				}
				return
			}
			got, ok := result.(fileResult)
			if !ok || rpcErr != nil || got.Artifact.Stream != "stdout" || got.Stderr != "progress" {
				t.Fatalf("stdout-only result: %+v, %v", result, rpcErr)
			}
			if data := readArtifact(t, runner, root, &got.Artifact); data != "\x00\xff\n" {
				t.Fatalf("artifact contains unexpected bytes: %q", data)
			}
		})
	}
}

func TestCommandTimeoutKillsChild(t *testing.T) {
	r, root := testRunner(t, time.Second)
	started := filepath.Join(root, "started")
	finished := filepath.Join(root, "finished")
	p := commandParams(t, "helper", "descendant", nil, started, finished)
	result, rpcErr := r.Execute(context.Background(), p)
	expectCommandError(t, result, rpcErr, "timeout")
	failure, ok := rpcErr.Data.(commandFailure)
	if !ok || !strings.Contains(readArtifact(t, r, root, failure.Artifact), "child ready") {
		t.Fatalf("timeout did not retain partial output: %+v", rpcErr)
	}
	if _, err := os.Stat(started); err != nil {
		t.Fatalf("child did not start: %v", err)
	}
	time.Sleep(1300 * time.Millisecond)
	if _, err := os.Stat(finished); !os.IsNotExist(err) {
		t.Fatalf("child survived timeout: %v", err)
	}
}

func TestArtifactNameUsesHostOffset(t *testing.T) {
	at := time.Date(2026, time.January, 2, 3, 4, 5, 6*int(time.Millisecond), time.FixedZone("test", 5*3600+30*60))
	id := artifactRequestID(json.RawMessage(`"job/42"`))
	if got := artifactName(id, ".log", at, false); got != "job_42_20260102T030405006+05:30.log" {
		t.Errorf("POSIX filename = %q", got)
	}
	if got := artifactName(id, ".log", at, true); got != "job_42_20260102T030405006+0530.log" {
		t.Errorf("Windows filename = %q", got)
	}
}

func TestArtifactNameReservationKeepsExistingFile(t *testing.T) {
	r, _ := testRunner(t, 0)
	at := time.Now()
	first, err := r.artifacts.reserveName("same-id", ".log", at)
	if err != nil {
		t.Fatal(err)
	}
	second, err := r.artifacts.reserveName("same-id", ".log", at)
	if err != nil || second == first {
		t.Fatalf("first = %q, second = %q, err = %v", first, second, err)
	}
}

func TestArtifactStagingAndPublicationStayInMailbox(t *testing.T) {
	runner, mailbox := testRunner(t, 0)
	artifact, err := runner.artifacts.create(json.RawMessage(`"cmd-test"`), ".log", 128)
	if err != nil {
		t.Fatal(err)
	}
	defer artifact.discard()
	dir := filepath.Join(mailbox, "artifacts")
	staging := filepath.Join(dir, artifact.temp)
	if info, err := os.Stat(staging); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("staging output was not in the mailbox: %v", err)
	}
	staged, err := artifact.file.Stat()
	if err != nil {
		t.Fatalf("could not identify the open staging file: %v", err)
	}
	t.Logf("Staging file: %s", staging)
	if _, err := artifact.Write([]byte("mailbox output\n")); err != nil {
		t.Fatal(err)
	}
	stats, err := artifact.publish()
	if err != nil {
		t.Fatal(err)
	}
	if got := readArtifact(t, runner, mailbox, &stats); got != "mailbox output\n" {
		t.Fatalf("artifact contents = %q", got)
	}
	published, err := os.Stat(stats.HostPath)
	if err != nil || !os.SameFile(staged, published) {
		t.Fatalf("publication did not rename the original staging file: %v", err)
	}
	t.Logf("Published artifact: host=%s vm=%s", stats.HostPath, stats.VMPath)
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != filepath.Base(stats.HostPath) {
		t.Fatalf("expected only the published file in the mailbox: %v, %v", entries, err)
	}
	for _, workspace := range []string{runner.projectDir, filepath.Dir(runner.projectDir)} {
		entries, err := os.ReadDir(workspace)
		if err != nil || len(entries) != 1 || !entries[0].IsDir() {
			t.Fatalf("unexpected output in %s: %v, %v", workspace, entries, err)
		}
	}
}

func testRunner(t *testing.T, timeout time.Duration) (*Runner, string) {
	t.Helper()
	inbox := t.TempDir()
	project := filepath.Join(inbox, "demo")
	root := filepath.Join(project, ".cache")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	missing := missingExecutable(root)
	runner, err := NewRunner(relay.SharedRoot{Host: root, VM: "/vm/shared"}, project, Config{
		Timeout:     relay.Duration(timeout),
		Permissions: permission.Config{Allow: []string{testExecutableRule(exe), testExecutableRule(missing)}},
		AllowedFlags: map[string][]string{
			commandName(exe): {"-test.run", "--project"}, commandName(missing): {"-test.run"},
		},
	}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runner.Close() })
	return runner, root
}

func commandParams(t *testing.T, command, mode string, output any, extra ...string) relay.Request {
	t.Helper()
	if command == "helper" {
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		command = exe
	}
	p, err := json.Marshal(map[string]any{
		"shell": "bash", "command": command, "output": output,
		"args": append([]string{"-test.run=^TestCommandHelper$", "--", mode}, extra...),
	})
	if err != nil {
		t.Fatal(err)
	}
	return relay.Request{ID: json.RawMessage(`"cmd-test"`), Method: "vtools/cmd/exec", Params: p}
}

func expectCommandError(t *testing.T, result any, rpcErr *relay.RPCError, reason string) {
	t.Helper()
	encoded, err := json.Marshal(rpcErr)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Code int            `json:"code"`
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(encoded, &wire); err != nil {
		t.Fatal(err)
	}
	if result != nil || wire.Code != -32000 || wire.Data["reason"] != reason ||
		wire.Data["exit_code"] == nil || wire.Data["stdout"] == nil || wire.Data["stderr"] == nil {
		t.Fatalf("expected %s error with process details, got %v, %s", reason, result, encoded)
	}
}

func testExecutableRule(executable string) string {
	return "Bash('" + executable + "' *)"
}

func missingExecutable(root string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(root, "missing.exe")
	}
	return filepath.Join(root, "missing")
}

func setTestPermissions(t *testing.T, runner *Runner, allow ...string) {
	t.Helper()
	runner.cfg.Permissions.Allow = append(runner.cfg.Permissions.Allow, allow...)
	policy, err := permission.Compile(runner.cfg.Permissions)
	if err != nil {
		t.Fatal(err)
	}
	runner.permissions = policy
}

func TestCommandHelper(t *testing.T) {
	for i, arg := range os.Args {
		if arg != "--" {
			continue
		}
		args := os.Args[i+1:]
		switch args[0] {
		case "inline":
			fmt.Print("text with 'quotes' and $variables")
			fmt.Fprint(os.Stderr, "warning")
		case "exit":
			fmt.Print("before exit")
			fmt.Fprint(os.Stderr, "failure")
			os.Exit(7)
		case "large":
			fmt.Print(strings.Repeat("x", inlineLimit+100))
		case "jsonl":
			fmt.Print(artifactOutput)
		case "binary":
			fmt.Print("\x00\xff\n")
			fmt.Fprint(os.Stderr, "progress")
		case "empty-json":
			fmt.Println("[]")
			fmt.Fprint(os.Stderr, "warning")
		case "args":
			if err := json.NewEncoder(os.Stdout).Encode(args[1:]); err != nil {
				os.Exit(2)
			}
		case "stdin":
			if _, err := io.Copy(os.Stdout, os.Stdin); err != nil {
				os.Exit(2)
			}
		case "project":
			fmt.Println(*fixtureProject, args[1])
		case "getenv":
			fmt.Print(os.Getenv(args[1]))
		case "kubeconfig":
			if err := os.WriteFile(args[1], nil, 0600); err != nil {
				os.Exit(2)
			}
			fmt.Printf("%s\n%s", os.Getenv("KUBECONFIG"), os.Getenv("KUBE_LOG_LEVEL"))
		case "descendant":
			child := exec.Command(os.Args[0], "-test.run=^TestCommandHelper$", "--", "child", args[1], args[2])
			child.Stdout, child.Stderr = os.Stdout, os.Stderr
			if err := child.Run(); err != nil {
				os.Exit(2)
			}
		case "child":
			fmt.Fprint(os.Stderr, "child ready")
			if err := os.WriteFile(args[1], nil, 0600); err != nil {
				os.Exit(2)
			}
			time.Sleep(2 * time.Second)
			if err := os.WriteFile(args[2], nil, 0600); err != nil {
				os.Exit(2)
			}
		default:
			os.Exit(2)
		}
		os.Exit(0)
	}
}
