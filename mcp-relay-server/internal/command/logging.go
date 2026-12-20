package command

import (
	"log/slog"
	"time"

	"mcp-relay/relay"
)

type executionLog struct {
	logger         *slog.Logger
	started        time.Time
	exitCode       int
	stdout, stderr *limitedWriter
}

func (e executionLog) finish(result any, failure *relay.RPCError) {
	fields := []any{
		"duration_ms", time.Since(e.started).Milliseconds(),
		"exit_code", e.exitCode,
		"stdout_bytes", e.stdout.total,
		"stderr_bytes", e.stderr.total,
		"stdout_capture_truncated", e.stdout.truncated,
		"stderr_capture_truncated", e.stderr.truncated,
	}
	if file, ok := result.(fileResult); ok {
		fields = append(fields, "artifact_path", file.Artifact.HostPath,
			"artifact_bytes", file.Artifact.SizeBytes, "artifact_truncated", file.Artifact.Truncated)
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
