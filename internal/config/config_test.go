package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestLoadAppliesDefaultsAndEnvironment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime.toml")
	content := `schemaVersion = 1

[runtime]
controlSocket = "/tmp/zentao.sock"
pidFile = "/tmp/zentao.pid"
drainTimeout = "15s"

[web]
listen = "127.0.0.1:8081"
threads = 8
idleTimeout = "45s"`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	config, err := Load(path, []string{"ZENTAO_RUNTIME_THREADS=12", "ZENTAO_RUNTIME_LISTEN=127.0.0.1:8090"})
	if err != nil {
		t.Fatal(err)
	}
	if config.Web.Threads != 12 || config.Web.Listen != "127.0.0.1:8090" {
		t.Fatalf("environment overrides were not applied: %#v", config.Web)
	}
	if config.Web.MaxWaitTime.String() != "10s" || config.Web.ReadHeaderTimeout.String() != "10s" || config.Runtime.DrainTimeout.String() != "15s" {
		t.Fatalf("defaults or duration parsing failed: %#v", config)
	}
}

func TestDecodeWebMaxWaitTime(t *testing.T) {
	content := `schemaVersion = 1

[web]
maxWaitTime = "25s"`
	loaded, err := decode([]byte(content), Default())
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Web.MaxWaitTime.String() != "25s" {
		t.Fatalf("web.maxWaitTime = %s, want 25s", loaded.Web.MaxWaitTime)
	}
}

func TestDefaultWebListenBindsAllIPv4Interfaces(t *testing.T) {
	if got := Default().Web.Listen; got != "0.0.0.0:8080" {
		t.Fatalf("default web listen = %q, want 0.0.0.0:8080", got)
	}
	if got, err := LoopbackWebAddress(Default().Web.Listen); err != nil || got != "127.0.0.1:8080" {
		t.Fatalf("loopback web address = %q, err %v", got, err)
	}
}

