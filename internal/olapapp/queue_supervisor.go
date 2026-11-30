package olapapp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultQueueWorkers = 4
	defaultQueueSleep   = 5
)

// QueueConfig describes the PHP durable queue runners owned by the daemon.
type QueueConfig struct {
	Enabled      bool   `json:"enabled"`
	AppRoot      string `json:"appRoot"`
	PHPBinary    string `json:"phpBinary"`
	Workers      int    `json:"workers"`
	SleepSeconds int    `json:"sleepSeconds"`
}

// QueueStatus reports the durable queue runner group.
type QueueStatus struct {
	Enabled   bool       `json:"enabled"`
	Running   bool       `json:"running"`
	Healthy   bool       `json:"healthy"`
	Workers   int        `json:"workers"`
	Processes int        `json:"processes"`
	PIDs      []int      `json:"pids,omitempty"`
	Restarts  uint64     `json:"restarts"`
	StartedAt *time.Time `json:"startedAt,omitempty"`
	LastError string     `json:"lastError,omitempty"`
}

type managedQueueChild struct {
	cmd      *exec.Cmd
	done     chan struct{}
	stopping bool
	release  func()
	errMu    sync.Mutex
	waitErr  error
}

// QueueSupervisor owns the configured group of durable queue runner processes.
type QueueSupervisor struct {
	mu             sync.Mutex
	output         io.Writer
	commandFactory func(QueueConfig, int) (*exec.Cmd, error)
	active         QueueConfig
	children       []*managedQueueChild
	startedAt      *time.Time
	restarts       uint64
	lastError      string
	runID          uint64
	restarting     bool
	closed         bool
	startTimeout   time.Duration
	stopTimeout    time.Duration
}

// NewQueueSupervisor creates the manager-owned PHP durable queue group.
func NewQueueSupervisor(output io.Writer) *QueueSupervisor {
	supervisor := &QueueSupervisor{
		output:       output,
		startTimeout: time.Second,
		stopTimeout:  10 * time.Second,
	}
	supervisor.commandFactory = supervisor.runnerCommand
	return supervisor
}

func (s *QueueSupervisor) runnerCommand(config QueueConfig, index int) (*exec.Cmd, error) {
	runner := filepath.Join(config.AppRoot, "bin", "php", "cron-runner.php")
	if _, err := os.Stat(runner); err != nil {
		return nil, fmt.Errorf("find durable queue runner: %w", err)
	}
	role := "scheduler"
	workerIndex := 0
	if index > 0 {
		role = "consumer"
		workerIndex = index - 1
	}
	command := exec.Command(
		config.PHPBinary,
		runner,
		"--roles="+role,
		"--sleep="+strconv.Itoa(config.SleepSeconds),
	)
	command.Dir = config.AppRoot
	command.Env = append(os.Environ(), "ZENTAO_DAEMON_QUEUE_WORKER="+strconv.Itoa(workerIndex))
	command.Stdout = s.output
	command.Stderr = s.output
	configureManagedChild(command)
	configureManagedChildExtra(command)
	return command, nil
}

// NormalizeQueueConfig validates and canonicalizes queue settings.
func NormalizeQueueConfig(config QueueConfig) (QueueConfig, error) {
	if !config.Enabled {
		config.AppRoot = ""
		config.PHPBinary = ""
		config.Workers = 0
		config.SleepSeconds = 0
		return config, nil
	}

	appRoot := strings.TrimSpace(config.AppRoot)
	if appRoot == "" {
		return QueueConfig{}, errors.New("queue app root is required")
	}
	absoluteRoot, err := filepath.Abs(filepath.Clean(appRoot))
	if err != nil {
		return QueueConfig{}, fmt.Errorf("resolve queue app root: %w", err)
	}
	phpBinary := strings.TrimSpace(config.PHPBinary)
	if phpBinary == "" {
		return QueueConfig{}, errors.New("queue PHP binary is required")
	}
	if config.Workers <= 0 {
		config.Workers = defaultQueueWorkers
	}
	if config.Workers > 16 {
		config.Workers = 16
	}
	if config.SleepSeconds <= 0 {
		config.SleepSeconds = defaultQueueSleep
	}
	if config.SleepSeconds > 60 {
		config.SleepSeconds = 60
	}
	config.AppRoot = absoluteRoot
	config.PHPBinary = phpBinary
	return config, nil
}

