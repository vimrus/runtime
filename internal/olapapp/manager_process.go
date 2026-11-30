package olapapp

import (
	"fmt"
	"os"
	"os/exec"
)

// StartManagerDetached starts the foreground manager as a detached local
// process. The fixed control endpoint is also the singleton boundary.
func StartManagerDetached(executable string, paths ManagerPaths) error {
	if executable == "" {
		current, err := os.Executable()
		if err != nil {
			return fmt.Errorf("resolve OLAP executable: %w", err)
		}
		executable = current
	}
	if err := ensureManagerStateDir(paths); err != nil {
		return err
	}
	logFile, err := os.OpenFile(paths.Log, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open zentao-daemon manager log: %w", err)
	}
	defer logFile.Close()

	command := exec.Command(executable, "manager", "--control", paths.Control, "--log-file", paths.Log)
	command.Stdin = nil
	command.Stdout = logFile
	command.Stderr = logFile
	configureDetachedManager(command)
	if err := command.Start(); err != nil {
		return fmt.Errorf("start zentao-daemon manager: %w", err)
	}
	return command.Process.Release()
}
