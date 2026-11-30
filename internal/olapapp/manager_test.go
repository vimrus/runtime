package olapapp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"

	"github.com/vimrus/runtime/internal/control"
)

type fakeServiceSupervisor struct {
	status            ServiceStatus
	config            ServiceConfig
	err               error
	restartQueueCalls int
}

func (f *fakeServiceSupervisor) Apply(_ context.Context, config ServiceConfig, generation uint64) (ServiceStatus, error) {
	f.config = config
	if f.err != nil {
		return f.status, f.err
	}
	f.status.Port = config.Port
	f.status.DataRoot = config.DataRoot
	f.status.Generation = generation
	return f.status, nil
}

func (f *fakeServiceSupervisor) Status(context.Context) ServiceStatus {
	return f.status
}

func (f *fakeServiceSupervisor) RestartQueue(context.Context) (ServiceStatus, error) {
	f.restartQueueCalls++
	return f.status, f.err
}

func (f *fakeServiceSupervisor) Stop(context.Context) error {
	return nil
}

func TestDefaultManagerPathsAreStablePerExecutableAndUser(t *testing.T) {
	first, err := DefaultManagerPaths("/opt/zentao/bin/zentao-daemon")
	if err != nil {
		t.Fatal(err)
	}
	second, err := DefaultManagerPaths("/opt/zentao/bin/zentao-daemon")
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatalf("manager paths are not stable: %#v != %#v", first, second)
	}
	if first.Control == "" || first.Lock == "" || first.Log == "" {
		t.Fatalf("manager paths are incomplete: %#v", first)
	}
}

func TestManagerControlApplyAndStatus(t *testing.T) {
	supervisor := &fakeServiceSupervisor{status: ServiceStatus{Running: true, Healthy: true, PID: 123}}
	manager := NewManager(supervisor, ManagerPaths{Control: "/tmp/control.sock"}, time.Now())
	payload, _ := json.Marshal(applyPayload{
		Port:       18083,
		DataRoot:   "/tmp/olap",
		Generation: 7,
		Queue: QueueConfig{
			Enabled:      true,
			AppRoot:      "/tmp/zentao",
			PHPBinary:    "/usr/bin/php",
			Workers:      2,
			SleepSeconds: 3,
		},
	})

	response := manager.HandleControl(context.Background(), control.Request{Operation: "apply", Payload: payload})
	if !response.OK {
		t.Fatalf("apply failed: %#v", response)
	}
	if supervisor.config.Port != 18083 || supervisor.config.DataRoot != "/tmp/olap" {
		t.Fatalf("unexpected applied config: %#v", supervisor.config)
	}
	if !supervisor.config.Queue.Enabled || supervisor.config.Queue.Workers != 2 || supervisor.config.Queue.SleepSeconds != 3 {
		t.Fatalf("queue configuration was not passed to the manager: %#v", supervisor.config.Queue)
	}
	var status ManagerStatus
	if err := json.Unmarshal(response.Result, &status); err != nil {
		t.Fatal(err)
	}
	if status.Generation != 7 || status.Service.PID != 123 || !status.Running {
		t.Fatalf("unexpected manager status: %#v", status)
	}
}

func TestManagerControlRestartsQueue(t *testing.T) {
	supervisor := &fakeServiceSupervisor{status: ServiceStatus{Running: true, Healthy: true, PID: 123}}
	manager := NewManager(supervisor, ManagerPaths{Control: "/tmp/control.sock"}, time.Now())

	response := manager.HandleControl(context.Background(), control.Request{Operation: "restart-queue"})
	if !response.OK {
		t.Fatalf("restart queue failed: %#v", response)
	}
	if supervisor.restartQueueCalls != 1 {
		t.Fatalf("unexpected restart queue calls: %d", supervisor.restartQueueCalls)
	}

	var status ManagerStatus
	if err := json.Unmarshal(response.Result, &status); err != nil {
		t.Fatal(err)
	}
	if !status.Running || status.Service.PID != 123 {
		t.Fatalf("unexpected manager status: %#v", status)
	}
}

