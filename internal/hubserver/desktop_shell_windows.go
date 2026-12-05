//go:build windows

package hubserver

import "syscall"

// CREATE_NEW_PROCESS_GROUP keeps the window independent of a console Ctrl+C
// sent to the Hub. The window has no console of its own (WinForms), so the
// process starts without a visible terminal.
const createNewProcessGroup = 0x00000200

func detachedWindow() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: createNewProcessGroup}
}
