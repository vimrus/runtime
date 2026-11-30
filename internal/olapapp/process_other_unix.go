//go:build !windows && !linux

package olapapp

import "os/exec"

func configureManagedChildExtra(*exec.Cmd) {}

func afterManagedChildStart(*exec.Cmd) (func(), error) {
	return nil, nil
}
