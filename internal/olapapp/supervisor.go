package olapapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// ServiceConfig is the desired background-daemon configuration sent by PHP.
type ServiceConfig struct {
	Port     int         `json:"port"`
	DataRoot string      `json:"dataRoot"`
	Queue    QueueConfig `json:"queue"`
}

// ServiceStatus describes the OLAP child and the queue runner group.
type ServiceStatus struct {
	Running    bool        `json:"running"`
	Healthy    bool        `json:"healthy"`
	PID        int         `json:"pid,omitempty"`
	Port       int         `json:"port"`
	DataRoot   string      `json:"dataRoot"`
	Generation uint64      `json:"generation"`
	Restarts   uint64      `json:"restarts"`
	StartedAt  *time.Time  `json:"startedAt,omitempty"`
	LastError  string      `json:"lastError,omitempty"`
	Queue      QueueStatus `json:"queue"`
}

// ServiceSupervisor applies and reports all manager-owned background services.
type ServiceSupervisor interface {
	Apply(context.Context, ServiceConfig, uint64) (ServiceStatus, error)
	RestartQueue(context.Context) (ServiceStatus, error)
	Status(context.Context) ServiceStatus
	Stop(context.Context) error
}

// ChildSupervisor owns the OLAP child and durable queue runner group.
type ChildSupervisor struct {
	mu             sync.Mutex
	executable     string
	output         io.Writer
	startTimeout   time.Duration
	stopTimeout    time.Duration
	commandFactory func(ServiceConfig) (*exec.Cmd, error)
	healthCheck    func(context.Context, ServiceConfig, int) bool
	current        *managedChild
	queue          *QueueSupervisor
	active         ServiceConfig
	generation     uint64
	restarts       uint64
	lastError      string
	closed         bool
}

type managedChild struct {
	cmd       *exec.Cmd
	config    ServiceConfig
	startedAt time.Time
	done      chan struct{}
	stopping  atomic.Bool
	errMu     sync.Mutex
	waitErr   error
	release   func()
}

// NewChildSupervisor creates the manager-owned background services.
func NewChildSupervisor(executable string, output io.Writer) *ChildSupervisor {
	supervisor := &ChildSupervisor{
		executable:   executable,
		output:       output,
		startTimeout: 20 * time.Second,
		stopTimeout:  10 * time.Second,
		healthCheck:  checkSidecarHealth,
	}
	supervisor.queue = NewQueueSupervisor(output)
	supervisor.commandFactory = supervisor.serveCommand
	return supervisor
}

func (s *ChildSupervisor) serveCommand(config ServiceConfig) (*exec.Cmd, error) {
	if s.executable == "" {
		return nil, errors.New("zentao-daemon executable is required")
	}
	command := exec.Command(
		s.executable,
		"olap", "serve",
		"--port", strconv.Itoa(config.Port),
		"--data-root", config.DataRoot,
	)
	command.Stdout = s.output
	command.Stderr = s.output
	configureManagedChild(command)
	configureManagedChildExtra(command)
	return command, nil
}

// Apply starts replacement services and keeps the previous configuration when
// the replacement fails to become healthy.
func (s *ChildSupervisor) Apply(ctx context.Context, requested ServiceConfig, generation uint64) (ServiceStatus, error) {
	config, err := NormalizeServiceConfig(requested)
	if err != nil {
		return s.Status(ctx), err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return s.statusLocked(ctx), errors.New("zentao-daemon manager is stopping")
	}

	if s.active == config && s.current != nil {
		if !s.queue.Status().Healthy {
			if _, err := s.queue.Apply(ctx, config.Queue); err != nil {
				s.lastError = err.Error()
				return s.statusLocked(ctx), err
			}
		}
		if s.healthLocked(ctx, s.current) {
			s.lastError = ""
			if generation > s.generation {
				s.generation = generation
			}
			return s.statusLocked(ctx), nil
		}
		if err := s.stopLocked(ctx, s.current); err != nil {
			s.lastError = err.Error()
			return s.statusLocked(ctx), err
		}
		s.current = nil
	}

	previous := s.active
	if _, err := s.queue.Apply(ctx, config.Queue); err != nil {
		s.lastError = err.Error()
		return s.statusLocked(ctx), err
	}
	if s.current != nil {
		if err := s.stopLocked(ctx, s.current); err != nil {
			s.lastError = err.Error()
			return s.statusLocked(ctx), err
		}
		s.current = nil
	}

	if _, err := s.startLocked(ctx, config); err != nil {
		s.lastError = err.Error()
		if _, rollbackErr := s.queue.Apply(context.Background(), previous.Queue); rollbackErr != nil {
			s.lastError = fmt.Sprintf("%s; queue rollback failed: %v", s.lastError, rollbackErr)
		}
		if previous.DataRoot != "" {
			if _, rollbackErr := s.startLocked(context.Background(), previous); rollbackErr != nil {
				s.lastError = fmt.Sprintf("%s; rollback failed: %v", s.lastError, rollbackErr)
			}
		}
		return s.statusLocked(context.Background()), err
	}

	s.active = config
	if generation > s.generation {
		s.generation = generation
	} else {
		s.generation++
	}
	s.lastError = ""
	return s.statusLocked(ctx), nil
}

