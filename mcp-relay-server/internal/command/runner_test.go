package command

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"mcp-relay/relay"
)

const artifactOutput = "{\"timestamp\":\"first\"}\n{\"ts\":2}\n"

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
	r, _ := testRunner(t, 0)
	for _, test := range []struct {
		command, reason string
	}{
		{"unknown", "permission_denied"},
		{"missing", "spawn_failed"},
	} {
		result, err := r.Execute(context.Background(), commandParams(t, test.command, "inline", nil))
		expectCommandError(t, result, err, test.reason)
	}
}

func TestCommandLogs(t *testing.T) {
	r, _ := testRunner(t, 0)
	var logs bytes.Buffer
	r.logger = slog.New(slog.NewJSONHandler(&logs, nil))
	request := commandParams(t, "helper", "exit", nil, "argument-not-in-log")
	request.ID = json.RawMessage(`"logged-id"`)
	if _, rpcErr := r.Execute(context.Background(), request); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	decoder := json.NewDecoder(bytes.NewReader(logs.Bytes()))
	var first, last map[string]any
	if err := decoder.Decode(&first); err != nil {
		t.Fatal(err)
	}
	if err := decoder.Decode(&last); err != nil {
		t.Fatal(err)
	}
	if first["msg"] != "command received" || first["request_id"] != "logged-id" ||
		last["request_id"] != "logged-id" || last["level"] != "WARN" || last["reason"] != "nonzero_exit" ||
		last["exit_code"] != float64(7) || last["stderr_bytes"] != float64(len("failure")) {
		t.Fatalf("unexpected command log: %s", logs.Bytes())
	}
	if _, present := last["stderr"]; present ||
		bytes.Contains(logs.Bytes(), []byte("argument-not-in-log")) || bytes.Contains(logs.Bytes(), []byte("before exit")) {
		t.Fatal("command log included arguments or output content")
	}
}

func TestWinDOSUsesCommandPromptAllowlist(t *testing.T) {
	allowed, err := commandTargets(Config{Allowlist: map[string][]string{"windos": {"ls", "version"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, shell := range []string{"windos", "cmd"} {
		targets := allowed[normalizeShell(shell)]
		if targets["ls"] != "dir" || targets["version"] != "ver" {
			t.Errorf("unexpected targets for %s: %v", shell, targets)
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
	if filepath.Dir(stats.HostPath) != r.artifacts.inbox.Name() || !strings.HasPrefix(name, "cmd-test_") ||
		stats.VMPath != "/vm/shared/artifacts/"+name {
		t.Fatalf("incorrect artifact paths: %+v", stats)
	}
	host, err := os.ReadFile(stats.HostPath)
	if err != nil {
		t.Fatal(err)
	}
	vm, err := os.ReadFile(filepath.Join(shared, "artifacts", name))
	if err != nil || !bytes.Equal(vm, host) {
		t.Fatalf("VM copy does not match: %v", err)
	}
	return string(host)
}

func TestFileOutputFailures(t *testing.T) {
	r, root := testRunner(t, 0)
	output := map[string]any{"mode": "file", "path": "failed.jsonl"}
	result, rpcErr := r.Execute(context.Background(), commandParams(t, "missing", "jsonl", output))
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
	missing := filepath.Join(root, "missing")
	if runtime.GOOS == "windows" {
		missing += ".exe"
	}
	runner, err := NewRunner(relay.SharedRoot{Host: root, VM: "/vm/shared"}, inbox, project, Config{
		Timeout:   relay.Duration(timeout),
		Allowlist: map[string][]string{"bash": {exe, missing}},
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
		command = commandName(exe)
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
