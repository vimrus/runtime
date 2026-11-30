package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/vimrus/runtime/internal/config"
	"github.com/vimrus/runtime/internal/control"
)

func TestWorkerRestartRequiresWorkerMode(t *testing.T) {
	host := &host{config: config.Default()}
	response := host.HandleControl(context.Background(), control.Request{Operation: "worker-restart"})
	if response.OK || response.Error == nil || response.Error.Code != "unavailable" {
		t.Fatalf("unexpected response: %#v", response)
	}
}

func TestWorkerRestartReportsConfiguredThreads(t *testing.T) {
	cfg := config.Default()
	cfg.Apps = []config.App{{
		ID:            "zentao",
		Worker:        true,
		WorkerEntries: []string{"index.php", "api.php", "bridge.php"},
		WorkerThreads: map[string]int{"index.php": 2, "api.php": 2, "bridge.php": 2},
		Enabled:       true,
	}}
	host := &host{config: cfg}
	response := host.HandleControl(context.Background(), control.Request{Operation: "worker-restart"})
	if !response.OK {
		t.Fatalf("unexpected response: %#v", response)
	}
	var result struct {
		Restarted     bool `json:"restarted"`
		WorkerThreads int  `json:"workerThreads"`
	}
	if err := json.Unmarshal(response.Result, &result); err != nil {
		t.Fatal(err)
	}
	if !result.Restarted || result.WorkerThreads != 6 {
		t.Fatalf("unexpected result: %#v", result)
	}
}

func TestApplicationSummaryReportsWorkerConfiguration(t *testing.T) {
	cfg := config.Default()
	cfg.Apps = []config.App{{
		ID:            "zentao",
		Path:          "/",
		Worker:        true,
		WorkerEntries: []string{"index.php", "api.php"},
		WorkerThreads: map[string]int{"index.php": 2, "api.php": 2},
		Enabled:       true,
	}}
	apps := appSummary(cfg)
	if len(apps) != 1 {
		t.Fatalf("unexpected app summary: %#v", apps)
	}
	app := apps[0]
	entries, ok := app["workerEntries"].([]string)
	if !ok || len(entries) != 2 || app["worker"] != true || app["workerThreads"] != 4 {
		t.Fatalf("worker summary is incomplete: %#v", app)
	}
}

func TestLegacyAPISessionStorageIsNotInjectedOrCreated(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "data", "apps", "zentao")
	cfg := config.DefaultForRoot(root)
	cfg.Apps = []config.App{{
		ID:      "zentao",
		Path:    "/",
		Dir:     filepath.Join(root, "apps", "zentao"),
		WebRoot: "www",
		DataDir: dataDir,
		TmpDir:  filepath.Join(root, "tmp-local", "zentao"),
		Enabled: true,
	}}

	routes := appRoutes(cfg)
	if len(routes) != 1 {
		t.Fatalf("routes = %d, want 1", len(routes))
	}
	if _, ok := routes[0].Env["ZT_APISESSION_PATH"]; ok {
		t.Fatal("ZT_APISESSION_PATH must not be injected")
	}
	if got := routes[0].Env["ZT_SESSION_PATH"]; got != filepath.Join(dataDir, "session") {
		t.Fatalf("ZT_SESSION_PATH = %q", got)
	}

	if err := prepareApps(cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "apisession")); !os.IsNotExist(err) {
		t.Fatalf("legacy apisession directory must not be created: %v", err)
	}
	if info, err := os.Stat(filepath.Join(dataDir, "session")); err != nil || !info.IsDir() {
		t.Fatalf("session directory must be created: %v", err)
	}
}
