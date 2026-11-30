package olapapp

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"time"
)

// RuntimeState is written by the serving process and consumed by `olap status`
// and the PHP administration page.
type RuntimeState struct {
	Running         bool      `json:"running"`
	Healthy         bool      `json:"healthy"`
	PID             int       `json:"pid"`
	Port            int       `json:"port"`
	NodeID          string    `json:"nodeID"`
	Version         string    `json:"version"`
	ProtocolVersion int       `json:"protocolVersion"`
	DataRoot        string    `json:"dataRoot"`
	StartedAt       time.Time `json:"startedAt"`
}

// WriteRuntimeState atomically persists the serving process state.
func (o Options) WriteRuntimeState(version string, startedAt time.Time) error {
	port, err := listenPort(o.Listen)
	if err != nil {
		return err
	}
	state := RuntimeState{
		Running:         true,
		Healthy:         true,
		PID:             os.Getpid(),
		Port:            port,
		NodeID:          o.NodeID,
		Version:         version,
		ProtocolVersion: 1,
		DataRoot:        o.DataRoot,
		StartedAt:       startedAt,
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	temp := o.RuntimeFile + ".tmp"
	if err := os.WriteFile(temp, data, 0o640); err != nil {
		return fmt.Errorf("write runtime state: %w", err)
	}
	if err := os.Rename(temp, o.RuntimeFile); err != nil {
		return fmt.Errorf("publish runtime state: %w", err)
	}
	return nil
}

// RemoveRuntimeState removes the runtime state file after a graceful exit.
func (o Options) RemoveRuntimeState() {
	_ = os.Remove(o.RuntimeFile)
}

// RuntimeStatus checks the runtime lock and optionally verifies the HTTP health
// endpoint. A stale PID is never trusted by itself.
func (o Options) RuntimeStatus(version string) RuntimeState {
	state := RuntimeState{
		NodeID:          o.NodeID,
		Version:         version,
		ProtocolVersion: 1,
		DataRoot:        o.DataRoot,
	}
	if data, err := os.ReadFile(o.RuntimeFile); err == nil {
		_ = json.Unmarshal(data, &state)
		state.NodeID = o.NodeID
		state.DataRoot = o.DataRoot
	}

	lock, locked, err := o.AcquireRuntimeLock()
	if err == nil && locked {
		_ = lock.Unlock()
		state.Running = false
		state.Healthy = false
		return state
	}
	if err != nil {
		state.Running = false
		state.Healthy = false
		return state
	}

	state.Running = true
	state.Healthy = checkHealth(state.Port)
	return state
}

func listenPort(address string) (int, error) {
	_, port, err := net.SplitHostPort(address)
	if err != nil {
		return 0, err
	}
	parsed := 0
	if _, err := fmt.Sscanf(port, "%d", &parsed); err != nil || parsed < 1 || parsed > 65535 {
		return 0, errors.New("invalid runtime port")
	}
	return parsed, nil
}

func checkHealth(port int) bool {
	if port <= 0 {
		return false
	}
	client := http.Client{Timeout: 2 * time.Second}
	response, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/healthz", port))
	if err != nil {
		return false
	}
	defer response.Body.Close()
	return response.StatusCode == http.StatusOK
}
