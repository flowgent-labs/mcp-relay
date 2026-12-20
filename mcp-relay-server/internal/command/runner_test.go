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
	r, _ := testRunner(t, 0)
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
		want := inlineResult{ExitCode: test.code, Stdout: test.out, Stderr: test.err}
		if got, ok := result.(inlineResult); rpcErr != nil || !ok || got != want {
			t.Errorf("%s: got type %T and error %v", test.mode, result, rpcErr)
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
		{"complete", "jsonl", 0, artifactOutput, "jsonl warning", 2, 0},
		{"partial", "jsonl", int64(len(artifactOutput) - 4), artifactOutput[:len(artifactOutput)-4], "jsonl warning", 1, 0},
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
			host := filepath.Join(root, filepath.FromSlash(path))
			if stats.HostPath != host || stats.VMPath != "/vm/shared/"+path || stats.LineCount != test.lineCount ||
				stats.SizeBytes != int64(len(test.data)) || stats.Truncated != (test.max != 0) {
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
			contents, err := os.ReadFile(host)
			if err != nil || string(contents) != test.data {
				t.Fatalf("artifact = %q, %v", contents, err)
			}
		})
	}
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
	if err := os.Mkdir(filepath.Join(root, "artifacts", "target"), 0700); err != nil {
		t.Fatal(err)
	}
	output["path"] = "target"
	result, rpcErr = r.Execute(context.Background(), commandParams(t, "helper", "jsonl", output))
	if result != nil || rpcErr == nil || rpcErr.Code != -32000 {
		t.Fatalf("overwrote directory with artifact: %+v, %+v", result, rpcErr)
	}
}

func TestCommandTimeoutKillsChild(t *testing.T) {
	r, root := testRunner(t, time.Second)
	started := filepath.Join(root, "started")
	finished := filepath.Join(root, "finished")
	p := commandParams(t, "helper", "descendant", nil, started, finished)
	result, rpcErr := r.Execute(context.Background(), p)
	expectCommandError(t, result, rpcErr, "timeout")
	if _, err := os.Stat(started); err != nil {
		t.Fatalf("child did not start: %v", err)
	}
	time.Sleep(1300 * time.Millisecond)
	if _, err := os.Stat(finished); !os.IsNotExist(err) {
		t.Fatalf("child survived timeout: %v", err)
	}
}

func TestMapVMPath(t *testing.T) {
	for _, test := range []struct{ host, artifact, want string }{
		{`C:\workspace\proj\.bridge`, `c:\workspace\proj\.bridge\artifacts\req-001.jsonl`, "/mnt/share/artifacts/req-001.jsonl"},
		{`\\host\volume\.bridge`, `\\host\volume\.bridge\artifacts\req-001.jsonl`, "/mnt/share/artifacts/req-001.jsonl"},
		{"/tmp/.bridge", "/tmp/.bridge/artifacts/nested/result.txt", "/mnt/share/artifacts/nested/result.txt"},
		{"/tmp/.bridge", "/tmp/.bridge-old/artifacts/result.txt", ""},
		{"/tmp/.bridge", "/tmp/.bridge/../outside/result.txt", ""},
	} {
		got, err := mapVMPath(test.host, "/mnt/share", test.artifact)
		if got != test.want || (err == nil) != (test.want != "") {
			t.Errorf("mapVMPath(%q, %q) = %q, %v", test.host, test.artifact, got, err)
		}
	}
}

func testRunner(t *testing.T, timeout time.Duration) (*Runner, string) {
	t.Helper()
	root := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(root, "missing")
	if runtime.GOOS == "windows" {
		missing += ".exe"
	}
	runner, err := NewRunner(relay.SharedRoot{Host: root, VM: "/vm/shared"}, root, Config{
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
	return relay.Request{Method: "vtools/cmd/exec", Params: p}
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
			fmt.Fprint(os.Stderr, "jsonl warning")
		case "descendant":
			child := exec.Command(os.Args[0], "-test.run=^TestCommandHelper$", "--", "child", args[1], args[2])
			child.Stdout, child.Stderr = os.Stdout, os.Stderr
			if err := child.Run(); err != nil {
				os.Exit(2)
			}
		case "child":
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
