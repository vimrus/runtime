//go:build windows

package olapapp

import "os"

func managerIdentity() string {
	return os.Getenv("USERNAME")
}
