// Package command runs host-approved commands and publishes their output.
package command

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"mcp-relay/pkg/permission"
	"mcp-relay/pkg/relay"
)

const inlineLimit = 1 << 20

type Config = relay.CommandConfig

type Runner struct {
	cfg         Config
	projectDir  string
	permissions *permission.Policy
	artifacts   artifactStore
	logger      *slog.Logger
}

type params struct {
	Shell       string            `json:"shell"`
	Command     string            `json:"command"`
	Args        []string          `json:"args"`
	StdinBase64 string            `json:"stdin_base64"`
	Env         map[string]string `json:"env"`
	Output      struct {
		Mode     string `json:"mode"`
		Stream   string `json:"stream"`
		Path     string `json:"path"`
		MaxBytes int64  `json:"max_bytes"`
	} `json:"output"`
}

type inlineResult struct {
	ExitCode int       `json:"exit_code"`
	Stdout   string    `json:"stdout"`
	Stderr   string    `json:"stderr"`
	Artifact *metadata `json:"artifact,omitempty"`
}

type fileResult struct {
	ExitCode int      `json:"exit_code"`
	Stderr   string   `json:"stderr"`
	Artifact metadata `json:"artifact"`
}

func NewRunner(shared relay.SharedRoot, projectDir string, cfg Config, logger *slog.Logger) (*Runner, error) {
	cfg = cfg.WithDefaults()
	if cfg.FileMaxBytes < 0 {
		return nil, errors.New("server.command.file_max_bytes must be positive")
	}
	permissions, err := permission.Compile(cfg.Permissions)
	if err != nil {
		return nil, fmt.Errorf("server.command.permissions: %w", err)
	}
	artifacts, err := newArtifactStore(shared)
	if err != nil {
		return nil, err
	}
	return &Runner{cfg: cfg, projectDir: projectDir, permissions: permissions, artifacts: artifacts, logger: logger}, nil
}

func (r *Runner) Close() error { return r.artifacts.close() }