// RestartQueue replaces the durable queue runner group without restarting the
// OLAP sidecar.
func (s *ChildSupervisor) RestartQueue(ctx context.Context) (ServiceStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return s.statusLocked(ctx), errors.New("zentao-daemon manager is stopping")
	}
	if !s.active.Queue.Enabled {
		return s.statusLocked(ctx), errors.New("durable queue is disabled")
	}

	config := s.active.Queue
	if _, err := s.queue.Apply(ctx, QueueConfig{Enabled: false}); err != nil {
		s.lastError = err.Error()
		return s.statusLocked(ctx), err
	}
	if _, err := s.queue.Apply(ctx, config); err != nil {
		s.lastError = err.Error()
		return s.statusLocked(ctx), err
	}

	return s.statusLocked(ctx), nil
}

func (s *ChildSupervisor) startLocked(ctx context.Context, config ServiceConfig) (*managedChild, error) {
	command, err := s.commandFactory(config)
	if err != nil {
		return nil, err
	}
	if err := command.Start(); err != nil {
		return nil, fmt.Errorf("start OLAP service: %w", err)
	}
	release, err := afterManagedChildStart(command)
	if err != nil {
		_ = command.Process.Kill()
		_ = command.Wait()
		return nil, fmt.Errorf("attach OLAP service lifecycle: %w", err)
	}
	child := &managedChild{
		cmd:       command,
		config:    config,
		startedAt: time.Now().UTC(),
		done:      make(chan struct{}),
		release:   release,
	}
	child.stopping.Store(true)
	s.current = child
	go s.waitChild(child)

	readyCtx, cancel := context.WithTimeout(ctx, s.startTimeout)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if child.exited() {
			s.current = nil
			return nil, fmt.Errorf("OLAP service exited before becoming healthy: %v", child.Error())
		}
		if s.healthCheck(readyCtx, config, command.Process.Pid) {
			child.stopping.Store(false)
			return child, nil
		}
		select {
		case <-readyCtx.Done():
			child.stopping.Store(true)
			stopErr := s.stopLocked(context.Background(), child)
			s.current = nil
			if stopErr != nil {
				return nil, fmt.Errorf("OLAP service readiness timeout: %w", stopErr)
			}
			return nil, errors.New("OLAP service readiness timeout")
		case <-ticker.C:
		}
	}
}

func (s *ChildSupervisor) waitChild(child *managedChild) {
	err := child.cmd.Wait()
	if child.release != nil {
		child.release()
	}
	child.errMu.Lock()
	child.waitErr = err
	child.errMu.Unlock()
	close(child.done)

	s.mu.Lock()
	if s.current != child {
		s.mu.Unlock()
		return
	}
	s.current = nil
	unexpected := !child.stopping.Load() && !s.closed
	config := s.active
	if unexpected {
		s.lastError = "OLAP service exited unexpectedly"
		if err != nil {
			s.lastError += ": " + err.Error()
		}
	}
	s.mu.Unlock()

	if unexpected {
		go s.restart(config)
	}
}

