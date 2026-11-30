//go:build windows

package olapapp

import (
	"os"
	"os/exec"
	"syscall"

	platformwindows "github.com/vimrus/runtime/internal/platform/windows"
	syswindows "golang.org/x/sys/windows"
)

const detachedProcess = 0x00000008

func configureDetachedManager(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | detachedProcess}
}

func configureManagedChild(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

func configureManagedChildExtra(*exec.Cmd) {}

func afterManagedChildStart(command *exec.Cmd) (func(), error) {
	if command.Process == nil {
		return nil, nil
	}
	job, err := platformwindows.NewJobObject()
	if err != nil {
		return nil, err
	}
	processHandle, err := syswindows.OpenProcess(syswindows.PROCESS_SET_QUOTA|syswindows.PROCESS_TERMINATE, false, uint32(command.Process.Pid))
	if err != nil {
		_ = job.Close()
		return nil, err
	}
	if err := job.Assign(processHandle); err != nil {
		_ = syswindows.CloseHandle(processHandle)
		_ = job.Close()
		return nil, err
	}
	_ = syswindows.CloseHandle(processHandle)
	return func() { _ = job.Close() }, nil
}

func terminateManagedProcess(process *os.Process) error {
	if process == nil {
		return nil
	}
	return process.Kill()
}

func killManagedProcess(process *os.Process) {
	if process == nil {
		return
	}
	_ = process.Kill()
}
