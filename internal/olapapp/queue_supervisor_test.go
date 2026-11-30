package olapapp

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestNormalizeQueueConfigDefaultsAndLimits(t *testing.T) {
	root := t.TempDir()
	config, err := NormalizeQueueConfig(QueueConfig{
		Enabled:      true,
		AppRoot:      root,
		PHPBinary:    os.Args[0],
		Workers:      99,
		SleepSeconds: 99,
	})
	if err != nil {
		t.Fatal(err)
	}
	if config.AppRoot != root || config.Workers != 16 || config.SleepSeconds != 60 {
		t.Fatalf("unexpected normalized config: %#v", config)
	}

	disabled, err := NormalizeQueueConfig(QueueConfig{Enabled: false, AppRoot: root})
	if err != nil {
		t.Fatal(err)
	}
	if disabled.AppRoot != "" || disabled.PHPBinary != "" || disabled.Workers != 0 {
		t.Fatalf("disabled queue config retained runtime fields: %#v", disabled)
	}
}

func TestQueueSupervisorStartsWorkersAndRestartsGroup(t *testing.T) {
	supervisor := testQueueSupervisor(t)
	config := testQueueConfig(t, 2)

	status, err := supervisor.Apply(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	if !status.Running || !status.Healthy || len(status.PIDs) != 3 {
		t.Fatalf("unexpected initial queue status: %#v", status)
	}
	firstPIDs := append([]int(nil), status.PIDs...)

	supervisor.mu.Lock()
	child := supervisor.children[0]
	supervisor.mu.Unlock()
	if err := child.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		status = supervisor.Status()
		if status.Running && status.Healthy && status.Restarts >= 1 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !status.Running || !status.Healthy || status.Restarts < 1 || len(status.PIDs) != 3 {
		t.Fatalf("queue group was not restarted: %#v", status)
	}
	if status.PIDs[0] == firstPIDs[0] && status.PIDs[1] == firstPIDs[1] && status.PIDs[2] == firstPIDs[2] {
		t.Fatalf("queue worker PIDs did not change after restart: before=%v after=%v", firstPIDs, status.PIDs)
	}
	if err := supervisor.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestQueueSupervisorDisableStopsWorkers(t *testing.T) {
	supervisor := testQueueSupervisor(t)
	if _, err := supervisor.Apply(context.Background(), testQueueConfig(t, 2)); err != nil {
		t.Fatal(err)
	}

	status, err := supervisor.Apply(context.Background(), QueueConfig{Enabled: false})
	if err != nil {
		t.Fatal(err)
	}
	if status.Enabled || status.Running || !status.Healthy || len(status.PIDs) != 0 {
		t.Fatalf("disabled queue status is inconsistent: %#v", status)
	}
	if err := supervisor.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func testQueueSupervisor(t *testing.T) *QueueSupervisor {
	t.Helper()
	supervisor := NewQueueSupervisor(io.Discard)
	supervisor.startTimeout = 5 * time.Second
	supervisor.stopTimeout = 2 * time.Second
	supervisor.commandFactory = func(config QueueConfig, index int) (*exec.Cmd, error) {
		command := exec.Command(os.Args[0], "-test.run=TestQueueSupervisorChildHelperProcess")
		command.Env = append(os.Environ(),
			"QUEUE_SUPERVISOR_CHILD_HELPER=1",
			"QUEUE_SUPERVISOR_CHILD_INDEX="+strconv.Itoa(index),
		)
		return command, nil
	}
	return supervisor
}

func testQueueConfig(t *testing.T, workers int) QueueConfig {
	t.Helper()
	return QueueConfig{
		Enabled:      true,
		AppRoot:      filepath.Clean(t.TempDir()),
		PHPBinary:    os.Args[0],
		Workers:      workers,
		SleepSeconds: 1,
	}
}

func TestQueueSupervisorChildHelperProcess(t *testing.T) {
	if os.Getenv("QUEUE_SUPERVISOR_CHILD_HELPER") != "1" {
		return
	}
	time.Sleep(30 * time.Second)
	os.Exit(0)
}
