//go:build !windows

package olapapp

import (
	"strconv"

	"golang.org/x/sys/unix"
)

func managerIdentity() string {
	return strconv.Itoa(unix.Geteuid())
}
