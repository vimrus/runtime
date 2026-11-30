//go:build linux

package olapapp

import (
	"os/exec"
	"syscall"
)

func configureManagedChildExtra(command *exec.Cmd) {
	if command.SysProcAttr == nil {
		command.SysProcAttr = &syscall.SysProcAttr{}
	}
	command.SysProcAttr.Pdeathsig = syscall.SIGTERM
}

func afterManagedChildStart(*exec.Cmd) (func(), error) {
	return nil, nil
}