func TestChildSupervisorAppliesAndReplacesChild(t *testing.T) {
	supervisor := testChildSupervisor(t)
	rootA := t.TempDir()
	rootB := t.TempDir()
	portA := freeLoopbackPort(t)
	portB := freeLoopbackPort(t)

	status, err := supervisor.Apply(context.Background(), ServiceConfig{Port: portA, DataRoot: rootA}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !status.Running || !status.Healthy || status.Port != portA {
		t.Fatalf("unexpected initial status: %#v", status)
	}
	firstPID := status.PID

	status, err = supervisor.Apply(context.Background(), ServiceConfig{Port: portB, DataRoot: rootB}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if !status.Healthy || status.Port != portB || status.PID == firstPID || status.Generation != 2 {
		t.Fatalf("unexpected replacement status: %#v", status)
	}
	if probeHealth(portA) {
		t.Fatal("old sidecar port is still healthy after replacement")
	}
	if !probeHealth(portB) {
		t.Fatal("new sidecar port is not healthy")
	}

	if err := supervisor.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if probeHealth(portB) {
		t.Fatal("sidecar is still healthy after manager stop")
	}
}

func TestChildSupervisorRestartsUnexpectedExit(t *testing.T) {
	supervisor := testChildSupervisor(t)
	supervisor.startTimeout = 5 * time.Second
	port := freeLoopbackPort(t)
	status, err := supervisor.Apply(context.Background(), ServiceConfig{Port: port, DataRoot: t.TempDir()}, 1)
	if err != nil {
		t.Fatal(err)
	}

	supervisor.mu.Lock()
	child := supervisor.current
	supervisor.mu.Unlock()
	if child == nil {
		t.Fatal("missing managed child")
	}
	killManagedProcess(child.cmd.Process)

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		status = supervisor.Status(context.Background())
		if status.Running && status.Healthy && status.Restarts >= 1 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !status.Running || !status.Healthy || status.Restarts < 1 {
		t.Fatalf("child was not restarted: %#v", status)
	}
	_ = supervisor.Stop(context.Background())
}

func TestChildSupervisorStartsOLAPAndQueueTogether(t *testing.T) {
	supervisor := testChildSupervisor(t)
	supervisor.queue.commandFactory = func(config QueueConfig, index int) (*exec.Cmd, error) {
		command := exec.Command(os.Args[0], "-test.run=TestQueueSupervisorChildHelperProcess")
		command.Env = append(os.Environ(),
			"QUEUE_SUPERVISOR_CHILD_HELPER=1",
			"QUEUE_SUPERVISOR_CHILD_INDEX="+strconv.Itoa(index),
		)
		return command, nil
	}
	config := ServiceConfig{
		Port:     freeLoopbackPort(t),
		DataRoot: t.TempDir(),
		Queue: QueueConfig{
			Enabled:      true,
			AppRoot:      t.TempDir(),
			PHPBinary:    os.Args[0],
			Workers:      2,
			SleepSeconds: 1,
		},
	}

	status, err := supervisor.Apply(context.Background(), config, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !status.Running || !status.Healthy || !status.Queue.Running || !status.Queue.Healthy || len(status.Queue.PIDs) != 3 {
		t.Fatalf("unexpected combined daemon status: %#v", status)
	}
	if err := supervisor.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestChildSupervisorRestartsQueueWithoutOLAP(t *testing.T) {
	supervisor := testChildSupervisor(t)
	supervisor.queue.commandFactory = func(config QueueConfig, index int) (*exec.Cmd, error) {
		command := exec.Command(os.Args[0], "-test.run=TestQueueSupervisorChildHelperProcess")
		command.Env = append(os.Environ(),
			"QUEUE_SUPERVISOR_CHILD_HELPER=1",
			"QUEUE_SUPERVISOR_CHILD_INDEX="+strconv.Itoa(index),
		)
		return command, nil
	}
	config := ServiceConfig{
		Port:     freeLoopbackPort(t),
		DataRoot: t.TempDir(),
		Queue: QueueConfig{
			Enabled:      true,
			AppRoot:      t.TempDir(),
			PHPBinary:    os.Args[0],
			Workers:      2,
			SleepSeconds: 1,
		},
	}

	before, err := supervisor.Apply(context.Background(), config, 1)
	if err != nil {
		t.Fatal(err)
	}
	after, err := supervisor.RestartQueue(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if before.PID == 0 || after.PID != before.PID {
		t.Fatalf("OLAP child changed during queue restart: before=%d after=%d", before.PID, after.PID)
	}
	if len(before.Queue.PIDs) != 3 || len(after.Queue.PIDs) != 3 || before.Queue.PIDs[0] == after.Queue.PIDs[0] {
		t.Fatalf("queue workers were not replaced: before=%v after=%v", before.Queue.PIDs, after.Queue.PIDs)
	}
	if err := supervisor.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestChildSupervisorRollsBackFailedReplacement(t *testing.T) {
	supervisor := testChildSupervisor(t)
	rootA := t.TempDir()
	rootB := t.TempDir()
	portA := freeLoopbackPort(t)
	portB := freeLoopbackPort(t)
	if _, err := supervisor.Apply(context.Background(), ServiceConfig{Port: portA, DataRoot: rootA}, 1); err != nil {
		t.Fatal(err)
	}

	supervisor.healthCheck = func(_ context.Context, config ServiceConfig, _ int) bool {
		return config.Port == portA && probeHealth(portA)
	}
	supervisor.startTimeout = 500 * time.Millisecond
	if _, err := supervisor.Apply(context.Background(), ServiceConfig{Port: portB, DataRoot: rootB}, 2); err == nil {
		t.Fatal("expected replacement to fail")
	}
	if !probeHealth(portA) {
		t.Fatal("previous sidecar was not restored")
	}
	status := supervisor.Status(context.Background())
	if !status.Running || status.Port != portA {
		t.Fatalf("rollback status mismatch: %#v", status)
	}
	_ = supervisor.Stop(context.Background())
}

func TestChildSupervisorStopsNewQueueGroupWhenOLAPStartFails(t *testing.T) {
	supervisor := testChildSupervisor(t)
	supervisor.startTimeout = 300 * time.Millisecond
	supervisor.healthCheck = func(context.Context, ServiceConfig, int) bool { return false }
	supervisor.queue.commandFactory = func(config QueueConfig, index int) (*exec.Cmd, error) {
		command := exec.Command(os.Args[0], "-test.run=TestQueueSupervisorChildHelperProcess")
		command.Env = append(os.Environ(),
			"QUEUE_SUPERVISOR_CHILD_HELPER=1",
			"QUEUE_SUPERVISOR_CHILD_INDEX="+strconv.Itoa(index),
		)
		return command, nil
	}

	_, err := supervisor.Apply(context.Background(), ServiceConfig{
		Port:     freeLoopbackPort(t),
		DataRoot: t.TempDir(),
		Queue: QueueConfig{
			Enabled:      true,
			AppRoot:      t.TempDir(),
			PHPBinary:    os.Args[0],
			Workers:      2,
			SleepSeconds: 1,
		},
	}, 1)
	if err == nil {
		t.Fatal("expected OLAP startup to fail")
	}
	status := supervisor.Status(context.Background())
	if status.Queue.Enabled || status.Queue.Running || len(status.Queue.PIDs) != 0 {
		t.Fatalf("new queue group survived failed OLAP startup: %#v", status.Queue)
	}
	_ = supervisor.Stop(context.Background())
}

func TestChildSupervisorRejectsForeignHealthEndpoint(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	foreign := &http.Server{
		Handler: http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			if request.URL.Path == "/healthz" {
				writer.WriteHeader(http.StatusOK)
				return
			}
			http.NotFound(writer, request)
		}),
	}
	go func() {
		_ = foreign.Serve(listener)
	}()
	t.Cleanup(func() {
		_ = foreign.Close()
	})

	supervisor := testChildSupervisor(t)
	supervisor.startTimeout = 300 * time.Millisecond
	supervisor.commandFactory = func(config ServiceConfig) (*exec.Cmd, error) {
		command := exec.Command(os.Args[0], "-test.run=TestOLAPManagerChildHelperProcess")
		command.Env = append(os.Environ(),
			"OLAP_MANAGER_CHILD_HELPER=1",
			"OLAP_MANAGER_CHILD_SLEEP=1",
			fmt.Sprintf("OLAP_MANAGER_CHILD_PORT=%d", config.Port),
		)
		return command, nil
	}

	status, err := supervisor.Apply(context.Background(), ServiceConfig{Port: port, DataRoot: t.TempDir()}, 1)
	if err == nil {
		t.Fatalf("foreign health endpoint must not make startup succeed: %#v", status)
	}
	if status.Running || status.Healthy {
		t.Fatalf("foreign health endpoint was mistaken for the OLAP child: %#v", status)
	}
	_ = supervisor.Stop(context.Background())
}

func testChildSupervisor(t *testing.T) *ChildSupervisor {
	t.Helper()
	supervisor := NewChildSupervisor("", io.Discard)
	supervisor.startTimeout = 5 * time.Second
	supervisor.stopTimeout = 2 * time.Second
	supervisor.commandFactory = func(config ServiceConfig) (*exec.Cmd, error) {
		command := exec.Command(os.Args[0], "-test.run=TestOLAPManagerChildHelperProcess")
		command.Env = append(os.Environ(),
			"OLAP_MANAGER_CHILD_HELPER=1",
			fmt.Sprintf("OLAP_MANAGER_CHILD_PORT=%d", config.Port),
		)
		return command, nil
	}
	return supervisor
}

func TestOLAPManagerChildHelperProcess(t *testing.T) {
	if os.Getenv("OLAP_MANAGER_CHILD_HELPER") != "1" {
		return
	}
	port, err := strconv.Atoi(os.Getenv("OLAP_MANAGER_CHILD_PORT"))
	if err != nil {
		os.Exit(2)
	}
	if os.Getenv("OLAP_MANAGER_CHILD_SLEEP") == "1" {
		time.Sleep(5 * time.Second)
		os.Exit(0)
	}
	server := &http.Server{
		Addr: net.JoinHostPort("127.0.0.1", strconv.Itoa(port)),
		Handler: http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			if request.URL.Path == "/healthz" {
				writer.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(writer).Encode(map[string]any{
					"status": "ok",
					"nodeID": runtimeNodeID(),
					"port":   port,
					"pid":    os.Getpid(),
				})
				return
			}
			http.NotFound(writer, request)
		}),
	}
	if err := server.ListenAndServe(); err != nil {
		os.Exit(3)
	}
	os.Exit(0)
}

func TestSidecarHealthRejectsForeignHTTP200(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	server := &http.Server{
		Handler: http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			if request.URL.Path == "/healthz" {
				writer.WriteHeader(http.StatusOK)
				return
			}
			http.NotFound(writer, request)
		}),
	}
	go func() {
		_ = server.Serve(listener)
	}()
	t.Cleanup(func() {
		_ = server.Close()
	})

	if checkSidecarHealth(context.Background(), ServiceConfig{Port: port}, os.Getpid()) {
		t.Fatal("foreign HTTP 200 must not be treated as a healthy OLAP sidecar")
	}
}

func freeLoopbackPort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port
}

func probeHealth(port int) bool {
	client := http.Client{Timeout: 300 * time.Millisecond}
	response, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/healthz", port))
	if err != nil {
		return false
	}
	defer response.Body.Close()
	return response.StatusCode == http.StatusOK
}
