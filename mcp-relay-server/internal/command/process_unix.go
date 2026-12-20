//go:build unix

package command

import (
	"errors"
	"os/exec"
	"syscall"
)

func startProcess(cmd *exec.Cmd) (processGroup, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return processGroup{}, err
	}
	pid := cmd.Process.Pid
	return processGroup{
		kill: func() error {
			err := syscall.Kill(-pid, syscall.SIGKILL)
			if errors.Is(err, syscall.ESRCH) {
				return nil
			}
			return err
		},
		close: func() {},
	}, nil
}

func cmdCommand(string, []string) (*exec.Cmd, error) {
	return nil, errors.New("cmd requires a Windows host")
}
