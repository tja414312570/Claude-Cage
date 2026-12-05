//go:build !windows

package hubserver

import "syscall"

func detachedWindow() *syscall.SysProcAttr { return nil }
