//go:build !windows

package olapapp

import (
	"fmt"
	"os"
	"path/filepath"
)

func defaultManagerControlPath(id string) (string, error) {
	dir := filepath.Join(os.TempDir(), "zentao-daemon-"+managerIdentity(), id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create zentao-daemon manager directory: %w", err)
	}
	return filepath.Join(dir, "control.sock"), nil
}
