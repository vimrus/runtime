package olapapp

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
)

// ManagerPaths contains the stable local control endpoint and its logs.
type ManagerPaths struct {
	Control string
	Lock    string
	Log     string
}

// DefaultManagerPaths derives a stable per-user, per-install control endpoint.
// The path must stay fixed while the service port and data root change.
func DefaultManagerPaths(executable string) (ManagerPaths, error) {
	if executable == "" {
		current, err := os.Executable()
		if err != nil {
			return ManagerPaths{}, fmt.Errorf("resolve zentao-daemon executable: %w", err)
		}
		executable = current
	}
	absolute, err := filepath.Abs(executable)
	if err != nil {
		return ManagerPaths{}, fmt.Errorf("resolve zentao-daemon executable path: %w", err)
	}
	digest := sha256.Sum256([]byte(absolute + "\x00" + managerIdentity()))
	id := hex.EncodeToString(digest[:])[:16]
	control, err := defaultManagerControlPath(id)
	if err != nil {
		return ManagerPaths{}, err
	}
	return managerPathsForControl(control), nil
}

// ManagerPathsForControl returns auxiliary files for an explicit control
// endpoint.
func ManagerPathsForControl(control string) ManagerPaths {
	return managerPathsForControl(control)
}

func managerPathsForControl(control string) ManagerPaths {
	digest := sha256.Sum256([]byte(control))
	id := hex.EncodeToString(digest[:])[:16]
	dir := filepath.Join(os.TempDir(), "zentao-daemon-"+managerIdentity(), id)
	return ManagerPaths{
		Control: control,
		Lock:    filepath.Join(dir, "manager.lock"),
		Log:     filepath.Join(dir, "manager.log"),
	}
}

func ensureManagerStateDir(paths ManagerPaths) error {
	if err := os.MkdirAll(filepath.Dir(paths.Lock), 0o700); err != nil {
		return fmt.Errorf("create zentao-daemon manager state directory: %w", err)
	}
	return nil
}