func (r *Runner) Execute(ctx context.Context, request relay.Request) (value any, rpcErr *relay.RPCError) {
	var p params
	parseErr := json.Unmarshal(request.Params, &p)
	if p.Output.Mode == "" {
		p.Output.Mode = "inline"
	}
	var stdout, stderr bytes.Buffer
	out := &limitedWriter{dst: &stdout, remaining: inlineLimit}
	errOut := &limitedWriter{dst: &stderr, remaining: inlineLimit}
	entry := executionLog{
		logger: r.logger.With("request_id", request.ID, "shell", p.Shell,
			"command", p.Command, "output_mode", p.Output.Mode),
		started: time.Now(), exitCode: -1, stdout: out, stderr: errOut,
	}
	entry.logger.Info("command received")
	defer func(logCtx context.Context) { entry.finish(logCtx, rpcErr, &stdout, &stderr) }(ctx)

	p.Shell = normalizeShell(p.Shell)
	if parseErr != nil || p.Command == "" || !validShell(p.Shell) {
		return nil, invalidParams("shell and command are required")
	}
	if p.Output.Mode != "inline" && p.Output.Mode != "file" {
		return nil, invalidParams("output.mode must be inline or file")
	}
	if p.Output.Stream != "" && (p.Output.Stream != "stdout" || p.Output.Mode != "file") {
		return nil, invalidParams("output.stream must be stdout and requires file mode")
	}
	if p.Output.MaxBytes < 0 || p.Output.MaxBytes > r.cfg.FileMaxBytes {
		return nil, invalidParams("output.max_bytes exceeds the configured limit or is negative")
	}
	if err := validateArgv(p.Args); err != nil {
		return nil, invalidParams(err.Error())
	}
	stdin, err := decodeStdin(p.StdinBase64)
	if err != nil {
		return nil, invalidParams(err.Error())
	}

	target, err := r.authorizeCommand(p)
	if err != nil {
		return nil, commandError(err.Error(), "permission_denied", inlineResult{ExitCode: -1})
	}
	name := strings.ToLower(commandName(target))
	if r.cfg.AllowExecutables != nil && !slices.ContainsFunc(r.cfg.AllowExecutables, func(allowed string) bool {
		return strings.EqualFold(allowed, name)
	}) {
		return nil, commandError("executable is outside the backend allowlist", "permission_denied", inlineResult{ExitCode: -1})
	}
	policy := relay.DefaultCommandPolicy(name)
	if flags, configured := r.cfg.AllowedFlags[name]; configured {
		policy.Flags = flags
		if flags == nil {
			policy.Flags = []string{}
		}
	}
	if err := validateArgs(p.Args, policy); err != nil {
		return nil, invalidParams(err.Error())
	}
	if err := validateCommandSafety(p.Args, policy); err != nil {
		return nil, commandError(err.Error(), "permission_denied", inlineResult{ExitCode: -1})
	}
	env, err := requestEnvironment(p.Env, r.permissions)
	if err != nil {
		return nil, commandError(err.Error(), "permission_denied", inlineResult{ExitCode: -1})
	}
	cmd, err := newCommand(p, target, policy.HostEnv)
	if err != nil {
		return nil, commandError(err.Error(), reasonForStart(err), inlineResult{ExitCode: -1})
	}
	for key, value := range env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	cmd.Dir = r.projectDir
	if len(stdin) != 0 {
		cmd.Stdin = bytes.NewReader(stdin)
	}

	extension, valid := artifactExtension(p.Output.Path)
	if !valid {
		return nil, invalidParams("output.path must be relative and use an alphanumeric extension")
	}
	limit := p.Output.MaxBytes
	if limit == 0 {
		limit = r.cfg.FileMaxBytes
	}
	artifact, err := r.artifacts.create(request.ID, extension, limit)
	if err != nil {
		return nil, artifactError(err, inlineResult{ExitCode: -1})
	}
	defer artifact.discard()
	cmd.Stdout = io.MultiWriter(out, artifact)
	cmd.Stderr = errOut
	if p.Output.Stream == "" {
		cmd.Stderr = io.MultiWriter(errOut, artifact)
	}

	if len(env) != 0 {
		entry.env = env
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(r.cfg.Timeout))
	defer cancel()
	entry.logInvocation(ctx, cmd, p.Args, filepath.Join(r.artifacts.hostDir, artifact.temp))
	started, err := runProcess(ctx, cmd)
	entry.processStarted = started
	result := inlineResult{ExitCode: -1, Stdout: stdout.String(), Stderr: stderr.String()}
	if cmd.ProcessState != nil {
		result.ExitCode = cmd.ProcessState.ExitCode()
	}
	entry.exitCode = result.ExitCode
	if started && p.Output.Stream == "stdout" {
		switch {
		case artifact.output.err != nil:
			return nil, artifactError(artifact.output.err, result)
		case err != nil:
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return nil, commandError("command timed out", "timeout", result)
			}
			if errors.Is(ctx.Err(), context.Canceled) {
				return nil, commandError("command canceled", "canceled", result)
			}
			return nil, commandError("command failed; no artifact was published", "execution_failed", result)
		case artifact.output.truncated:
			return nil, commandError("command output exceeded max_bytes", "artifact_too_large", result)
		}
	}
	if started {
		if artifact.output.err != nil {
			return nil, artifactError(artifact.output.err, result)
		}
		stats, publishErr := artifact.publish()
		if publishErr != nil {
			return nil, artifactError(publishErr, result)
		}
		stats.Stream = p.Output.Stream
		result.Artifact = &stats
		entry.artifact = &stats
	}
	var exitErr *exec.ExitError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return nil, commandError("command timed out", "timeout", result)
	case errors.Is(err, context.Canceled):
		return nil, commandError("command canceled", "canceled", result)
	case !started:
		return nil, commandError(err.Error(), reasonForStart(err), result)
	case err != nil && !errors.As(err, &exitErr):
		return nil, commandError(err.Error(), "execution_failed", result)
	case p.Output.Mode == "inline":
		return result, nil
	}
	return fileResult{ExitCode: result.ExitCode, Stderr: result.Stderr, Artifact: *result.Artifact}, nil
}

func invalidParams(message string) *relay.RPCError {
	return &relay.RPCError{Code: -32602, Message: "invalid params", Data: message}
}

func decodeStdin(encoded string) ([]byte, error) {
	const maxBytes = 64 << 10
	if len(encoded) > (maxBytes+2)/3*4 || strings.ContainsAny(encoded, "\r\n") {
		return nil, errors.New("stdin_base64 must be single-line Base64 encoding no more than 64 KiB of data")
	}
	data, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || len(data) > maxBytes {
		return nil, errors.New("stdin_base64 is invalid or its decoded data exceeds 64 KiB")
	}
	return data, nil
}

type commandFailure struct {
	inlineResult
	Reason string `json:"reason"`
}

func commandError(message, reason string, result inlineResult) *relay.RPCError {
	data := commandFailure{result, reason}
	return &relay.RPCError{Code: -32000, Message: message, Data: data}
}

func reasonForStart(err error) string {
	if errors.Is(err, os.ErrPermission) {
		return "permission_denied"
	}
	return "spawn_failed"
}

func artifactError(err error, result inlineResult) *relay.RPCError {
	reason := "artifact_io"
	if errors.Is(err, os.ErrPermission) {
		reason = "permission_denied"
	}
	return commandError(fmt.Sprintf("artifact: %v", err), reason, result)
}

// limitedWriter drains the command's stream while retaining only a bounded prefix.
type limitedWriter struct {
	dst       io.Writer
	remaining int64
	total     int64
	truncated bool
	err       error
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	size := len(p)
	w.total += int64(size)
	if int64(size) > w.remaining {
		w.truncated = true
		p = p[:int(w.remaining)]
	}
	if len(p) != 0 {
		n, err := w.dst.Write(p)
		w.remaining -= int64(n)
		if err == nil && n != len(p) {
			err = io.ErrShortWrite
		}
		if err != nil {
			w.err = err
			return n, err
		}
	}
	return size, nil
}
