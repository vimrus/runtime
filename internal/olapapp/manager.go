package olapapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/gofrs/flock"
	"github.com/vimrus/runtime/internal/control"
)

const managerControlTimeout = 60 * time.Second

// ManagerStatus is the private manager control response.
type ManagerStatus struct {
	Running    bool          `json:"running"`
	PID        int           `json:"pid"`
	Control    string        `json:"control"`
	StartedAt  time.Time     `json:"startedAt"`
	Generation uint64        `json:"generation"`
	Service    ServiceStatus `json:"service"`
	Queue      QueueStatus   `json:"queue"`
}

type applyPayload struct {
	Port       int         `json:"port"`
	DataRoot   string      `json:"dataRoot"`
	Queue      QueueConfig `json:"queue"`
	Generation uint64      `json:"generation,omitempty"`
}

// Manager exposes the local sidecar supervisor over the Runtime control
// protocol. PHP talks to it through the olap CLI and never manages a PID.
type Manager struct {
	supervisor ServiceSupervisor
	paths      ManagerPaths
	startedAt  time.Time
	stop       chan struct{}
	stopOnce   sync.Once
}

// NewManager creates a private local manager facade.
func NewManager(supervisor ServiceSupervisor, paths ManagerPaths, startedAt time.Time) *Manager {
	return &Manager{
		supervisor: supervisor,
		paths:      paths,
		startedAt:  startedAt.UTC(),
		stop:       make(chan struct{}),
	}
}

// Done closes when a control request requests manager shutdown.
func (m *Manager) Done() <-chan struct{} {
	return m.stop
}

// HandleControl implements the private Runtime control protocol.
func (m *Manager) HandleControl(ctx context.Context, request control.Request) control.Response {
	switch request.Operation {
	case "status":
		return control.Success(m.Status(ctx))
	case "apply":
		var payload applyPayload
		if err := json.Unmarshal(request.Payload, &payload); err != nil {
			return control.Failure("invalid_request", "invalid zentao-daemon apply payload")
		}
		status, err := m.supervisor.Apply(ctx, ServiceConfig{Port: payload.Port, DataRoot: payload.DataRoot, Queue: payload.Queue}, payload.Generation)
		if err != nil {
			return control.Failure("apply_failed", err.Error())
		}
		return control.Success(m.status(ctx, status))
	case "restart-queue":
		status, err := m.supervisor.RestartQueue(ctx)
		if err != nil {
			return control.Failure("restart_queue_failed", err.Error())
		}
		return control.Success(m.status(ctx, status))
	case "shutdown":
		status := m.Status(ctx)
		m.stopOnce.Do(func() {
			go func() {
				time.Sleep(100 * time.Millisecond)
				close(m.stop)
			}()
		})
		return control.Success(status)
	default:
		return control.Failure("unknown_operation", "unsupported zentao-daemon manager operation")
	}
}

// Status returns the manager and child state.
func (m *Manager) Status(ctx context.Context) ManagerStatus {
	service := m.supervisor.Status(ctx)
	return m.status(ctx, service)
}

func (m *Manager) status(ctx context.Context, service ServiceStatus) ManagerStatus {
	return ManagerStatus{
		Running:    true,
		PID:        os.Getpid(),
		Control:    m.paths.Control,
		StartedAt:  m.startedAt,
		Generation: service.Generation,
		Service:    service,
		Queue:      service.Queue,
	}
}

// RunManager owns the manager singleton and control endpoint until stop or
// signal cancellation.
func RunManager(ctx context.Context, executable string, paths ManagerPaths, output io.Writer) error {
	if err := ensureManagerStateDir(paths); err != nil {
		return err
	}
	lock := flock.New(paths.Lock)
	locked, err := lock.TryLock()
	if err != nil {
		return fmt.Errorf("acquire zentao-daemon manager lock: %w", err)
	}
	if !locked {
		return errors.New("a zentao-daemon manager is already running for this installation")
	}
	defer lock.Unlock()

	logger := slog.New(slog.NewTextHandler(output, nil))
	supervisor := NewChildSupervisor(executable, output)
	manager := NewManager(supervisor, paths, time.Now())
	server, err := control.ListenWithOptions(paths.Control, manager, control.Options{RequestTimeout: managerControlTimeout})
	if err != nil {
		return err
	}
	defer server.Close()

	logger.Info("zentao-daemon manager started", "control", paths.Control, "pid", os.Getpid())
	select {
	case <-ctx.Done():
	case <-manager.Done():
	}

	stopCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	stopErr := supervisor.Stop(stopCtx)
	logger.Info("zentao-daemon manager stopped", "error", stopErr)
	return stopErr
}
