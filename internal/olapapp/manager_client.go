package olapapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/vimrus/runtime/internal/control"
)

// EnsureManager starts a detached manager when the fixed endpoint is absent.
func EnsureManager(ctx context.Context, executable string, paths ManagerPaths) error {
	_, err := GetManagerStatus(ctx, paths)
	if err == nil {
		return nil
	}
	if err := StartManagerDetached(executable, paths); err != nil {
		_, statusErr := GetManagerStatus(ctx, paths)
		if statusErr == nil {
			return nil
		}
		return err
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		waitCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		_, statusErr := GetManagerStatus(waitCtx, paths)
		cancel()
		if statusErr == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return errors.New("zentao-daemon manager did not start")
}

// ApplyServiceConfig asks the local manager to make the desired sidecar
// configuration active.
func ApplyServiceConfig(ctx context.Context, executable string, paths ManagerPaths, config ServiceConfig) (ManagerStatus, error) {
	if err := EnsureManager(ctx, executable, paths); err != nil {
		return ManagerStatus{}, err
	}
	payload, err := json.Marshal(applyPayload{Port: config.Port, DataRoot: config.DataRoot, Queue: config.Queue})
	if err != nil {
		return ManagerStatus{}, err
	}
	response, err := control.Call(ctx, paths.Control, control.Request{Operation: "apply", Payload: payload})
	if err != nil {
		return ManagerStatus{}, err
	}
	if !response.OK {
		if response.Error == nil {
			return ManagerStatus{}, errors.New("zentao-daemon manager apply failed")
		}
		return ManagerStatus{}, fmt.Errorf("%s: %s", response.Error.Code, response.Error.Message)
	}
	var status ManagerStatus
	if err := json.Unmarshal(response.Result, &status); err != nil {
		return ManagerStatus{}, fmt.Errorf("decode zentao-daemon manager status: %w", err)
	}
	return status, nil
}

// GetManagerStatus returns the current manager and child status.
func GetManagerStatus(ctx context.Context, paths ManagerPaths) (ManagerStatus, error) {
	response, err := control.Call(ctx, paths.Control, control.Request{Operation: "status"})
	if err != nil {
		return ManagerStatus{}, err
	}
	if !response.OK {
		if response.Error == nil {
			return ManagerStatus{}, errors.New("zentao-daemon manager status failed")
		}
		return ManagerStatus{}, fmt.Errorf("%s: %s", response.Error.Code, response.Error.Message)
	}
	var status ManagerStatus
	if err := json.Unmarshal(response.Result, &status); err != nil {
		return ManagerStatus{}, fmt.Errorf("decode zentao-daemon manager status: %w", err)
	}
	return status, nil
}

// RestartQueue replaces the manager-owned PHP scheduler and consumers while
// leaving the OLAP sidecar running.
func RestartQueue(ctx context.Context, paths ManagerPaths) (ManagerStatus, error) {
	response, err := control.Call(ctx, paths.Control, control.Request{Operation: "restart-queue"})
	if err != nil {
		return ManagerStatus{}, err
	}
	if !response.OK {
		if response.Error == nil {
			return ManagerStatus{}, errors.New("zentao-daemon queue restart failed")
		}
		return ManagerStatus{}, fmt.Errorf("%s: %s", response.Error.Code, response.Error.Message)
	}
	var status ManagerStatus
	if err := json.Unmarshal(response.Result, &status); err != nil {
		return ManagerStatus{}, fmt.Errorf("decode zentao-daemon manager status: %w", err)
	}
	return status, nil
}

// StopManager requests graceful manager shutdown.
func StopManager(ctx context.Context, paths ManagerPaths) (ManagerStatus, error) {
	response, err := control.Call(ctx, paths.Control, control.Request{Operation: "shutdown"})
	if err != nil {
		return ManagerStatus{}, err
	}
	if !response.OK {
		if response.Error == nil {
			return ManagerStatus{}, errors.New("zentao-daemon manager shutdown failed")
		}
		return ManagerStatus{}, fmt.Errorf("%s: %s", response.Error.Code, response.Error.Message)
	}
	var status ManagerStatus
	if err := json.Unmarshal(response.Result, &status); err != nil {
		return ManagerStatus{}, fmt.Errorf("decode zentao-daemon manager status: %w", err)
	}
	return status, nil
}
