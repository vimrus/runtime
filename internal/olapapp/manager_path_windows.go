//go:build windows

package olapapp

import "fmt"

func defaultManagerControlPath(id string) (string, error) {
	return fmt.Sprintf(`\\.\pipe\daemon-%s`, id), nil
}