func TestLoadExampleTOML(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "..", "config", "runtime.example.toml"))
	if err != nil {
		t.Fatal(err)
	}

	appRoot := filepath.Join(t.TempDir(), "app")
	webRoot := filepath.Join(appRoot, "www")
	if err := os.MkdirAll(webRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{"index.php", "api.php", "bridge.php"} {
		if err := os.WriteFile(filepath.Join(webRoot, entry), []byte("<?php\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	source = []byte(strings.Replace(string(source), `dir = "apps/zentao"`, "dir = "+strconv.Quote(appRoot), 1))
	path := filepath.Join(t.TempDir(), "runtime.example.toml")
	if err := os.WriteFile(path, source, 0o600); err != nil {
		t.Fatal(err)
	}

	config, err := Load(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if config.SchemaVersion != SchemaVersion || config.Web.Threads != 16 || len(config.Queue.Workers) != 1 {
		t.Fatalf("example configuration was not loaded: %#v", config)
	}
	if config.RuntimeMode() != "worker" || config.WorkerThreadCount() != 15 ||
		!config.Apps[0].Worker || len(config.Apps[0].WorkerEntries) != 3 ||
		config.Apps[0].WorkerThreads["index.php"] != 10 ||
		config.Apps[0].WorkerThreads["api.php"] != 3 ||
		config.Apps[0].WorkerThreads["bridge.php"] != 2 {
		t.Fatalf("example configuration does not enable the documented worker mode: %#v", config.Apps)
	}
	if len(config.Apps) != 1 || !filepath.IsAbs(config.Apps[0].Dir) ||
		!filepath.IsAbs(config.Runtime.LogPath) || !filepath.IsAbs(config.Observability.DatasetRoot) {
		t.Fatalf("relative paths were not resolved: %#v", config)
	}
}

func TestDecodeApplicationWorkerSettings(t *testing.T) {
	content := `schemaVersion = 1

[[apps]]
id = "zentao"
dir = "/srv/zentao"
dataDir = "/srv/zentao-data"
tmpDir = "/srv/zentao-tmp"
worker = true
workerEntries = ["index.php", "api.php", "bridge.php"]
workerThreads = { "index.php" = 4, "api.php" = 3, "bridge.php" = 2 }`
	loaded, err := decode([]byte(content), Default())
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Apps) != 1 || !loaded.Apps[0].Worker ||
		loaded.Apps[0].WorkerThreads["index.php"] != 4 ||
		loaded.Apps[0].WorkerThreads["api.php"] != 3 ||
		loaded.Apps[0].WorkerThreads["bridge.php"] != 2 ||
		len(loaded.Apps[0].WorkerEntries) != 3 || loaded.WorkerThreadCount() != 9 {
		t.Fatalf("worker settings were not decoded: %#v", loaded.Apps)
	}
}

func TestDecodeScalarWorkerThreads(t *testing.T) {
	content := `schemaVersion = 1

[[apps]]
id = "zentao"
dir = "/srv/zentao"
dataDir = "/srv/zentao-data"
tmpDir = "/srv/zentao-tmp"
worker = true
workerEntries = ["index.php", "api.php"]
workerThreads = 3`
	loaded, err := decode([]byte(content), Default())
	if err != nil {
		t.Fatal(err)
	}
	if loaded.WorkerThreadCount() != 6 || loaded.Apps[0].WorkerThreads["index.php"] != 3 || loaded.Apps[0].WorkerThreads["api.php"] != 3 {
		t.Fatalf("scalar worker allocation was not normalized: %#v", loaded.Apps)
	}
}

func TestWorkerRuntimeDefaultsToOneThreadPerApplication(t *testing.T) {
	cfg := Default()
	cfg.Apps = []App{{
		ID:      "zentao",
		Dir:     "/srv/zentao",
		DataDir: "/srv/zentao-data",
		TmpDir:  "/srv/zentao-tmp",
		Worker:  true,
		Enabled: true,
	}}
	if got := cfg.WorkerThreadCount(); got != 1 {
		t.Fatalf("worker thread count = %d, want 1", got)
	}
	if got := cfg.RuntimeMode(); got != "worker" {
		t.Fatalf("runtime mode = %q, want worker", got)
	}
}

func TestWorkerThreadsRequireEnoughWebThreads(t *testing.T) {
	cfg := Default()
	cfg.Web.Threads = 4
	appDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(appDir, "www"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "www", "index.php"), []byte("<?php\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.Apps = []App{{
		ID:            "zentao",
		Path:          "/",
		Dir:           appDir,
		WebRoot:       "www",
		DataDir:       "/srv/zentao-data",
		TmpDir:        "/srv/zentao-tmp",
		Worker:        true,
		WorkerThreads: map[string]int{"index.php": 4},
		Enabled:       true,
	}}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "web.threads must be greater") {
		t.Fatalf("expected worker capacity validation error, got %v", err)
	}
}

func TestWorkerThreadsRequireWorkerMode(t *testing.T) {
	cfg := Default()
	appDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(appDir, "www"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "www", "index.php"), []byte("<?php\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.Apps = []App{{
		ID:            "zentao",
		Path:          "/",
		Dir:           appDir,
		WebRoot:       "www",
		DataDir:       "/srv/zentao-data",
		TmpDir:        "/srv/zentao-tmp",
		WorkerThreads: map[string]int{"index.php": 2},
		Enabled:       true,
	}}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "workerThreads requires worker = true") {
		t.Fatalf("expected worker mode validation error, got %v", err)
	}
}

func TestWorkerThreadsRequireListedEntry(t *testing.T) {
	cfg := Default()
	cfg.Apps = []App{{
		ID:            "zentao",
		Path:          "/",
		Dir:           t.TempDir(),
		WebRoot:       "www",
		DataDir:       "/srv/zentao-data",
		TmpDir:        "/srv/zentao-tmp",
		Worker:        true,
		WorkerEntries: []string{"index.php"},
		WorkerThreads: map[string]int{"api.php": 3},
		Enabled:       true,
	}}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "is not listed in workerEntries") {
		t.Fatalf("expected unlisted worker allocation error, got %v", err)
	}
}

func TestWorkerEntriesRejectUnsupportedFiles(t *testing.T) {
	cfg := Default()
	cfg.Apps = []App{{
		ID:            "zentao",
		Path:          "/",
		Dir:           "/srv/zentao",
		WebRoot:       "www",
		DataDir:       "/srv/zentao-data",
		TmpDir:        "/srv/zentao-tmp",
		Worker:        true,
		WorkerEntries: []string{"worker.php"},
		Enabled:       true,
	}}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "unsupported entry") {
		t.Fatalf("expected unsupported worker entry error, got %v", err)
	}
}

