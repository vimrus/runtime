package olapapp

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gofrs/flock"
)

// Options are derived from the sidecar command line. The only deployment
// inputs are the local port and data root.
type Options struct {
	Listen      string
	DataRoot    string
	DatasetRoot string
	StagingRoot string
	TokenFile   string
	Token       string
	NodeID      string
	RuntimeDir  string
	RuntimeFile string
	RuntimeLock string
	OLAP        OLAPConfig
}

// OLAPConfig controls the embedded DuckDB engine.
type OLAPConfig struct {
	Threads              int
	MemoryLimit          string
	QueryTimeout         time.Duration
	MaxRows              int
	MaxConcurrentQueries int
	CleanupInterval      time.Duration
	CleanupGrace         time.Duration
}

// NewOptions derives all sidecar paths and defaults from two CLI values.
func NewOptions(port int, dataRoot string) (Options, error) {
	if port < 1 || port > 65535 {
		return Options{}, fmt.Errorf("port must be between 1 and 65535")
	}
	if strings.TrimSpace(dataRoot) == "" {
		return Options{}, errors.New("data root must not be empty")
	}
	root, err := filepath.Abs(filepath.Clean(dataRoot))
	if err != nil {
		return Options{}, fmt.Errorf("resolve data root: %w", err)
	}
	options := Options{
		Listen:      net.JoinHostPort("127.0.0.1", strconv.Itoa(port)),
		DataRoot:    root,
		DatasetRoot: filepath.Join(root, "dataset"),
		StagingRoot: filepath.Join(root, "staging"),
		TokenFile:   filepath.Join(root, "token"),
		NodeID:      runtimeNodeID(),
		OLAP: OLAPConfig{
			Threads:              4,
			MemoryLimit:          "1GB",
			QueryTimeout:         30 * time.Second,
			MaxRows:              10000,
			MaxConcurrentQueries: 4,
			CleanupInterval:      time.Hour,
			CleanupGrace:         time.Hour,
		},
	}
	options.RuntimeDir = filepath.Join(root, "nodes", options.NodeID)
	options.RuntimeFile = filepath.Join(options.RuntimeDir, "runtime.json")
	options.RuntimeLock = filepath.Join(options.RuntimeDir, "runtime.lock")
	if err := options.Validate(); err != nil {
		return Options{}, err
	}
	return options, nil
}

// Validate checks derived path invariants.
func (o Options) Validate() error {
	if _, _, err := net.SplitHostPort(o.Listen); err != nil {
		return fmt.Errorf("listen must be host:port: %w", err)
	}
	if o.DataRoot == "" || o.DatasetRoot == "" || o.StagingRoot == "" || o.TokenFile == "" || o.NodeID == "" || o.RuntimeFile == "" {
		return errors.New("data paths must not be empty")
	}
	if insidePath(o.DatasetRoot, o.DataRoot) == false || insidePath(o.StagingRoot, o.DataRoot) == false {
		return errors.New("dataset and staging paths must be inside data root")
	}
	if insidePath(o.StagingRoot, o.DatasetRoot) || insidePath(o.DatasetRoot, o.StagingRoot) {
		return errors.New("dataset and staging paths must not contain each other")
	}
	if o.OLAP.Threads < 1 || o.OLAP.MaxRows < 1 || o.OLAP.MaxConcurrentQueries < 1 {
		return errors.New("OLAP thread, row, and concurrency limits must be positive")
	}
	if o.OLAP.QueryTimeout <= 0 || o.OLAP.CleanupInterval <= 0 || o.OLAP.CleanupGrace < 0 {
		return errors.New("invalid OLAP duration")
	}
	return nil
}

func insidePath(path, root string) bool {
	path = filepath.Clean(path)
	root = filepath.Clean(root)
	return path != root && strings.HasPrefix(path+string(os.PathSeparator), root+string(os.PathSeparator))
}

// EnsureToken creates or loads the shared PHP/sidecar token.
func (o *Options) EnsureToken() error {
	for _, directory := range []string{o.DataRoot, o.DatasetRoot, o.StagingRoot, filepath.Dir(o.TokenFile), o.RuntimeDir} {
		if err := os.MkdirAll(directory, 0o750); err != nil {
			return fmt.Errorf("create OLAP data directory: %w", err)
		}
	}

	token, err := os.ReadFile(o.TokenFile)
	if err == nil {
		o.Token = strings.TrimSpace(string(token))
		if len(o.Token) < 32 {
			return fmt.Errorf("OLAP token file %s is invalid", o.TokenFile)
		}
		_ = os.Chmod(o.TokenFile, 0o640)
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read OLAP token file: %w", err)
	}

	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return fmt.Errorf("generate OLAP token: %w", err)
	}
	o.Token = hex.EncodeToString(random)
	file, err := os.OpenFile(o.TokenFile, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return o.EnsureToken()
		}
		return fmt.Errorf("create OLAP token file: %w", err)
	}
	if _, err := file.WriteString(o.Token + "\n"); err != nil {
		_ = file.Close()
		return fmt.Errorf("write OLAP token file: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close OLAP token file: %w", err)
	}
	_ = os.Chmod(o.TokenFile, 0o640)
	return nil
}

// AcquireRuntimeLock obtains the one-process-per-node runtime lock.
func (o Options) AcquireRuntimeLock() (*flock.Flock, bool, error) {
	lock := flock.New(o.RuntimeLock)
	locked, err := lock.TryLock()
	return lock, locked, err
}

func runtimeNodeID() string {
	nodeID := strings.TrimSpace(os.Getenv("ZENTAO_NODE_ID"))
	if nodeID == "" {
		nodeID, _ = os.Hostname()
	}
	if nodeID == "" {
		nodeID = "node"
	}
	var builder strings.Builder
	for _, char := range nodeID {
		if char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '.' || char == '-' || char == '_' {
			builder.WriteRune(char)
		} else {
			builder.WriteByte('-')
		}
	}
	nodeID = strings.Trim(builder.String(), "-")
	if nodeID == "" {
		return "node"
	}
	return nodeID
}
