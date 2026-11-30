package olap

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// DatasetIDFile names the identity marker stored at the dataset root. Every
// node of a cluster mounts the same dataset (typically over NFS); the marker
// lets each node prove it is looking at the dataset the application database
// points to before it reads or writes anything.
const DatasetIDFile = "dataset.id"

var datasetIDPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)

var (
	// ErrDatasetMismatch means this node mounts a different dataset than the
	// application expects, for example a local directory instead of NFS.
	ErrDatasetMismatch = errors.New("olap_dataset_mismatch")
	// ErrDatasetUnbound means the dataset root has no identity marker.
	ErrDatasetUnbound = errors.New("olap_dataset_unbound")
)

// DatasetClaimRequest binds an identity to a dataset root that has none.
type DatasetClaimRequest struct {
	SchemaVersion int    `json:"schemaVersion"`
	DatasetID     string `json:"datasetID"`
}

// DatasetClaimResult returns the identity now bound to the dataset root. It
// differs from the requested one when another node claimed the root first.
type DatasetClaimResult struct {
	DatasetID string `json:"datasetID"`
	Claimed   bool   `json:"claimed"`
}

// ValidDatasetID reports whether value is a well-formed dataset identity.
func ValidDatasetID(value string) bool {
	return datasetIDPattern.MatchString(value)
}

// NewDatasetID returns a random dataset identity.
func NewDatasetID() (string, error) {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		return "", fmt.Errorf("generate OLAP dataset id: %w", err)
	}
	return hex.EncodeToString(buffer), nil
}

// ReadDatasetID returns the identity bound to root and whether one exists.
func ReadDatasetID(root string) (string, bool, error) {
	data, err := os.ReadFile(filepath.Join(root, DatasetIDFile))
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read OLAP dataset id: %w", err)
	}
	id := strings.TrimSpace(string(data))
	if !ValidDatasetID(id) {
		return "", false, fmt.Errorf("OLAP dataset id file is corrupt: %q", id)
	}
	return id, true, nil
}

// VerifyDataset checks that root carries the expected identity. An empty
// expectation skips the check: the application has not bound a dataset yet,
// so nothing has been published that a wrong mount could shadow.
func VerifyDataset(root, expected string) error {
	if expected == "" {
		return nil
	}
	if !ValidDatasetID(expected) {
		return fmt.Errorf("invalid OLAP dataset id %q", expected)
	}
	actual, exists, err := ReadDatasetID(root)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("%w: %s has no %s; check that this node mounts the shared OLAP data root", ErrDatasetUnbound, root, DatasetIDFile)
	}
	if actual != expected {
		return fmt.Errorf("%w: %s is dataset %s, application expects %s; check that this node mounts the shared OLAP data root", ErrDatasetMismatch, root, actual, expected)
	}
	return nil
}

// ClaimDataset binds id to root unless the root already has an identity, in
// which case the existing identity wins and is returned. The marker is written
// to a temporary file and hard-linked into place: link(2) fails when the
// target exists, which keeps concurrent claims from different NFS clients
// atomic without relying on O_EXCL or file locks.
func ClaimDataset(root, id string) (DatasetClaimResult, error) {
	if !ValidDatasetID(id) {
		return DatasetClaimResult{}, fmt.Errorf("invalid OLAP dataset id %q", id)
	}
	if existing, exists, err := ReadDatasetID(root); err != nil {
		return DatasetClaimResult{}, err
	} else if exists {
		return DatasetClaimResult{DatasetID: existing, Claimed: existing == id}, nil
	}
	if err := os.MkdirAll(root, 0o750); err != nil {
		return DatasetClaimResult{}, fmt.Errorf("create OLAP dataset root: %w", err)
	}

	temp, err := os.CreateTemp(root, ".dataset-*.id.tmp")
	if err != nil {
		return DatasetClaimResult{}, fmt.Errorf("create OLAP dataset id temp file: %w", err)
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	if _, err := temp.WriteString(id + "\n"); err != nil {
		temp.Close()
		return DatasetClaimResult{}, fmt.Errorf("write OLAP dataset id: %w", err)
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return DatasetClaimResult{}, fmt.Errorf("sync OLAP dataset id: %w", err)
	}
	if err := temp.Close(); err != nil {
		return DatasetClaimResult{}, fmt.Errorf("close OLAP dataset id: %w", err)
	}

	linkErr := os.Link(tempPath, filepath.Join(root, DatasetIDFile))
	if linkErr != nil && !errors.Is(linkErr, os.ErrExist) {
		return DatasetClaimResult{}, fmt.Errorf("bind OLAP dataset id: %w", linkErr)
	}
	existing, exists, err := ReadDatasetID(root)
	if err != nil {
		return DatasetClaimResult{}, err
	}
	if !exists {
		return DatasetClaimResult{}, errors.New("OLAP dataset id disappeared after claim")
	}
	return DatasetClaimResult{DatasetID: existing, Claimed: existing == id}, nil
}
