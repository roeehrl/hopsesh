//go:build !windows

package appctl

import (
	"errors"
	"syscall"
)

func alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func terminate(pid int) error {
	if pid <= 0 {
		return errors.New("no such process")
	}
	return syscall.Kill(pid, syscall.SIGTERM)
}