func TestWorkerEntriesMustExist(t *testing.T) {
	cfg := DefaultForRoot(t.TempDir())
	appDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(appDir, "www"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg.Apps = []App{{
		ID:            "zentao",
		Path:          "/",
		Dir:           appDir,
		WebRoot:       "www",
		DataDir:       "/srv/zentao-data",
		TmpDir:        "/srv/zentao-tmp",
		Worker:        true,
		WorkerEntries: []string{"index.php", "bridge.php"},
		Enabled:       true,
	}}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), `entry "index.php" does not exist`) {
		t.Fatalf("expected missing worker entry error, got %v", err)
	}

	if err := os.WriteFile(filepath.Join(appDir, "www", "index.php"), []byte("<?php\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "www", "bridge.php"), []byte("<?php\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("existing worker entries must be accepted: %v", err)
	}
}

func TestDisabledWorkerEntriesMayBeAbsent(t *testing.T) {
	cfg := DefaultForRoot(t.TempDir())
	cfg.Apps = []App{{
		ID:            "zentao",
		Path:          "/",
		Dir:           filepath.Join(t.TempDir(), "not-staged"),
		WebRoot:       "www",
		DataDir:       "/srv/zentao-data",
		TmpDir:        "/srv/zentao-tmp",
		Worker:        true,
		WorkerEntries: []string{"index.php"},
		Enabled:       false,
	}}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("disabled application must not require staged worker entries: %v", err)
	}
}

