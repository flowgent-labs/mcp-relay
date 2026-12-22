package command

import (
	"bytes"
	"context"
	"log/slog"
	"os/exec"
	"time"

	"mcp-relay/pkg/relay"
)

type executionLog struct {
	logger         *slog.Logger
	invocation     *slog.Logger
	started        time.Time
	exitCode       int
	stdout, stderr *limitedWriter
	artifact       *metadata
	env            map[string]string
	processStarted bool
}

func (e *executionLog) logInvocation(ctx context.Context, cmd *exec.Cmd, args []string, stagingPath string) {
	if args == nil {
		args = []string{}
	}
	e.invocation = e.logger.With("args", args, "executable", cmd.Path, "argv", cmd.Args, "working_dir", cmd.Dir)
	e.invocation.InfoContext(ctx, "command executing", "artifact_temp_path", stagingPath)
}

func (e executionLog) finish(ctx context.Context, failure *relay.RPCError, stdout, stderr *bytes.Buffer) {
	if e.processStarted && e.invocation.Enabled(ctx, slog.LevelDebug) {
		e.invocation.DebugContext(ctx, "command output", "stdout", stdout.String(), "stderr", stderr.String(),
			"env", e.env, "stdout_capture_truncated", e.stdout.truncated, "stderr_capture_truncated", e.stderr.truncated)
	}
	fields := []any{
		"duration_ms", time.Since(e.started).Milliseconds(),
		"exit_code", e.exitCode,
		"stdout_bytes", e.stdout.total,
		"stderr_bytes", e.stderr.total,
		"stdout_capture_truncated", e.stdout.truncated,
		"stderr_capture_truncated", e.stderr.truncated,
	}
	if e.artifact != nil {
		fields = append(fields, "artifact_path", e.artifact.HostPath, "artifact_vm_path", e.artifact.VMPath,
			"artifact_bytes", e.artifact.SizeBytes, "artifact_truncated", e.artifact.Truncated)
	}
	if failure != nil {
		reason := "invalid_params"
		if data, ok := failure.Data.(commandFailure); ok {
			reason = data.Reason
		}
		e.logger.Warn("command failed", append(fields, "reason", reason, "rpc_code", failure.Code)...)
		return
	}
	if e.exitCode != 0 {
		e.logger.Warn("command finished", append(fields, "reason", "nonzero_exit")...)
		return
	}
	e.logger.Info("command finished", fields...)
}
