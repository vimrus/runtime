package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/vimrus/runtime/internal/olap"
	"github.com/vimrus/runtime/internal/olapapp"
)

var version = "1.0.0"

const defaultPort = 8049

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "zentao-daemon:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return ensureCommand(args)
	}

	switch args[0] {
	case "help", "--help", "-h":
		printUsage()
		return nil
	case "manager":
		return managerCommand(args[1:])
	case "ensure":
		return ensureCommand(args[1:])
	case "status":
		return managerStatusCommand(args[1:])
	case "restart-queue":
		return managerRestartQueueCommand(args[1:])
	case "stop":
		return managerStopCommand(args[1:])
	case "olap":
		return olapCommand(args[1:])
	case "version":
		fmt.Println(version)
		return nil
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func printUsage() {
	fmt.Fprintln(os.Stdout, `Usage:
  zentao-daemon ensure [options]   start or update OLAP and queue services
  zentao-daemon status             show the local manager status
  zentao-daemon restart-queue      restart the scheduler and consumers
  zentao-daemon stop               stop all managed services
  zentao-daemon olap serve         run the internal OLAP service
  zentao-daemon olap status        show persisted OLAP runtime state
  zentao-daemon olap cleanup       clean unreferenced OLAP data
  zentao-daemon version            print the program version`)
}

func olapCommand(args []string) error {
	if len(args) == 0 {
		return errors.New("olap command is required")
	}
	switch args[0] {
	case "serve":
		return serve(args[1:])
	case "status":
		return statusCommand(args[1:])
	case "cleanup":
		return cleanupCommand(args[1:])
	default:
		return fmt.Errorf("unknown olap command %q", args[0])
	}
}

func managerCommand(args []string) error {
	flags := flag.NewFlagSet("zentao-daemon manager", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	controlPath := flags.String("control", "", "private manager control endpoint")
	logFile := flags.String("log-file", "", "manager log file")
	if err := flags.Parse(args); err != nil {
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	paths, err := resolveManagerPaths(executable, *controlPath)
	if err != nil {
		return err
	}

	output := os.Stderr
	var file *os.File
	if *logFile != "" {
		file, err = os.OpenFile(*logFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return fmt.Errorf("open manager log: %w", err)
		}
		defer file.Close()
		output = file
	}

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	return olapapp.RunManager(ctx, executable, paths, output)
}

func ensureCommand(args []string) error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	options, err := parseEnsureArgs(args, executable)
	if err != nil {
		return err
	}
	paths, err := resolveManagerPaths(executable, options.controlPath)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	status, err := olapapp.ApplyServiceConfig(ctx, executable, paths, olapapp.ServiceConfig{
		Port:     options.port,
		DataRoot: options.dataRoot,
		Queue:    options.queue,
	})
	if err != nil {
		return err
	}
	return encodeJSON(status)
}

type ensureOptions struct {
	port        int
	dataRoot    string
	controlPath string
	queue       olapapp.QueueConfig
}

func parseEnsureArgs(args []string, executable string) (ensureOptions, error) {
	defaultDataRoot, err := defaultDataRoot(executable)
	if err != nil {
		return ensureOptions{}, err
	}
	flags := flag.NewFlagSet("zentao-daemon ensure", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	controlPath := flags.String("control", "", "private manager control endpoint")
	port := flags.Int("port", defaultPort, "sidecar loopback port")
	dataRoot := flags.String("data-root", defaultDataRoot, "OLAP dataset, staging, and token root")
	queueEnabled := flags.Bool("queue-enabled", true, "run the PHP durable queue scheduler and consumers")
	queueWorkers := flags.Int("queue-workers", 4, "number of durable queue consumer processes")
	queueSleep := flags.Int("queue-sleep", 5, "durable queue scheduler/consumer sleep seconds")
	appRoot := flags.String("app-root", defaultAppRoot(executable), "ZenTao application root")
	phpBinary := flags.String("php-binary", defaultPHPBinary(), "PHP CLI executable")
	if err := flags.Parse(args); err != nil {
		return ensureOptions{}, err
	}
	if *port < 1 || *port > 65535 || *dataRoot == "" {
		return ensureOptions{}, errors.New("--port and --data-root must be valid")
	}
	queue := olapapp.QueueConfig{
		Enabled:      *queueEnabled,
		AppRoot:      *appRoot,
		PHPBinary:    *phpBinary,
		Workers:      *queueWorkers,
		SleepSeconds: *queueSleep,
	}
	queue, err = olapapp.NormalizeQueueConfig(queue)
	if err != nil {
		return ensureOptions{}, err
	}
	return ensureOptions{port: *port, dataRoot: *dataRoot, controlPath: *controlPath, queue: queue}, nil
}

func defaultDataRoot(executable string) (string, error) {
	if runtimeDataRoot := strings.TrimSpace(os.Getenv("ZT_DATA_ROOT")); runtimeDataRoot != "" {
		root, err := filepath.Abs(filepath.Join(runtimeDataRoot, "olap"))
		if err != nil {
			return "", fmt.Errorf("resolve ZT_DATA_ROOT: %w", err)
		}
		return root, nil
	}

	appRoot := filepath.Dir(filepath.Dir(executable))
	root, err := filepath.Abs(filepath.Join(appRoot, "tmp", "olap"))
	if err != nil {
		return "", fmt.Errorf("resolve default OLAP data root: %w", err)
	}
	return root, nil
}

func defaultAppRoot(executable string) string {
	return filepath.Dir(filepath.Dir(executable))
}

func defaultPHPBinary() string {
	if configured := strings.TrimSpace(os.Getenv("ZENTAO_PHP_CLI")); configured != "" {
		return configured
	}
	name := "php"
	if filepath.Ext(os.Args[0]) == ".exe" {
		name = "php.exe"
	}
	return name
}

func managerStatusCommand(args []string) error {
	flags := flag.NewFlagSet("zentao-daemon status", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	controlPath := flags.String("control", "", "private manager control endpoint")
	if err := flags.Parse(args); err != nil {
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	paths, err := resolveManagerPaths(executable, *controlPath)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	status, err := olapapp.GetManagerStatus(ctx, paths)
	if err != nil {
		return err
	}
	return encodeJSON(status)
}

func managerRestartQueueCommand(args []string) error {
	flags := flag.NewFlagSet("zentao-daemon restart-queue", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	controlPath := flags.String("control", "", "private manager control endpoint")
	if err := flags.Parse(args); err != nil {
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	paths, err := resolveManagerPaths(executable, *controlPath)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	status, err := olapapp.RestartQueue(ctx, paths)
	if err != nil {
		return err
	}
	return encodeJSON(status)
}

func managerStopCommand(args []string) error {
	flags := flag.NewFlagSet("zentao-daemon stop", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	controlPath := flags.String("control", "", "private manager control endpoint")
	if err := flags.Parse(args); err != nil {
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	paths, err := resolveManagerPaths(executable, *controlPath)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	status, err := olapapp.StopManager(ctx, paths)
	if err != nil {
		return err
	}
	return encodeJSON(status)
}

func resolveManagerPaths(executable, controlPath string) (olapapp.ManagerPaths, error) {
	if controlPath == "" {
		return olapapp.DefaultManagerPaths(executable)
	}
	return olapapp.ManagerPathsForControl(controlPath), nil
}

func encodeJSON(value any) error {
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

type dependencies struct {
	options   olapapp.Options
	publisher *olap.Publisher
	query     *olap.DuckDBQueryEngine
}

func loadDependencies(port int, dataRoot string) (*dependencies, error) {
	options, err := olapapp.NewOptions(port, dataRoot)
	if err != nil {
		return nil, err
	}
	if err := options.EnsureToken(); err != nil {
		return nil, err
	}
	if !olap.DuckDBSupported() {
		return nil, errors.New("DuckDB support is not compiled in; build with -tags duckdb")
	}
	writer, err := olap.NewDuckDBWriter(options.OLAP.Threads, options.OLAP.MemoryLimit)
	if err != nil {
		return nil, fmt.Errorf("initialize DuckDB writer: %w", err)
	}
	publisher, err := olap.NewPublisher(olap.PublisherConfig{
		DatasetRoot: options.DatasetRoot,
		StagingRoot: options.StagingRoot,
	}, writer)
	if err != nil {
		return nil, fmt.Errorf("initialize OLAP publisher: %w", err)
	}
	queryEngine, err := olap.NewDuckDBQueryEngine(
		options.OLAP.Threads,
		options.OLAP.MemoryLimit,
		options.OLAP.QueryTimeout,
		options.OLAP.MaxRows,
		options.OLAP.MaxConcurrentQueries,
	)
	if err != nil {
		return nil, fmt.Errorf("initialize DuckDB query engine: %w", err)
	}
	return &dependencies{
		options:   options,
		publisher: publisher,
		query:     queryEngine,
	}, nil
}

func parseServeArgs(args []string) (int, string, error) {
	flags := flag.NewFlagSet("zentao-daemon olap serve", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	port := flags.Int("port", 0, "loopback HTTP port")
	dataRoot := flags.String("data-root", "", "OLAP dataset, staging, and token root")
	if err := flags.Parse(args); err != nil {
		return 0, "", err
	}
	if *port == 0 || *dataRoot == "" {
		return 0, "", errors.New("--port and --data-root are required")
	}
	return *port, *dataRoot, nil
}

func parseCleanupArgs(args []string) (string, error) {
	flags := flag.NewFlagSet("zentao-daemon olap cleanup", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	dataRoot := flags.String("data-root", "", "OLAP dataset, staging, and token root")
	if err := flags.Parse(args); err != nil {
		return "", err
	}
	if *dataRoot == "" {
		return "", errors.New("--data-root is required")
	}
	return *dataRoot, nil
}

func parseStatusArgs(args []string) (string, error) {
	flags := flag.NewFlagSet("zentao-daemon olap status", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	dataRoot := flags.String("data-root", "", "OLAP dataset, staging, and token root")
	jsonOutput := flags.Bool("json", false, "write JSON output")
	if err := flags.Parse(args); err != nil {
		return "", err
	}
	if *dataRoot == "" || !*jsonOutput {
		return "", errors.New("--data-root and --json are required")
	}
	return *dataRoot, nil
}

func serve(args []string) error {
	port, dataRoot, err := parseServeArgs(args)
	if err != nil {
		return err
	}
	deps, err := loadDependencies(port, dataRoot)
	if err != nil {
		return err
	}

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	runtimeLock, acquired, err := deps.options.AcquireRuntimeLock()
	if err != nil {
		return fmt.Errorf("acquire runtime lock: %w", err)
	}
	if !acquired {
		return errors.New("an OLAP sidecar is already running for this node")
	}
	defer runtimeLock.Unlock()
	startedAt := time.Now()
	if err := deps.options.WriteRuntimeState(version, startedAt); err != nil {
		return err
	}
	defer deps.options.RemoveRuntimeState()

	handler, err := olapapp.NewServer(deps.options, deps.query, deps.publisher, version, startedAt)
	if err != nil {
		return err
	}
	server := &http.Server{
		Addr:              deps.options.Listen,
		Handler:           handler.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	go cleanupLoop(ctx, deps, slog.Default())
	go func() {
		<-ctx.Done()
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer shutdownCancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			slog.Error("shutdown OLAP sidecar", "error", err)
		}
	}()

	slog.Info("OLAP Parquet sidecar listening", "address", deps.options.Listen, "dataRoot", deps.options.DataRoot)
	err = server.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func statusCommand(args []string) error {
	dataRoot, err := parseStatusArgs(args)
	if err != nil {
		return err
	}
	options, err := olapapp.NewOptions(defaultPort, dataRoot)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(options.RuntimeStatus(version))
}

func cleanupCommand(args []string) error {
	dataRoot, err := parseCleanupArgs(args)
	if err != nil {
		return err
	}
	deps, err := loadDependencies(defaultPort, dataRoot)
	if err != nil {
		return err
	}
	result, err := deps.publisher.Cleanup(time.Now(), deps.options.OLAP.CleanupGrace)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(result)
}

func cleanupLoop(ctx context.Context, deps *dependencies, logger *slog.Logger) {
	ticker := time.NewTicker(deps.options.OLAP.CleanupInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			result, err := deps.publisher.Cleanup(now, deps.options.OLAP.CleanupGrace)
			if err != nil {
				logger.Warn("OLAP cleanup failed", "error", err)
				continue
			}
			logger.Info("OLAP cleanup completed",
				"removedParts", result.RemovedParts,
				"removedTemp", result.RemovedTemp,
				"removedBytes", result.RemovedBytes,
			)
		}
	}
}