func TestLoadRuntimeFixtureUsesApplicationsOnly(t *testing.T) {
	loaded, err := Load(filepath.Join("..", "..", "tests", "fixtures", "runtime", "runtime.toml"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Apps) != 1 || loaded.Apps[0].ID != "zentao" || loaded.Apps[0].WebRoot != "." {
		t.Fatalf("unexpected runtime fixture applications: %#v", loaded.Apps)
	}
}

func TestLoadMissingConfigurationUsesDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config", "runtime.toml")
	config, err := Load(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Dir(filepath.Dir(path))
	if len(config.Apps) != 0 {
		t.Fatalf("missing configuration must not synthesize an application: %#v", config.Apps)
	}
	if config.Runtime.LogPath != filepath.Join(root, "logs/runtime.log") {
		t.Fatalf("unexpected default log path: %q", config.Runtime.LogPath)
	}
	if config.Runtime.ControlSocket != filepath.Join(root, "run/runtime.sock") {
		t.Fatalf("unexpected default control socket: %q", config.Runtime.ControlSocket)
	}
	if config.Runtime.PIDFile != filepath.Join(root, "run/runtime.pid") {
		t.Fatalf("unexpected default PID file: %q", config.Runtime.PIDFile)
	}
	if config.Observability.DatasetRoot != filepath.Join(root, "data", "observability") {
		t.Fatalf("unexpected default observability path: %q", config.Observability.DatasetRoot)
	}
	if !config.Observability.Enabled {
		t.Fatal("observability should be enabled by default")
	}
}

func TestLoadPartialConfigurationRetainsRootedDefaults(t *testing.T) {
	path := pathWithContent(t, `schemaVersion = 1

[web]
listen = "127.0.0.1:8090"
`)
	loaded, err := Load(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Dir(filepath.Dir(path))
	if loaded.Runtime.ControlSocket != filepath.Join(root, "run/runtime.sock") ||
		loaded.Runtime.PIDFile != filepath.Join(root, "run/runtime.pid") {
		t.Fatalf("partial configuration did not retain rooted defaults: %#v", loaded)
	}
}

func TestLoadIgnoresRemovedLegacyOverrides(t *testing.T) {
	loaded, err := Load(pathWithContent(t, `schemaVersion = 1

[web]
listen = "127.0.0.1:8090"
`), []string{
		"ZENTAO_RUNTIME_ROOT=/srv/legacy-app",
		"ZENTAO_QUEUE_TOKEN=legacy-token",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Apps) != 0 {
		t.Fatalf("removed root override must not synthesize an application: %#v", loaded.Apps)
	}
	if loaded.Queue.BridgePort != Default().Queue.BridgePort {
		t.Fatalf("removed global queue token override changed queue settings: %#v", loaded.Queue)
	}
}

func TestLoadRejectsJSONConfiguration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime.toml")
	if err := os.WriteFile(path, []byte(`{"schemaVersion":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path, nil); err == nil {
		t.Fatal("expected legacy JSON configuration to be rejected")
	}
}

func TestLoadRejectsUnknownAndInvalidFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime.toml")
	content := "schemaVersion = 1\n[web]\nunknown = true\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path, nil)
	if err == nil || (!strings.Contains(err.Error(), "unknown field") && !strings.Contains(err.Error(), "missing in the target struct")) {
		t.Fatalf("expected unknown-field error, got %v", err)
	}

	content = "schemaVersion = 2\n[web]\nlisten = \"127.0.0.1:8080\"\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = Load(path, nil)
	if err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("expected schema error, got %v", err)
	}
}

func TestRestartRequired(t *testing.T) {
	current := Default()
	current.Runtime.NodeID = "node-generated"
	candidate := current
	candidate.Web.IdleTimeout *= 2
	if RestartRequired(current, candidate) {
		t.Fatal("timeout-only update must be hot reloadable")
	}
	unset := candidate
	unset.Runtime.NodeID = ""
	if !RestartRequired(current, unset) {
		t.Fatal("removing a configured nodeID must force restart")
	}
	current.Cluster.ReleaseID = "release-generated"
	candidate.Cluster.ReleaseID = current.Cluster.ReleaseID
	unsetRelease := candidate
	unsetRelease.Cluster.ReleaseID = ""
	if RestartRequired(current, unsetRelease) {
		t.Fatal("missing generated releaseID in candidate must not force restart")
	}
	threads := current
	threads.Web.Threads++
	if !RestartRequired(current, threads) {
		t.Fatal("thread count update must require restart")
	}
	jsonl := candidate
	jsonl.Observability.JSONLKeepDays = 14
	if !RestartRequired(current, jsonl) {
		t.Fatal("jsonl retention change must require restart")
	}
}

func TestLoadAppliesLogAndIdentitySettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime.toml")
	content := `schemaVersion = 1

[runtime]
controlSocket = "/run/zentao/runtime.sock"
pidFile = "/run/zentao/runtime.pid"
auditLog = "/var/log/zentao/audit.log"
logLevel = "debug"
logPath = "/var/log/zentao/runtime.log"
logMaxBytes = 1048576
logMaxBackups = 3
auditLogMaxBytes = 2097152
auditLogMaxBackups = 4
auditLogKeepDays = 14
nodeID = "node-a"

[web]
listen = "127.0.0.1:8080"`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	config, err := Load(path, []string{"ZENTAO_RUNTIME_NODE_ID=node-b"})
	if err != nil {
		t.Fatal(err)
	}
	if config.Runtime.AuditLog != "/var/log/zentao/audit.log" || config.Runtime.LogLevel != "debug" ||
		config.Runtime.LogMaxBytes != 1048576 || config.Runtime.LogMaxBackups != 3 ||
		config.Runtime.AuditLogMaxBytes != 2097152 || config.Runtime.AuditLogMaxBackups != 4 || config.Runtime.AuditLogKeepDays != 14 {
		t.Fatalf("log settings not loaded: %#v", config.Runtime)
	}
	if config.Runtime.NodeID != "node-b" {
		t.Fatalf("identity settings not applied: %#v", config.Runtime)
	}
}

func TestValidateRejectsInvalidIdentityAndRelativeLogPath(t *testing.T) {
	config := Default()
	config.Runtime.NodeID = "node with spaces"
	if err := config.Validate(); err == nil {
		t.Fatal("expected invalid nodeID to be rejected")
	}
	config.Runtime.NodeID = "node-a"
	config.Runtime.LogPath = "logs/runtime.log"
	if err := config.Validate(); err == nil {
		t.Fatal("expected relative logPath to be rejected")
	}
	config.Runtime.LogPath = "/var/log/zentao/runtime.log"
	config.Runtime.LogLevel = "trace"
	if err := config.Validate(); err == nil {
		t.Fatal("expected invalid logLevel to be rejected")
	}
	config.Runtime.LogLevel = "info"
	config.Web.AccessLog = "logs/access.log"
	if err := config.Validate(); err == nil {
		t.Fatal("expected relative accessLog to be rejected")
	}
}

func TestObservabilityBridgePortValidation(t *testing.T) {
	config := DefaultForRoot("/opt/zentao")
	config.Observability.Enabled = true
	config.Observability.BridgePort = 0
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "bridgePort") {
		t.Fatalf("invalid observability bridge port must be rejected, got %v", err)
	}
	config.Observability.BridgePort = 8082
	if err := config.Validate(); err != nil {
		t.Fatalf("valid observability bridge port must be accepted: %v", err)
	}
	loaded, err := Load(pathWithContent(t, "schemaVersion = 1\n"), []string{"ZENTAO_OBSERVABILITY_BRIDGE_PORT=9082"})
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Observability.BridgePort != 9082 {
		t.Fatalf("observability bridge port override not applied: %#v", loaded.Observability)
	}
}

func TestBridgePortsMustDiffer(t *testing.T) {
	config := DefaultForRoot("/opt/zentao")
	config.Queue.Enabled = true
	config.Observability.Enabled = true
	config.Observability.BridgePort = config.Queue.BridgePort
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "must be different") {
		t.Fatalf("colliding bridge ports must be rejected, got %v", err)
	}
	config.Observability.BridgePort = 8082
	config.Queue.BridgePort = 8080
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "web.listen") {
		t.Fatalf("bridge port colliding with the web listener must be rejected, got %v", err)
	}
}

func TestOLAPValidationAndEnvironment(t *testing.T) {
	config := DefaultForRoot("/opt/zentao")
	config.OLAP.Enabled = true
	if config.OLAP.BridgePort != 8049 {
		t.Fatalf("unexpected default OLAP bridge port: %d", config.OLAP.BridgePort)
	}
	if err := config.Validate(); err != nil {
		t.Fatalf("valid OLAP config must be accepted: %v", err)
	}

	config.OLAP.BridgePort = config.Queue.BridgePort
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "queue.bridgePort") {
		t.Fatalf("OLAP/queue bridge port collision must be rejected, got %v", err)
	}

	loaded, err := Load(pathWithContent(t, "schemaVersion = 1\n"), []string{
		"ZENTAO_OLAP_ENABLED=true",
		"ZENTAO_OLAP_BRIDGE_PORT=9083",
		"ZENTAO_OLAP_MAX_ROWS=2000",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.OLAP.Enabled || loaded.OLAP.BridgePort != 9083 || loaded.OLAP.MaxRows != 2000 {
		t.Fatalf("OLAP environment overrides not applied: %#v", loaded.OLAP)
	}
}

func TestClusterValidationAndEnvironment(t *testing.T) {
	config := DefaultForRoot("/opt/zentao")
	config.Cluster.ReleaseID = "release-1"
	config.Cluster.SecretKey = "0123456789abcdef"
	if err := config.Validate(); err != nil {
		t.Fatalf("valid cluster config must be accepted: %v", err)
	}

	config.Cluster.StaleTimeout = 2 * config.Cluster.HeartbeatInterval
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "staleTimeout") {
		t.Fatalf("short cluster stale timeout must be rejected, got %v", err)
	}

	config.Cluster.StaleTimeout = 10 * time.Minute
	config.Runtime.NodeID = strings.Repeat("a", 65)
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "runtime.nodeID") {
		t.Fatalf("oversized nodeID must be rejected, got %v", err)
	}

	loaded, err := Load(pathWithContent(t, "schemaVersion = 1\n"), []string{
		"ZENTAO_CLUSTER_RELEASE_ID=release-2",
		"ZENTAO_CLUSTER_SECRET_KEY=abcdef0123456789",
		"ZENTAO_CLUSTER_PROFILE_INTERVAL=7m",
		"ZENTAO_CLUSTER_STALE_TIMEOUT=12m",
		"ZENTAO_CLUSTER_REQUIRE_SHARED_DATA=false",
	})
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Cluster.ReleaseID != "release-2" ||
		loaded.Cluster.SecretKey != "abcdef0123456789" ||
		loaded.Cluster.ProfileInterval != 7*time.Minute ||
		loaded.Cluster.StaleTimeout != 12*time.Minute || loaded.Cluster.RequireSharedData {
		t.Fatalf("cluster environment overrides not applied: %#v", loaded.Cluster)
	}

	if _, err := Load(pathWithContent(t, "schemaVersion = 1\n[cluster]\nenabled = true\n"), nil); err == nil {
		t.Fatal("removed cluster.enabled field must be rejected as unknown")
	}
	if _, err := Load(pathWithContent(t, "schemaVersion = 1\n[cluster]\nbootstrap = true\n"), nil); err == nil {
		t.Fatal("removed cluster.bootstrap field must be rejected as unknown")
	}
	if _, err := Load(pathWithContent(t, "schemaVersion = 1\n[runtime]\nclusterID = \"legacy\"\n"), nil); err == nil {
		t.Fatal("removed runtime.clusterID field must be rejected as unknown")
	}
}

func TestRestartRequiredAllowsIdleTimeoutChange(t *testing.T) {
	current, err := Load(filepath.Join("..", "..", "tests", "fixtures", "runtime", "runtime.toml"), nil)
	if err != nil {
		t.Fatal(err)
	}
	candidate := current
	candidate.Web.IdleTimeout = current.Web.IdleTimeout + time.Second
	if RestartRequired(current, candidate) {
		t.Fatal("idleTimeout must be reloadable")
	}
}

func TestDefaultEnablesOLAP(t *testing.T) {
	if !Default().OLAP.Enabled {
		t.Fatal("OLAP capability must be enabled by default")
	}
}

func TestPreserveManagedAppStateKeepsRuntimeTokens(t *testing.T) {
	current := Config{Apps: []App{{
		ID: "zentao",
		Env: map[string]string{
			"EXPLICIT_VALUE":            "kept-in-candidate",
			"ZENTAO_QUEUE_TOKEN":        "allowed-token",
			"ZENTAO_OBSERVABILITY_URL":  "http://127.0.0.1:8082",
			"ZENTAO_OLAP_TOKEN":         "olap-token",
			"ZENTAO_PROCESS_BRIDGE_URL": "http://127.0.0.1:49152/internal/runtime/processes/v1",
			"ZENTAO_PROCESS_CALL_TOKEN": "process-token",
			"ZENTAO_UNRELATED_INTERNAL": "not-managed",
		},
		Queue: AppQueue{Token: "queue-token"},
	}}}
	candidate := Config{Apps: []App{{
		ID:  "zentao",
		Env: map[string]string{"EXPLICIT_VALUE": "kept-in-candidate"},
	}}}

	merged := PreserveManagedAppState(current, candidate)
	app := merged.Apps[0]
	if app.Queue.Token != "queue-token" {
		t.Fatalf("queue token = %q", app.Queue.Token)
	}
	if app.Env["ZENTAO_QUEUE_TOKEN"] != "allowed-token" ||
		app.Env["ZENTAO_OBSERVABILITY_URL"] != "http://127.0.0.1:8082" ||
		app.Env["ZENTAO_OLAP_TOKEN"] != "olap-token" ||
		app.Env["ZENTAO_PROCESS_CALL_TOKEN"] != "process-token" {
		t.Fatalf("managed env was not preserved: %#v", app.Env)
	}
	if _, ok := app.Env["ZENTAO_UNRELATED_INTERNAL"]; ok {
		t.Fatal("non-managed env must not be copied")
	}
	if app.Env["EXPLICIT_VALUE"] != "kept-in-candidate" {
		t.Fatal("candidate explicit env was overwritten")
	}
}

func TestRestartRequiredForApplicationProcessChanges(t *testing.T) {
	process := DefaultAppProcess()
	process.Name = "worker"
	process.Script = "service/worker.php"
	current := Default()
	current.Apps = []App{{
		ID:        "zentao",
		Path:      "/",
		Dir:       "/opt/zentao/apps/zentao",
		WebRoot:   "www",
		DataDir:   "/opt/zentao/data/apps/zentao",
		TmpDir:    "/opt/zentao/tmp-local/zentao",
		Enabled:   true,
		Processes: []AppProcess{process},
	}}
	candidate := current
	candidate.Apps = append([]App(nil), current.Apps...)
	candidate.Apps[0].Processes = append([]AppProcess(nil), current.Apps[0].Processes...)
	candidate.Apps[0].Processes[0].RequestTimeout = 9 * time.Second
	if !RestartRequired(current, candidate) {
		t.Fatal("resident process configuration changes must require a restart")
	}
}

func TestObservabilityBatchValidation(t *testing.T) {
	config := DefaultForRoot("/opt/zentao")
	config.Observability.Enabled = true
	config.Observability.MinBatchRows = -1
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "minimum batch") {
		t.Fatalf("negative minBatchRows must be rejected, got %v", err)
	}
	config.Observability.MinBatchRows = 1000
	config.Observability.MaxFlushInterval = 0
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "maxFlushInterval") {
		t.Fatalf("zero maxFlushInterval must be rejected, got %v", err)
	}
}

func TestQueueValidationAndEnvironmentOverride(t *testing.T) {
	config := Default()
	config.Queue.Enabled = true
	config.Queue.BridgePort = 0
	if err := config.Validate(); err == nil {
		t.Fatal("queue enabled with invalid bridge port must be rejected")
	}
	config.Queue.BridgePort = 8081
	config.Queue.Workers = nil
	if err := config.Validate(); err == nil {
		t.Fatal("queue enabled without workers must be rejected")
	}
	loaded, err := Load(pathWithContent(t, `schemaVersion = 1

[runtime]
controlSocket = "/run/zentao/runtime.sock"
pidFile = "/run/zentao/runtime.pid"

[web]
listen = "127.0.0.1:8080"

[queue]
enabled = true
bridgePort = 9081

[[queue.workers]]
name = "mail"
concurrency = 2
`), []string{"ZENTAO_QUEUE_BRIDGE_PORT=9082"})
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.Queue.Enabled || loaded.Queue.BridgePort != 9082 {
		t.Fatalf("queue settings not applied: %#v", loaded.Queue)
	}
}

func TestObservabilityValidation(t *testing.T) {
	config := Default()
	config.Observability.Enabled = true
	if err := config.Validate(); err == nil {
		t.Fatal("observability enabled without dataset root must be rejected")
	}
	config.Observability.DatasetRoot = "/opt/zentao/observability"
	config.Observability.SpoolPath = "spool/observability"
	if err := config.Validate(); err == nil {
		t.Fatal("relative spool path must be rejected")
	}
}

func TestObservabilityJSONLDefaultsAndValidation(t *testing.T) {
	config := Default()
	config.Observability.Enabled = true
	config.Observability.DatasetRoot = "/opt/zentao/observability"
	config.Observability.SpoolPath = "/opt/zentao/spool/observability"
	if config.Observability.JSONLConvertInterval != time.Hour || config.Observability.JSONLKeepDays != 7 {
		t.Fatalf("jsonl defaults not applied: %#v", config.Observability)
	}
	config.Observability.JSONLConvertSources = []string{"access", "cache"}
	if err := config.Validate(); err == nil {
		t.Fatal("unsupported jsonl source must be rejected")
	}
	loaded, err := Load(pathWithContent(t, `schemaVersion = 1

[runtime]
controlSocket = "/run/zentao/runtime.sock"
pidFile = "/run/zentao/runtime.pid"

[web]
listen = "127.0.0.1:8080"

[observability]
enabled = true
datasetRoot = "/opt/zentao/observability"
spoolPath = "/opt/zentao/spool/observability"
jsonlConvertInterval = "30m"
jsonlConvertSources = ["access"]
jsonlKeepDays = 3
`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Observability.JSONLConvertInterval != 30*time.Minute || loaded.Observability.JSONLKeepDays != 3 || len(loaded.Observability.JSONLConvertSources) != 1 {
		t.Fatalf("jsonl settings not loaded: %#v", loaded.Observability)
	}
}

func pathWithContent(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "runtime.toml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadPHPErrorLogRotationOptions(t *testing.T) {
	loaded, err := Load(pathWithContent(t, "schemaVersion = 1\n\n[runtime]\nphpErrorLogMaxBytes = 1024\nphpErrorLogMaxBackups = 2\n"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Runtime.PHPErrorLogMaxBytes != 1024 || loaded.Runtime.PHPErrorLogMaxBackups != 2 {
		t.Fatalf("php error log settings not loaded: %#v", loaded.Runtime)
	}

	defaults := Default()
	if defaults.Runtime.PHPErrorLogMaxBytes != 16*1024*1024 || defaults.Runtime.PHPErrorLogMaxBackups != 5 {
		t.Fatalf("unexpected php error log defaults: %#v", defaults.Runtime)
	}
}

func TestLoadRejectsNegativePHPErrorLogRotationOptions(t *testing.T) {
	if _, err := Load(pathWithContent(t, "schemaVersion = 1\n\n[runtime]\nphpErrorLogMaxBytes = -1\n"), nil); err == nil {
		t.Fatal("negative phpErrorLogMaxBytes must be rejected")
	}
}