// Apply starts or replaces the queue runner group.
func (s *QueueSupervisor) Apply(ctx context.Context, requested QueueConfig) (QueueStatus, error) {
	config, err := NormalizeQueueConfig(requested)
	if err != nil {
		return s.Status(), err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return s.statusLocked(), errors.New("zentao-daemon manager is stopping")
	}
	if s.active == config && s.healthyLocked() {
		s.lastError = ""
		return s.statusLocked(), nil
	}

	previous := s.active
	if err := s.stopLocked(ctx); err != nil {
		s.lastError = err.Error()
		return s.statusLocked(), err
	}
	s.active = config
	if !config.Enabled {
		s.lastError = ""
		return s.statusLocked(), nil
	}

	if err := s.startLocked(ctx, config); err != nil {
		s.lastError = err.Error()
		s.active = QueueConfig{}
		if previous.Enabled {
			if rollbackErr := s.startLocked(context.Background(), previous); rollbackErr != nil {
				s.lastError = fmt.Sprintf("%s; rollback failed: %v", s.lastError, rollbackErr)
			} else {
				s.active = previous
			}
		}
		return s.statusLocked(), err
	}

	s.lastError = ""
	s.runID++
	go s.watchGroup(s.runID, append([]*managedQueueChild(nil), s.children...))
	return s.statusLocked(), nil
}

func (s *QueueSupervisor) startLocked(ctx context.Context, config QueueConfig) error {
	processCount := queueProcessCount(config)
	children := make([]*managedQueueChild, 0, processCount)
	for index := 0; index < processCount; index++ {
		command, err := s.commandFactory(config, index)
		if err != nil {
			s.stopChildren(context.Background(), children)
			return err
		}
		if err := command.Start(); err != nil {
			s.stopChildren(context.Background(), children)
			return fmt.Errorf("start durable queue worker %d: %w", index, err)
		}
		release, err := afterManagedChildStart(command)
		if err != nil {
			_ = command.Process.Kill()
			_ = command.Wait()
			s.stopChildren(context.Background(), children)
			return fmt.Errorf("attach durable queue worker %d lifecycle: %w", index, err)
		}
		child := &managedQueueChild{
			cmd:     command,
			done:    make(chan struct{}),
			release: release,
		}
		children = append(children, child)
		go waitQueueChild(child)
	}

	readyCtx, cancel := context.WithTimeout(ctx, s.startTimeout)
	defer cancel()
	started := time.Now()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		for index, child := range children {
			if child.exited() {
				s.stopChildren(context.Background(), children)
				return fmt.Errorf("durable queue worker %d exited before becoming ready: %v", index, child.Error())
			}
		}
		select {
		case <-readyCtx.Done():
			s.stopChildren(context.Background(), children)
			return errors.New("durable queue worker readiness timeout")
		case <-ticker.C:
			if time.Since(started) >= 100*time.Millisecond {
				s.children = children
				startedAt := time.Now().UTC()
				s.startedAt = &startedAt
				return nil
			}
		}
	}
}

func waitQueueChild(child *managedQueueChild) {
	err := child.cmd.Wait()
	if child.release != nil {
		child.release()
	}
	child.errMu.Lock()
	child.waitErr = err
	child.errMu.Unlock()
	close(child.done)
}

func (s *QueueSupervisor) watchGroup(runID uint64, children []*managedQueueChild) {
	if len(children) == 0 {
		return
	}
	exited := make(chan int, len(children))
	for index, child := range children {
		go func(index int, child *managedQueueChild) {
			<-child.done
			exited <- index
		}(index, child)
	}
	index := <-exited

	s.mu.Lock()
	if s.closed || runID != s.runID || index >= len(children) || children[index].stopping {
		s.mu.Unlock()
		return
	}
	err := children[index].Error()
	s.lastError = fmt.Sprintf("durable queue worker %d exited unexpectedly", index)
	if err != nil {
		s.lastError += ": " + err.Error()
	}
	if s.restarting {
		s.mu.Unlock()
		return
	}
	s.restarting = true
	s.mu.Unlock()

	go s.restartGroup(runID)
}

