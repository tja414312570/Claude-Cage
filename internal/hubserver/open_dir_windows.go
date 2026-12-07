//go:build windows

package hubserver

import (
	"errors"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	hubShell32DLL  = windows.NewLazySystemDLL("shell32.dll")
	shellExecuteW  = hubShell32DLL.NewProc("ShellExecuteW")
)

func openLocalDirectory(dir string) error {
	verb, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	target, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	errCh := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if coErr := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); coErr != nil && coErr != windows.Errno(windows.S_FALSE) {
			errCh <- errors.New("无法初始化 Windows Shell 打开目录")
			return
		}
		defer windows.CoUninitialize()
		const swShowNormal = 1
		ret, _, _ := shellExecuteW.Call(
			0,
			uintptr(unsafe.Pointer(verb)),
			uintptr(unsafe.Pointer(target)),
			0,
			0,
			swShowNormal,
		)
		if ret <= 32 {
			errCh <- errors.New("无法打开本地文件管理器")
			return
		}
		errCh <- nil
	}()
	return <-errCh
}
