//go:build !windows

package operations

import (
	"errors"
	"syscall"
)

// processAlive reports whether pid is still running. Signal 0 only asks
// whether the process exists; a permission error means it does, and only
// "no such process" means it is gone.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