func (s *QueueSupervisor) restartGroup(runID uint64) {
	delay := time.Second
	for {
		time.Sleep(delay)

		s.mu.Lock()
		if s.closed || runID != s.runID || !s.active.Enabled {
			s.restarting = false
			s.mu.Unlock()
			return
		}
		if err := s.stopLocked(context.Background()); err != nil {
			s.lastError = fmt.Sprintf("restart durable queue group: %v", err)
			s.mu.Unlock()
			delay = minDuration(delay*2, 30*time.Second)
			continue
		}
		if err := s.startLocked(context.Background(), s.active); err != nil {
			s.lastError = fmt.Sprintf("restart durable queue group: %v", err)
			s.children = nil
			s.mu.Unlock()
			delay = minDuration(delay*2, 30*time.Second)
			continue
		}

		s.restarting = false
		s.restarts++
		s.lastError = ""
		s.runID++
		go s.watchGroup(s.runID, append([]*managedQueueChild(nil), s.children...))
		s.mu.Unlock()
		return
	}
}

func minDuration(left, right time.Duration) time.Duration {
	if left < right {
		return left
	}
	return right
}

// Status returns the current queue runner group status.
func (s *QueueSupervisor) Status() QueueStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statusLocked()
}

func (s *QueueSupervisor) statusLocked() QueueStatus {
	status := QueueStatus{
		Enabled:   s.active.Enabled,
		Workers:   s.active.Workers,
		Processes: queueProcessCount(s.active),
		Restarts:  s.restarts,
		StartedAt: s.startedAt,
		LastError: s.lastError,
	}
	if !s.active.Enabled {
		status.Healthy = true
		return status
	}
	status.Running = len(s.children) == queueProcessCount(s.active) && len(s.children) > 0
	status.Healthy = status.Running
	for _, child := range s.children {
		if child.exited() {
			status.Healthy = false
			continue
		}
		status.PIDs = append(status.PIDs, child.cmd.Process.Pid)
	}
	return status
}

func (s *QueueSupervisor) healthyLocked() bool {
	if !s.active.Enabled {
		return true
	}
	if len(s.children) != queueProcessCount(s.active) {
		return false
	}
	for _, child := range s.children {
		if child.exited() {
			return false
		}
	}
	return true
}

func queueProcessCount(config QueueConfig) int {
	if !config.Enabled {
		return 0
	}
	return config.Workers + 1
}

// Stop terminates all queue runners and prevents automatic restart.
func (s *QueueSupervisor) Stop(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.runID++
	return s.stopLocked(ctx)
}

func (s *QueueSupervisor) stopLocked(ctx context.Context) error {
	return s.stopChildren(ctx, s.children)
}

func (s *QueueSupervisor) stopChildren(ctx context.Context, children []*managedQueueChild) error {
	var firstErr error
	for _, child := range children {
		if child == nil || child.exited() {
			continue
		}
		child.stopping = true
		if err := terminateManagedProcess(child.cmd.Process); err != nil && !errors.Is(err, os.ErrProcessDone) && firstErr == nil {
			firstErr = fmt.Errorf("stop durable queue worker: %w", err)
		}
	}
	for _, child := range children {
		if child == nil || child.exited() {
			continue
		}
		timeout := s.stopTimeout
		if deadline, ok := ctx.Deadline(); ok {
			remaining := time.Until(deadline)
			if remaining > 0 && remaining < timeout {
				timeout = remaining
			}
		}
		timer := time.NewTimer(timeout)
		select {
		case <-child.done:
			timer.Stop()
		case <-ctx.Done():
			timer.Stop()
			killManagedProcess(child.cmd.Process)
			<-child.done
			if firstErr == nil {
				firstErr = ctx.Err()
			}
		case <-timer.C:
			killManagedProcess(child.cmd.Process)
			<-child.done
			if firstErr == nil {
				firstErr = errors.New("durable queue worker stop timeout")
			}
		}
	}
	s.children = nil
	s.startedAt = nil
	return firstErr
}

func (c *managedQueueChild) exited() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

func (c *managedQueueChild) Error() error {
	c.errMu.Lock()
	defer c.errMu.Unlock()
	return c.waitErr
}
