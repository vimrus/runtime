package main

import (
	"path/filepath"
	"testing"
)

func TestDefaultDataRootUsesApplicationLayout(t *testing.T) {
	t.Setenv("ZT_DATA_ROOT", "")
	executable := filepath.Join(t.TempDir(), "zentao", "bin", "zentao-daemon")

	root, err := defaultDataRoot(executable)
	if err != nil {
		t.Fatalf("defaultDataRoot() error = %v", err)
	}
	want := filepath.Join(filepath.Dir(filepath.Dir(executable)), "tmp", "olap")
	if root != want {
		t.Fatalf("defaultDataRoot() = %q, want %q", root, want)
	}
}

func TestDefaultDataRootUsesRuntimeDataRoot(t *testing.T) {
	runtimeRoot := t.TempDir()
	t.Setenv("ZT_DATA_ROOT", runtimeRoot)

	root, err := defaultDataRoot(filepath.Join(t.TempDir(), "zentao", "bin", "zentao-daemon"))
	if err != nil {
		t.Fatalf("defaultDataRoot() error = %v", err)
	}
	want := filepath.Join(runtimeRoot, "olap")
	if root != want {
		t.Fatalf("defaultDataRoot() = %q, want %q", root, want)
	}
}

func TestParseEnsureArgsUsesDefaults(t *testing.T) {
	t.Setenv("ZT_DATA_ROOT", "")
	executable := filepath.Join(t.TempDir(), "zentao", "bin", "zentao-daemon")

	options, err := parseEnsureArgs(nil, executable)
	if err != nil {
		t.Fatalf("parseEnsureArgs() error = %v", err)
	}
	wantRoot := filepath.Join(filepath.Dir(filepath.Dir(executable)), "tmp", "olap")
	if options.port != 8049 || options.dataRoot != wantRoot || options.controlPath != "" || !options.queue.Enabled || options.queue.Workers != 4 {
		t.Fatalf("parseEnsureArgs() = %#v, want defaults with data root %q", options, wantRoot)
	}
}

func TestParseEnsureArgsAllowsExplicitOverrides(t *testing.T) {
	executable := filepath.Join(t.TempDir(), "zentao", "bin", "zentao-daemon")
	dataRoot := filepath.Join(t.TempDir(), "custom-olap")

	options, err := parseEnsureArgs([]string{
		"--port", "18083",
		"--data-root", dataRoot,
		"--control", "/tmp/zentao-daemon-control",
		"--queue-workers", "2",
		"--queue-sleep", "3",
		"--php-binary", "/usr/bin/php",
	}, executable)
	if err != nil {
		t.Fatalf("parseEnsureArgs() error = %v", err)
	}
	if options.port != 18083 || options.dataRoot != dataRoot || options.controlPath != "/tmp/zentao-daemon-control" ||
		options.queue.Workers != 2 || options.queue.SleepSeconds != 3 || options.queue.PHPBinary != "/usr/bin/php" {
		t.Fatalf("parseEnsureArgs() = %#v", options)
	}
}

func TestParseEnsureArgsCanDisableQueue(t *testing.T) {
	executable := filepath.Join(t.TempDir(), "zentao", "bin", "zentao-daemon")
	options, err := parseEnsureArgs([]string{"--queue-enabled=false"}, executable)
	if err != nil {
		t.Fatalf("parseEnsureArgs() error = %v", err)
	}
	if options.queue.Enabled || options.queue.AppRoot != "" || options.queue.PHPBinary != "" {
		t.Fatalf("disabled queue options were not normalized: %#v", options.queue)
	}
}
