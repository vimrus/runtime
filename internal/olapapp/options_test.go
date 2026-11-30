package olapapp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNewOptionsDerivesPaths(t *testing.T) {
	root := filepath.Join(t.TempDir(), "zentao-olap")
	options, err := NewOptions(18083, root)
	if err != nil {
		t.Fatal(err)
	}
	if options.Listen != "127.0.0.1:18083" {
		t.Fatalf("unexpected listen address: %s", options.Listen)
	}
	if options.DatasetRoot != filepath.Join(root, "dataset") || options.StagingRoot != filepath.Join(root, "staging") {
		t.Fatalf("unexpected derived paths: %#v", options)
	}
	if options.TokenFile != filepath.Join(root, "token") {
		t.Fatalf("unexpected token path: %s", options.TokenFile)
	}
}

func TestEnsureTokenCreatesAndReusesFile(t *testing.T) {
	options, err := NewOptions(18083, filepath.Join(t.TempDir(), "zentao-olap"))
	if err != nil {
		t.Fatal(err)
	}
	if err := options.EnsureToken(); err != nil {
		t.Fatal(err)
	}
	if len(options.Token) != 64 {
		t.Fatalf("unexpected token length: %d", len(options.Token))
	}
	first := options.Token
	options.Token = ""
	if err := options.EnsureToken(); err != nil {
		t.Fatal(err)
	}
	if options.Token != first {
		t.Fatal("token must remain stable")
	}
	info, err := os.Stat(options.TokenFile)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Fatalf("unexpected token permissions: %o", info.Mode().Perm())
	}
}

func TestNewOptionsRejectsInvalidPort(t *testing.T) {
	if _, err := NewOptions(0, "/tmp/olap"); err == nil || !strings.Contains(err.Error(), "port") {
		t.Fatalf("expected invalid port error, got %v", err)
	}
}

func TestRuntimeStateAndLock(t *testing.T) {
	options, err := NewOptions(18083, filepath.Join(t.TempDir(), "zentao-olap"))
	if err != nil {
		t.Fatal(err)
	}
	if err := options.EnsureToken(); err != nil {
		t.Fatal(err)
	}

	lock, locked, err := options.AcquireRuntimeLock()
	if err != nil || !locked {
		t.Fatalf("acquire runtime lock: %v %v", locked, err)
	}
	defer lock.Unlock()
	if err := options.WriteRuntimeState("test", time.Now()); err != nil {
		t.Fatal(err)
	}

	status := options.RuntimeStatus("test")
	if !status.Running || status.Port != 18083 || status.NodeID != options.NodeID {
		t.Fatalf("unexpected running status: %#v", status)
	}
	if status.Healthy {
		t.Fatal("health must be false when no HTTP server is listening")
	}
}