func (s *ChildSupervisor) restart(config ServiceConfig) {
	delay := 500 * time.Millisecond
	for attempt := 0; attempt < 6; attempt++ {
		time.Sleep(delay)
		s.mu.Lock()
		if s.closed || s.current != nil || s.active != config {
			s.mu.Unlock()
			return
		}
		if _, err := s.startLocked(context.Background(), config); err != nil {
			s.lastError = fmt.Sprintf("restart OLAP service: %v", err)
			s.mu.Unlock()
			if delay < 5*time.Second {
				delay *= 2
			}
			continue
		}
		s.restarts++
		s.lastError = ""
		s.mu.Unlock()
		return
	}
}

func (s *ChildSupervisor) stopLocked(ctx context.Context, child *managedChild) error {
	if child == nil || child.exited() {
		return nil
	}
	child.stopping.Store(true)
	if err := terminateManagedProcess(child.cmd.Process); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return fmt.Errorf("stop OLAP service: %w", err)
	}

	timeout := s.stopTimeout
	if deadline, ok := ctx.Deadline(); ok {
		remaining := time.Until(deadline)
		if remaining > 0 && remaining < timeout {
			timeout = remaining
		}
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-child.done:
		return nil
	case <-ctx.Done():
		killManagedProcess(child.cmd.Process)
		<-child.done
		return ctx.Err()
	case <-timer.C:
		killManagedProcess(child.cmd.Process)
		<-child.done
		return errors.New("OLAP service stop timeout")
	}
}

// Status returns a point-in-time view of the manager-owned child.
func (s *ChildSupervisor) Status(ctx context.Context) ServiceStatus {
	s.mu.Lock()
	status := s.statusLocked(ctx)
	s.mu.Unlock()
	return status
}

func (s *ChildSupervisor) statusLocked(ctx context.Context) ServiceStatus {
	status := ServiceStatus{
		Port:       s.active.Port,
		DataRoot:   s.active.DataRoot,
		Generation: s.generation,
		Restarts:   s.restarts,
		LastError:  s.lastError,
	}
	status.Queue = s.queue.Status()
	if s.current == nil {
		return status
	}
	status.Running = true
	status.PID = s.current.cmd.Process.Pid
	status.Port = s.current.config.Port
	status.DataRoot = s.current.config.DataRoot
	startedAt := s.current.startedAt
	status.StartedAt = &startedAt
	status.Healthy = s.healthLocked(ctx, s.current)
	return status
}

func (s *ChildSupervisor) healthLocked(ctx context.Context, child *managedChild) bool {
	if child == nil || child.exited() {
		return false
	}
	checkCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return s.healthCheck(checkCtx, child.config, child.cmd.Process.Pid)
}

// Stop terminates the child and prevents automatic restart.
func (s *ChildSupervisor) Stop(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	queueErr := s.queue.Stop(ctx)
	if s.current == nil {
		return queueErr
	}
	err := s.stopLocked(ctx, s.current)
	s.current = nil
	if err == nil {
		return queueErr
	}
	return err
}

// NormalizeServiceConfig validates and canonicalizes a desired configuration.
func NormalizeServiceConfig(config ServiceConfig) (ServiceConfig, error) {
	options, err := NewOptions(config.Port, config.DataRoot)
	if err != nil {
		return ServiceConfig{}, err
	}
	queue, err := NormalizeQueueConfig(config.Queue)
	if err != nil {
		return ServiceConfig{}, err
	}
	return ServiceConfig{Port: listenPortOrZero(options.Listen), DataRoot: options.DataRoot, Queue: queue}, nil
}

func (c *managedChild) exited() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

func (c *managedChild) Error() error {
	c.errMu.Lock()
	defer c.errMu.Unlock()
	return c.waitErr
}

func checkSidecarHealth(ctx context.Context, config ServiceConfig, pid int) bool {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/healthz", config.Port), nil)
	if err != nil {
		return false
	}
	client := http.Client{Timeout: 2 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return false
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return false
	}

	var health struct {
		Status string `json:"status"`
		NodeID string `json:"nodeID"`
		Port   int    `json:"port"`
		PID    int    `json:"pid"`
	}
	decoder := json.NewDecoder(io.LimitReader(response.Body, 4096))
	if err := decoder.Decode(&health); err != nil {
		return false
	}
	return health.Status == "ok" &&
		health.NodeID == runtimeNodeID() &&
		health.Port == config.Port &&
		health.PID == pid
}
