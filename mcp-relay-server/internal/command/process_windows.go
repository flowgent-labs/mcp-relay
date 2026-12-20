package command

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

const (
	createSuspended     = 0x00000004
	processSetQuota     = 0x0100
	threadSuspendResume = 0x0002
)

var (
	kernel32           = syscall.NewLazyDLL("kernel32.dll")
	createJobObject    = kernel32.NewProc("CreateJobObjectW")
	assignProcessToJob = kernel32.NewProc("AssignProcessToJobObject")
	terminateJobObject = kernel32.NewProc("TerminateJobObject")
	thread32First      = kernel32.NewProc("Thread32First")
	thread32Next       = kernel32.NewProc("Thread32Next")
	openThread         = kernel32.NewProc("OpenThread")
	resumeThread       = kernel32.NewProc("ResumeThread")
)

func startProcess(cmd *exec.Cmd) (group processGroup, err error) {
	job, _, callErr := createJobObject.Call(0, 0)
	if job == 0 {
		return group, fmt.Errorf("CreateJobObject: %w", callErr)
	}
	closeJob := func() { _ = syscall.CloseHandle(syscall.Handle(job)) }
	defer func() {
		if err != nil {
			closeJob()
		}
	}()
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= createSuspended
	if err = cmd.Start(); err != nil {
		return group, err
	}
	defer func() {
		if err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	pid := uint32(cmd.Process.Pid)
	process, err := syscall.OpenProcess(processSetQuota|syscall.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return group, err
	}
	defer syscall.CloseHandle(process)
	if ok, _, err := assignProcessToJob.Call(job, uintptr(process)); ok == 0 {
		return group, fmt.Errorf("AssignProcessToJobObject: %w", err)
	}
	if err := resumePrimaryThread(pid); err != nil {
		return group, err
	}
	kill := func() error {
		if ok, _, err := terminateJobObject.Call(job, 1); ok == 0 {
			return fmt.Errorf("TerminateJobObject: %w", err)
		}
		return nil
	}
	return processGroup{
		kill: kill,
		close: func() {
			_ = kill()
			closeJob()
		},
	}, nil
}

type threadEntry struct {
	size, usage, threadID, ownerPID, basePriority, deltaPriority, flags uint32
}

func resumePrimaryThread(pid uint32) error {
	// The process was created suspended and has not run user code yet.
	snapshot, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(snapshot)
	var entry threadEntry
	entry.size = uint32(unsafe.Sizeof(entry))
	next := thread32First
	for {
		ok, _, err := next.Call(uintptr(snapshot), uintptr(unsafe.Pointer(&entry)))
		if ok == 0 {
			return fmt.Errorf("find suspended process thread: %w", err)
		}
		if entry.ownerPID == pid {
			break
		}
		next = thread32Next
		entry.size = uint32(unsafe.Sizeof(entry))
	}
	thread, _, err := openThread.Call(threadSuspendResume, 0, uintptr(entry.threadID))
	if thread == 0 {
		return fmt.Errorf("OpenThread: %w", err)
	}
	defer syscall.CloseHandle(syscall.Handle(thread))
	if count, _, err := resumeThread.Call(thread); uint32(count) == ^uint32(0) {
		return fmt.Errorf("ResumeThread: %w", err)
	}
	return nil
}

func cmdCommand(target string, args []string) (*exec.Cmd, error) {
	binary := filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
	line := []string{`"` + binary + `"`, "/d", "/v:off", "/c", target}
	for _, arg := range args {
		if strings.ContainsAny(arg, "\"%!&|<>^()\r\n\x00") {
			return nil, fmt.Errorf("cmd builtin argument contains shell metacharacters: %w", os.ErrPermission)
		}
		if arg == "" || strings.ContainsAny(arg, " \t") {
			arg = `"` + arg + `"`
		}
		line = append(line, arg)
	}
	cmd := exec.Command(binary)
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: strings.Join(line, " ")}
	cmd.Env = commandEnvironment()
	return cmd, nil
}
