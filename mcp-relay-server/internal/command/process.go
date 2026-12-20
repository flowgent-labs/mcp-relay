package command

import (
	"context"
	"errors"
	"os/exec"
	"time"
)

type processGroup struct {
	kill  func() error
	close func()
}

func runProcess(ctx context.Context, cmd *exec.Cmd) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	cmd.WaitDelay = time.Second
	group, err := startProcess(cmd)
	if err != nil {
		return false, err
	}
	defer group.close()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if errors.Is(err, exec.ErrWaitDelay) {
			err = errors.Join(err, group.kill())
		}
		return true, err
	case <-ctx.Done():
		killErr := group.kill()
		if killErr != nil {
			_ = cmd.Process.Kill()
		}
		return true, errors.Join(ctx.Err(), killErr, <-done)
	}
}
